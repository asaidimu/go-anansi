package bits

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

// ---------- Active (mutable) buffer ----------

const (
	bufferSlotTombstone uint8 = iota
	bufferSlotLive
)

// activeBuffer accumulates mutations before they are folded into the base
// snapshot. All access is guarded by Buffer.mu.
type activeBuffer struct {
	data        []byte           // append-only arena for buffered bytes
	slotOffsets []uint32         // buffer-slot -> byte offset in data
	handles     []Handle         // buffer-slot -> packed handle
	states      []uint8          // buffer-slot -> live | tombstone
	lookup      map[uint64]int32 // id -> buffer-slot (live) or -1 (shadow-delete)
}

func newActiveBuffer() *activeBuffer {
	return &activeBuffer{lookup: make(map[uint64]int32)}
}

// ---------- Buffer ----------

// Buffer is a write-optimized registry. Mutations accumulate in a mutable
// active buffer; a geometric flush folds them into an immutable base snapshot.
//
// Read model: check the active buffer first (most recent), then the base.
// Write model: O(1) amortized — no per-write copies or snapshots.
// Handle validity: handles returned by Set are valid only until the next flush.
type Buffer[K comparable, T any] struct {
	base   atomic.Pointer[snapshot]
	active atomic.Pointer[activeBuffer]

	mu sync.RWMutex

	spec HandleSpec
	cfg  Config[K, T]

	flushThreshold int
	flushes        uint64
}

// BufferStats reports the current state of a Buffer.
type BufferStats struct {
	BaseEntries      int
	BaseBytes        int64
	BufferEntries    int
	BufferBytes      int64
	BufferTombstones int
	ShadowDeletes    int
	Flushes          uint64
}

// NewBuffer constructs an empty Buffer.
func NewBuffer[K comparable, T any](cfg Config[K, T]) *Buffer[K, T] {
	b := &Buffer[K, T]{
		spec:           cfg.HandleSpec,
		cfg:            cfg,
		flushThreshold: 1024,
	}
	b.base.Store(&snapshot{
		header:      newHeader(cfg.HandleSpec.ConfiguredLengthBits()),
		entries:     &persistentEntries{},
		slotToEntry: &persistentSlotToEntry{},
	})
	b.active.Store(newActiveBuffer())
	return b
}

// SetFlushThreshold overrides the minimum buffered-mutation count before a flush.
// The effective threshold is max(SetFlushThreshold, baseSize).
func (b *Buffer[K, T]) SetFlushThreshold(n int) {
	if n < 1 {
		n = 1
	}
	b.mu.Lock()
	b.flushThreshold = n
	b.mu.Unlock()
}

// ---------- Reads ----------

func (b *Buffer[K, T]) Get(key K) (T, error) {
	var zero T
	if b.cfg.HashKey == nil || b.cfg.NewView == nil {
		return zero, ErrNotFound
	}
	id := b.cfg.HashKey(key) & b.spec.MaxID()

	b.mu.RLock()
	ab := b.active.Load()
	if slot, ok := ab.lookup[id]; ok {
		if slot < 0 {
			b.mu.RUnlock()
			return zero, ErrNotFound
		}
		h := ab.handles[slot]
		off := ab.slotOffsets[slot]
		n := uint32(b.spec.Length(h))
		if uint64(off)+uint64(n) > uint64(len(ab.data)) {
			b.mu.RUnlock()
			return zero, ErrNotFound
		}
		out := make([]byte, n)
		copy(out, ab.data[off:off+n])
		b.mu.RUnlock()
		return b.cfg.NewView(h, out), nil
	}
	b.mu.RUnlock()

	// Base snapshot (immutable).
	base := b.base.Load()
	pos, ok := base.idIndex.lookup(id)
	if !ok {
		return zero, ErrNotFound
	}
	h := base.entries.get(int(pos))
	index := int(h.Offset())
	length := uint32(b.spec.Length(h))
	byteOffset, ok := slotOffset(base.header, index)
	if !ok {
		return zero, ErrNotFound
	}
	if uint64(byteOffset)+uint64(length) > uint64(len(base.data)) {
		return zero, ErrNotFound
	}
	return b.cfg.NewView(h, base.data[byteOffset:byteOffset+length]), nil
}

// ---------- Writes ----------

func (b *Buffer[K, T]) Set(key K, value []byte) (T, error) {
	var zero T
	if uint64(len(value)) > b.spec.MaxLength() {
		return zero, fmt.Errorf("%w: requested %d, max allowed is %d",
			ErrLengthExceedsBitSpace, len(value), b.spec.MaxLength())
	}
	if b.cfg.HashKey == nil || b.cfg.NewView == nil {
		return zero, errors.New("buffer: missing HashKey or NewView")
	}
	id := b.cfg.HashKey(key) & b.spec.MaxID()

	b.mu.Lock()
	defer b.mu.Unlock()

	ab := b.active.Load()

	// Capacity pre-check (conservative upper bound).
	base := b.base.Load()
	if base.entries.length+len(ab.lookup)+1 > MaxOffset {
		return zero, ErrTooManyEntries
	}

	// Overwrite semantics: tombstone the current buffer entry, if any.
	if slot, ok := ab.lookup[id]; ok && slot >= 0 {
		ab.states[slot] = bufferSlotTombstone
	}

	// Append value bytes.
	off := uint32(len(ab.data))
	ab.data = append(ab.data, value...)

	// Allocate a buffer-local slot.
	slot := int32(len(ab.handles))

	h, err := b.spec.Handle(int(slot), len(value))
	if err != nil {
		ab.data = ab.data[:off]
		return zero, err
	}
	h, err = b.spec.SetID(h, id)
	if err != nil {
		ab.data = ab.data[:off]
		return zero, err
	}

	// Optional OnWrite hook. It may rewrite the data (same length) and the
	// handle's ID/metadata, but not the buffer slot or the length.
	if b.cfg.OnWrite != nil {
		origOff := h.Offset()
		origLen := b.spec.Length(h)
		var newH Handle
		newH, value = b.cfg.OnWrite(h, uint(off), value)
		if b.spec.Length(newH) != origLen {
			ab.data = ab.data[:off]
			return zero, errors.New("buffer: onWrite must not change length")
		}
		if newH.Offset() != origOff {
			ab.data = ab.data[:off]
			return zero, errors.New("buffer: onWrite must not change offset")
		}
		if len(value) != int(origLen) {
			ab.data = ab.data[:off]
			return zero, errors.New("buffer: onWrite returned wrong length")
		}
		h = newH
		copy(ab.data[off:], value)
	}

	ab.slotOffsets = append(ab.slotOffsets, off)
	ab.handles = append(ab.handles, h)
	ab.states = append(ab.states, bufferSlotLive)
	ab.lookup[id] = slot

	// Trigger a flush if the buffer has grown enough.
	flushErr := error(nil)
	if b.shouldFlushLocked(ab) {
		flushErr = b.flushLocked()
	}

	// Return a view of the buffered bytes. It remains valid even if a flush
	// ran: the old arena is immutable after the swap.
	view := ab.data[off : off+uint32(len(value))]
	return b.cfg.NewView(h, view), flushErr
}

func (b *Buffer[K, T]) Delete(key K) bool {
	if b.cfg.HashKey == nil {
		return false
	}
	id := b.cfg.HashKey(key) & b.spec.MaxID()

	b.mu.Lock()
	defer b.mu.Unlock()

	ab := b.active.Load()

	if slot, ok := ab.lookup[id]; ok {
		if slot < 0 {
			// Already shadow-deleted — nothing more to do.
			return false
		}
		ab.states[slot] = bufferSlotTombstone
		ab.lookup[id] = -1
		return true
	}

	// Not buffered — check base.
	if _, inBase := b.base.Load().idIndex.lookup(id); inBase {
		ab.lookup[id] = -1
		return true
	}
	return false
}

// ---------- Flush ----------

// Flush folds the active buffer into the base snapshot synchronously.
func (b *Buffer[K, T]) Flush() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.flushLocked()
}

// Close flushes any pending writes.
func (b *Buffer[K, T]) Close() error { return b.Flush() }

func (b *Buffer[K, T]) shouldFlushLocked(ab *activeBuffer) bool {
	threshold := b.flushThreshold
	if baseSize := b.base.Load().entries.length; baseSize > threshold {
		threshold = baseSize // geometric: buffer <= base
	}
	return len(ab.lookup) >= threshold
}

// flushLocked merges base + active into a fresh immutable snapshot.
func (b *Buffer[K, T]) flushLocked() error {
	ab := b.active.Load()
	if len(ab.handles) == 0 && len(ab.lookup) == 0 {
		return nil
	}
	base := b.base.Load()

	type srcEntry struct {
		handle Handle
		data   []byte
	}
	var srcs []srcEntry

	// Base entries not shadow-deleted or overwritten.
	for pos := 0; pos < base.entries.length; pos++ {
		h := base.entries.get(pos)
		id := b.spec.ID(h)
		if _, inBuffer := ab.lookup[id]; inBuffer {
			continue
		}
		length := uint32(b.spec.Length(h))
		byteOff, ok := slotOffset(base.header, int(h.Offset()))
		if !ok {
			continue
		}
		srcs = append(srcs, srcEntry{handle: h, data: base.data[byteOff : byteOff+length]})
	}

	// Live buffer entries.
	for slot, state := range ab.states {
		if state != bufferSlotLive {
			continue
		}
		h := ab.handles[slot]
		length := uint32(b.spec.Length(h))
		off := ab.slotOffsets[slot]
		srcs = append(srcs, srcEntry{handle: h, data: ab.data[off : off+length]})
	}

	if len(srcs) >= MaxOffset {
		return ErrTooManyEntries
	}

	// Build new snapshot with fresh contiguous slots 0..N-1.
	newData := make([]byte, 0)
	newHandles := make([]Handle, 0, len(srcs))
	newIDs := make([]uint64, 0, len(srcs))

	var cursor uint32
	for slot, src := range srcs {
		length := uint32(len(src.data))
		if uint64(cursor)+uint64(length) > maxDataOffset {
			return ErrDataExceedsCapacity
		}
		h, err := b.spec.Handle(slot, int(length))
		if err != nil {
			return err
		}
		id := b.spec.ID(src.handle)
		h, err = b.spec.SetID(h, id)
		if err != nil {
			return err
		}
		newData = append(newData, src.data...)
		newHandles = append(newHandles, h)
		newIDs = append(newIDs, id)
		cursor += length
	}

	// Header: prefix words + one word per slot, alive, generation 0.
	header := newHeader(b.spec.ConfiguredLengthBits())
	header = append(header, make([]byte, 8*len(newHandles))...)
	setHeaderSlotCount(header, uint32(len(newHandles)))
	setHeaderLiveCount(header, uint32(len(newHandles)))

	prefixLen := headerPrefixLen(header)
	var byteCursor uint32
	for slot, h := range newHandles {
		writeSlot(header, prefixLen, slot, byteCursor, 0, true)
		byteCursor += uint32(b.spec.Length(h))
	}

	newBase := &snapshot{
		data:        newData,
		header:      header,
		entries:     buildPersistentEntries(newHandles),
		slotToEntry: buildSlotToEntryIdentity(len(newHandles)),
		idIndex:     buildIDTable(newIDs, b.compactionThreshold()),
		holes:       nil,
		tombstones:  base.tombstones,
		compactions: base.compactions,
		defragments: base.defragments + 1,
	}

	b.base.Store(newBase)
	b.active.Store(newActiveBuffer())
	b.flushes++
	return nil
}

func (b *Buffer[K, T]) compactionThreshold() int {
	if b.cfg.CompactionThreshold > 0 {
		return b.cfg.CompactionThreshold
	}
	return defaultCompactionThreshold
}

// ---------- Bulk replace / import / export ----------

// Write replaces the entire Buffer state from (handles, data).
func (b *Buffer[K, T]) Write(cb func() ([]Handle, []byte)) error {
	handles, data := cb()
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buildBaseLocked(handles, data)
}

func (b *Buffer[K, T]) buildBaseLocked(handles []Handle, dataBuf []byte) error {
	if len(handles) == 0 {
		b.base.Store(&snapshot{
			header:      newHeader(b.spec.ConfiguredLengthBits()),
			entries:     &persistentEntries{},
			slotToEntry: &persistentSlotToEntry{},
			data:        append([]byte(nil), dataBuf...),
		})
		b.active.Store(newActiveBuffer())
		return nil
	}

	var maxIndex int
	var total uint64
	for _, h := range handles {
		if idx := int(h.Offset()); idx > maxIndex {
			maxIndex = idx
		}
		total += uint64(b.spec.Length(h))
	}
	if maxIndex >= MaxOffset {
		return ErrTooManyEntries
	}
	if total > maxDataOffset {
		return ErrDataExceedsCapacity
	}
	if uint64(len(dataBuf)) < total {
		return fmt.Errorf("buffer: data too short (need %d, got %d)", total, len(dataBuf))
	}

	slotCount := maxIndex + 1
	header := newHeader(b.spec.ConfiguredLengthBits())
	header = append(header, make([]byte, 8*slotCount)...)
	setHeaderSlotCount(header, uint32(slotCount))
	setHeaderLiveCount(header, uint32(len(handles)))

	prefixLen := headerPrefixLen(header)
	var cursor uint32
	newIDs := make([]uint64, 0, len(handles))
	for _, h := range handles {
		writeSlot(header, prefixLen, int(h.Offset()), cursor, 0, true)
		cursor += uint32(b.spec.Length(h))
		newIDs = append(newIDs, b.spec.ID(h))
	}

	b.base.Store(&snapshot{
		data:        append([]byte(nil), dataBuf...),
		header:      header,
		entries:     buildPersistentEntries(handles),
		slotToEntry: buildSlotToEntryFromHandles(handles, slotCount),
		idIndex:     buildIDTable(newIDs, b.compactionThreshold()),
	})
	b.active.Store(newActiveBuffer())
	return nil
}

// Clear resets the Buffer to empty.
func (b *Buffer[K, T]) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.base.Store(&snapshot{
		header:      newHeader(b.spec.ConfiguredLengthBits()),
		entries:     &persistentEntries{},
		slotToEntry: &persistentSlotToEntry{},
	})
	b.active.Store(newActiveBuffer())
}

// Export emits the ANR1 wire format: handles + data, content only.
// Handles are renumbered so slots are contiguous 0..N-1.
func (b *Buffer[K, T]) Export() []byte {
	b.mu.RLock()
	defer b.mu.RUnlock()
	base := b.base.Load()
	ab := b.active.Load()

	type pair struct {
		handle Handle
		data   []byte
	}
	var pairs []pair

	for pos := 0; pos < base.entries.length; pos++ {
		h := base.entries.get(pos)
		id := b.spec.ID(h)
		if _, inBuffer := ab.lookup[id]; inBuffer {
			continue
		}
		length := uint32(b.spec.Length(h))
		byteOff, ok := slotOffset(base.header, int(h.Offset()))
		if !ok {
			continue
		}
		pairs = append(pairs, pair{handle: h, data: base.data[byteOff : byteOff+length]})
	}
	for slot, state := range ab.states {
		if state != bufferSlotLive {
			continue
		}
		h := ab.handles[slot]
		length := uint32(b.spec.Length(h))
		off := ab.slotOffsets[slot]
		pairs = append(pairs, pair{handle: h, data: ab.data[off : off+length]})
	}

	var dataLen int
	for _, p := range pairs {
		dataLen += len(p.data)
	}

	buf := make([]byte, 12+len(pairs)*8+dataLen)
	buf[0], buf[1], buf[2], buf[3] = 'A', 'N', 'R', '1'
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(pairs)))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(dataLen))

	off := 12
	for pos, p := range pairs {
		// Renumber: fresh slot = pos, preserving length and ID.
		h, _ := b.spec.Handle(pos, int(b.spec.Length(p.handle)))
		h, _ = b.spec.SetID(h, b.spec.ID(p.handle))
		binary.LittleEndian.PutUint64(buf[off:off+8], uint64(h))
		off += 8
	}
	for _, p := range pairs {
		copy(buf[off:], p.data)
		off += len(p.data)
	}
	return buf
}

// Import replaces the entire Buffer from ANR1 wire data.
func (b *Buffer[K, T]) Import(data []byte) error {
	if len(data) < 12 {
		return fmt.Errorf("buffer import: data too short (%d bytes)", len(data))
	}
	if data[0] != 'A' || data[1] != 'N' || data[2] != 'R' || data[3] != '1' {
		return errors.New("buffer import: invalid magic")
	}
	numEntries := binary.LittleEndian.Uint32(data[4:8])
	dataLen := binary.LittleEndian.Uint32(data[8:12])
	expected := 12 + int(numEntries)*8 + int(dataLen)
	if len(data) < expected {
		return fmt.Errorf("buffer import: truncated (got %d, want %d)", len(data), expected)
	}

	handles := make([]Handle, numEntries)
	off := 12
	for i := 0; i < int(numEntries); i++ {
		handles[i] = Handle(binary.LittleEndian.Uint64(data[off : off+8]))
		off += 8
	}
	dataBuf := data[off : off+int(dataLen)]

	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buildBaseLocked(handles, dataBuf)
}

// ---------- Introspection ----------

func (b *Buffer[K, T]) Keys() []Handle {
	b.mu.RLock()
	defer b.mu.RUnlock()
	base := b.base.Load()
	ab := b.active.Load()

	result := make([]Handle, 0, base.entries.length+len(ab.handles))
	for pos := 0; pos < base.entries.length; pos++ {
		h := base.entries.get(pos)
		if _, inBuffer := ab.lookup[b.spec.ID(h)]; inBuffer {
			continue
		}
		result = append(result, h)
	}
	for slot, state := range ab.states {
		if state == bufferSlotLive {
			result = append(result, ab.handles[slot])
		}
	}
	return result
}

func (b *Buffer[K, T]) Length() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	base := b.base.Load()
	ab := b.active.Load()

	n := 0
	for pos := 0; pos < base.entries.length; pos++ {
		if _, inBuffer := ab.lookup[b.spec.ID(base.entries.get(pos))]; inBuffer {
			continue
		}
		n++
	}
	for _, state := range ab.states {
		if state == bufferSlotLive {
			n++
		}
	}
	return n
}

func (b *Buffer[K, T]) Size() int64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return int64(len(b.base.Load().data) + len(b.active.Load().data))
}

func (b *Buffer[K, T]) Stats() BufferStats {
	b.mu.RLock()
	defer b.mu.RUnlock()
	base := b.base.Load()
	ab := b.active.Load()

	var bufLive, bufTomb, shadow int
	for _, state := range ab.states {
		if state == bufferSlotLive {
			bufLive++
		} else {
			bufTomb++
		}
	}
	for _, v := range ab.lookup {
		if v < 0 {
			shadow++
		}
	}
	return BufferStats{
		BaseEntries:      base.entries.length,
		BaseBytes:        int64(len(base.data)),
		BufferEntries:    bufLive,
		BufferBytes:      int64(len(ab.data)),
		BufferTombstones: bufTomb,
		ShadowDeletes:    shadow,
		Flushes:          b.flushes,
	}
}

// Handle returns the current handle for id, if any.
func (b *Buffer[K, T]) Handle(id uint64) (Handle, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	ab := b.active.Load()
	if slot, ok := ab.lookup[id]; ok {
		if slot < 0 {
			return 0, false
		}
		return ab.handles[slot], true
	}
	base := b.base.Load()
	pos, ok := base.idIndex.lookup(id)
	if !ok {
		return 0, false
	}
	return base.entries.get(int(pos)), true
}

// Range iterates live entries. Stops when fn returns false.
func (b *Buffer[K, T]) Range(fn func(handle Handle, value []byte) bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	base := b.base.Load()
	ab := b.active.Load()

	for pos := 0; pos < base.entries.length; pos++ {
		h := base.entries.get(pos)
		if _, inBuffer := ab.lookup[b.spec.ID(h)]; inBuffer {
			continue
		}
		length := uint32(b.spec.Length(h))
		byteOff, ok := slotOffset(base.header, int(h.Offset()))
		if !ok {
			continue
		}
		if !fn(h, base.data[byteOff:byteOff+length]) {
			return
		}
	}
	for slot, state := range ab.states {
		if state != bufferSlotLive {
			continue
		}
		h := ab.handles[slot]
		length := uint32(b.spec.Length(h))
		off := ab.slotOffsets[slot]
		if !fn(h, ab.data[off:off+length]) {
			return
		}
	}
}

// ---------- Batch builders (O(N), no per-element clones) ----------

func buildIDTable(ids []uint64, ct int) *idTable {
	if len(ids) == 0 {
		return nil
	}
	cap := minIDTableCap
	for cap*6/10 < len(ids) {
		cap <<= 1
	}
	t := &idTable{
		keys:                make([]uint64, cap),
		vals:                make([]int32, cap),
		state:               make([]uint8, cap),
		compactionThreshold: ct,
	}
	for i, id := range ids {
		t.insertOrUpdateInPlace(id, int32(i))
	}
	return t
}

func buildPersistentEntries(handles []Handle) *persistentEntries {
	if len(handles) == 0 {
		return &persistentEntries{}
	}
	numPages := (len(handles) + pageSize - 1) / pageSize
	pe := &persistentEntries{
		length: len(handles),
		pages:  make([][]Handle, numPages),
	}
	for i := 0; i < numPages; i++ {
		start := i * pageSize
		end := start + pageSize
		if end > len(handles) {
			end = len(handles)
		}
		page := make([]Handle, end-start)
		copy(page, handles[start:end])
		pe.pages[i] = page
	}
	return pe
}

func buildSlotToEntryIdentity(n int) *persistentSlotToEntry {
	ps := &persistentSlotToEntry{length: n}
	if n == 0 {
		return ps
	}
	numPages := (n + pageSize - 1) / pageSize
	ps.pages = make([][]int32, numPages)
	for i := 0; i < numPages; i++ {
		page := make([]int32, pageSize)
		for j := range page {
			page[j] = -1
		}
		ps.pages[i] = page
	}
	for slot := 0; slot < n; slot++ {
		ps.pages[slot>>pageShift][slot&pageMask] = int32(slot)
	}
	return ps
}

func buildSlotToEntryFromHandles(handles []Handle, maxSlot int) *persistentSlotToEntry {
	ps := &persistentSlotToEntry{length: maxSlot}
	if maxSlot == 0 {
		return ps
	}
	numPages := (maxSlot + pageSize - 1) / pageSize
	ps.pages = make([][]int32, numPages)
	for i := 0; i < numPages; i++ {
		page := make([]int32, pageSize)
		for j := range page {
			page[j] = -1
		}
		ps.pages[i] = page
	}
	for pos, h := range handles {
		slot := int(h.Offset())
		ps.pages[slot>>pageShift][slot&pageMask] = int32(pos)
	}
	return ps
}