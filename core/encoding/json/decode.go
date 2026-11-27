package json

import (
	"encoding/base64"
	"fmt"
	"math"
	"math/bits"
	"reflect"
	"strconv"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/asaidimu/go-anansi/v8/core/schema/binding"
)

// ============================================================================
// PLAN-DRIVEN DECODER
// ============================================================================
//
// Parses schema-driven JSON straight into the struct's fields through the
// compiled plan. Decisions mirror the container decoder: unknown keys are
// skipped, null leaves a field untouched, integers reject fractional or
// exponent forms, type mismatches error, and missing schema-required fields
// error. Decoded strings are fresh copies — they never alias the input — but
// repeated values are served from the parser's intern cache, so the copies
// are paid once per distinct value rather than once per occurrence.
//
// Every decode reports whether a value was actually stored ("present"). The
// container binder allocates pointer fields only when their slot holds a
// value; an empty object decoded into a *struct therefore leaves the pointer
// nil, which the plan reproduces by decoding into a temporary and publishing
// it only when a leaf was set.

const maxDecodeDepth = 512

type parser struct {
	data []byte
	pos  int
	// scratch is reused as the unescape destination; the cache survives
	// across Unmarshal calls so repeated string values stop allocating.
	scratch []byte
	cache   stringCache
}

// parserPool keeps parser objects — and with them the intern cache and
// unescape scratch buffer — alive across Unmarshal calls, the way
// encoding/json pools its decode state.
var parserPool = sync.Pool{New: func() any { return new(parser) }}

func decodeWithPlan(root *objPlan, data []byte, v any) error {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return fmt.Errorf("json: unmarshal target must be a non-nil pointer to struct, got %T", v)
		}
		rv = rv.Elem()
	}
	ps := parserPool.Get().(*parser)
	defer parserPool.Put(ps)
	ps.data = data
	ps.pos = 0

	// The container path decodes into a fresh container and binds it only on
	// success, so a failed decode leaves the target untouched. Decode into a
	// shallow copy and commit it only after the whole document parses.
	tmp := reflect.New(rv.Type())
	tmp.Elem().Set(rv)
	if _, err := decodeStructObject(root, ps, tmp.UnsafePointer(), 0); err != nil {
		return err
	}
	ps.skipWS()
	if !ps.eof() {
		return fmt.Errorf("json: trailing data after JSON document")
	}
	rv.Set(tmp.Elem())
	return nil
}

// decodeStructObject parses one object against p. The returned flag is true
// when at least one known leaf stored a value (null leaves do not count),
// mirroring binding.Present for a schema object view.
func decodeStructObject(p *objPlan, ps *parser, base unsafe.Pointer, depth int) (bool, error) {
	if depth > maxDecodeDepth {
		return false, fmt.Errorf("json: JSON nesting too deep")
	}
	ps.skipWS()
	if err := ps.expect('{'); err != nil {
		return false, err
	}

	var seenMask uint64
	var seenHeap []bool
	useHeap := p.nRequired > 64
	if useHeap {
		seenHeap = make([]bool, p.nRequired)
	}
	present := false

	if !ps.take('}') {
		for {
			key, keySpan, err := ps.parseKeySpan()
			if err != nil {
				return false, err
			}
			if err := ps.expect(':'); err != nil {
				return false, err
			}

			n := lookupKey(p, key, keySpan)
			if n == nil {
				if err := ps.skipValue(); err != nil {
					return false, err
				}
			} else {
				set, err := decodeField(n, ps, base, depth)
				if err != nil {
					return false, err
				}
				present = present || set
				if n.required {
					idx := requiredPos(p, n)
					if useHeap {
						seenHeap[idx] = true
					} else {
						seenMask |= uint64(1) << uint(idx)
					}
				}
			}

			if ps.take('}') {
				break
			}
			if !ps.take(',') {
				return false, ps.errf("expected ',' or '}' in object, got %q", ps.peek())
			}
		}
	}

	// Missing required fields error, like the schema-driven decoder. A key
	// present with a null value still satisfies the requirement, matching the
	// container decoder's seen-mask bookkeeping.
	for i := 0; i < p.nRequired; i++ {
		seen := seenHeap[i]
		if !useHeap {
			seen = seenMask&(uint64(1)<<uint(i)) != 0
		}
		if !seen {
			return false, fmt.Errorf("json: missing required field %q", p.fields[p.required[i]].name)
		}
	}
	return present, nil
}

// requiredPos returns the compact position of n among the plan's required
// fields.
func requiredPos(p *objPlan, n *fieldNode) int {
	for i, r := range p.required {
		if &p.fields[r] == n {
			return i
		}
	}
	return 0
}

// parseKeySpan consumes a JSON string and returns it either as a parsed
// string (escaped keys) or as a raw span into the input (the common case),
// which lets key lookup run allocation-free.
func (ps *parser) parseKeySpan() (string, []byte, error) {
	ps.skipWS()
	if ps.eof() || ps.data[ps.pos] != '"' {
		return "", nil, ps.errf("expected string")
	}
	ps.pos++
	start := ps.pos
	for ps.pos < len(ps.data) {
		c := ps.data[ps.pos]
		if c == '"' {
			span := ps.data[start:ps.pos]
			ps.pos++
			return "", span, nil
		}
		if c == '\\' || c < 0x20 {
			break
		}
		ps.pos++
	}
	// Rewind to the opening quote: parseString expects to consume it.
	ps.pos = start - 1
	s, err := ps.parseString()
	return s, nil, err
}

// lookupKey resolves a raw key span against the plan's field names without
// allocating; escaped keys fall back to the parsed string. Linear scan keeps
// small objects (the overwhelmingly common DTO shape) free of map hashing;
// wide objects use the map.
func lookupKey(p *objPlan, key string, span []byte) *fieldNode {
	if len(p.fields) <= 24 {
		for i := range p.fields {
			n := &p.fields[i]
			if len(n.name) == len(span) && equalStringBytes(n.name, span) {
				return n
			}
		}
		if key == "" {
			return nil
		}
		return p.byName[key]
	}
	if key != "" {
		return p.byName[key]
	}
	if s := byteString(span); s != "" {
		return p.byName[s]
	}
	return p.byName[string(span)]
}

func equalStringBytes(s string, b []byte) bool {
	for i := range b {
		if s[i] != b[i] {
			return false
		}
	}
	return true
}

func byteString(b []byte) string {
	return unsafe.String(unsafe.SliceData(b), len(b))
}

// decodeField decodes one JSON value into every Go field bound to its name.
// Synthetic dotted-path nodes write straight into the containing struct.
// A null value is absence: consume it and leave every binding untouched.
func decodeField(n *fieldNode, ps *parser, base unsafe.Pointer, depth int) (bool, error) {
	ps.skipWS()
	if ps.peek() == 'n' {
		return false, ps.parseNull()
	}
	if n.synthetic {
		return decodeStructObject(n.child, ps, base, depth+1)
	}
	if len(n.binds) == 0 {
		return false, fmt.Errorf("json: field %q has no bindable target", n.name)
	}

	fp := unsafe.Pointer(uintptr(base) + n.binds[0].offset)
	present, err := decodeValue(&n.valuePlan, ps, fp, depth)
	if err != nil {
		return false, err
	}
	// Duplicate tags all receive the decoded value, as the container binder
	// rebinds every flattened field carrying the same schema name.
	if len(n.binds) > 1 {
		src := reflect.NewAt(n.typ, fp).Elem()
		for _, b := range n.binds[1:] {
			dst := reflect.NewAt(n.typ, unsafe.Pointer(uintptr(base)+b.offset)).Elem()
			dst.Set(src)
		}
	}
	return present, nil
}

// decodeValue decodes a non-null JSON value into fp, reporting whether a slot
// was actually set. n.decErr (if any) is the field-level failure the container
// path would raise when it encounters this value; it surfaces here rather
// than at plan-build time so an omitted or null field stays harmless.
func decodeValue(n *valuePlan, ps *parser, fp unsafe.Pointer, depth int) (bool, error) {
	if n.decErr != nil {
		return false, n.decErr
	}
	switch n.kind {
	case kString:
		s, err := ps.parseString()
		if err != nil {
			return false, err
		}
		*(*string)(fp) = s
		return true, nil
	case kInt:
		v, err := ps.parseInteger()
		if err != nil {
			return false, err
		}
		if err := setInt(fp, n.size, v); err != nil {
			return false, err
		}
		return true, nil
	case kUint:
		v, err := ps.parseInteger()
		if err != nil {
			return false, err
		}
		if v < 0 {
			return false, ps.errf("expected unsigned integer, got %d", v)
		}
		if err := setUint(fp, n.size, uint64(v)); err != nil {
			return false, err
		}
		return true, nil
	case kFloat:
		f, err := ps.parseFloat()
		if err != nil {
			return false, err
		}
		if n.size == 4 {
			*(*float32)(fp) = float32(f)
		} else {
			*(*float64)(fp) = f
		}
		return true, nil
	case kBool:
		b, err := ps.parseBool()
		if err != nil {
			return false, err
		}
		*(*bool)(fp) = b
		return true, nil
	case kBytes:
		s, err := ps.parseString()
		if err != nil {
			return false, err
		}
		*(*[]byte)(fp) = decodeBytesValue(s)
		return true, nil
	case kTime:
		// time.Time is an opaque object in the schema: an object body is
		// consumed but no leaf is set, so the field (or its pointer) stays
		// zero. Anything other than an object is a type mismatch.
		ps.skipWS()
		if ps.peek() != '{' {
			return false, ps.errf("expected '{', got %q", ps.peek())
		}
		return false, ps.skipValue()
	case kObject:
		return decodeStructObject(n.child, ps, fp, depth+1)
	case kPtr:
		return decodePointer(n, ps, fp, depth)
	case kArrayObject:
		return decodeArrayObject(n, ps, fp, depth)
	case kArrayTime:
		return decodeArrayTime(n, ps, fp, depth)
	case kArrayString, kArrayInt, kArrayUint, kArrayFloat, kArrayBool:
		return decodeArray(n, ps, fp)
	case kGeometry:
		return decodeGeometry(n, ps, fp)
	case kRecord, kUnknown:
		v, err := ps.parseAny()
		if err != nil {
			return false, err
		}
		if err := coerceValue(n, fp, v); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, fmt.Errorf("json: unsupported plan kind %d", n.kind)
	}
}

// decodePointer mirrors the container binder: reuse an existing pointed-to
// value, allocate only when the pointer is nil, and publish a freshly
// allocated element only when decoding actually stored a value.
func decodePointer(n *valuePlan, ps *parser, fp unsafe.Pointer, depth int) (bool, error) {
	p := *(*unsafe.Pointer)(fp)
	allocated := p == nil
	if allocated {
		p = reflect.New(n.elemType).UnsafePointer()
	}
	present, err := decodeValue(n.elem, ps, p, depth)
	if err != nil {
		return false, err
	}
	if present && allocated {
		*(*unsafe.Pointer)(fp) = p
	}
	return present, nil
}

// coerceValue writes a dynamically parsed value into a field using the
// binder's coercion rules. The container binder can panic on shapes it
// cannot convert (e.g. a non-string map key); surface that as a decode error
// instead of propagating a panic to the caller.
func coerceValue(n *valuePlan, fp unsafe.Pointer, v any) (err error) {
	fv := reflect.NewAt(n.typ, fp).Elem()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("json: cannot decode %s into %s: %v", valueTypeName(v), n.typ, r)
		}
	}()
	return binding.SetFieldValue(fv, v)
}

func valueTypeName(v any) string {
	if v == nil {
		return "null"
	}
	return reflect.TypeOf(v).String()
}

func setInt(fp unsafe.Pointer, size uint8, v int64) error {
	switch size {
	case 1:
		if v < math.MinInt8 || v > math.MaxInt8 {
			return overflowErr(v, "int8")
		}
		*(*int8)(fp) = int8(v)
	case 2:
		if v < math.MinInt16 || v > math.MaxInt16 {
			return overflowErr(v, "int16")
		}
		*(*int16)(fp) = int16(v)
	case 4:
		if v < math.MinInt32 || v > math.MaxInt32 {
			return overflowErr(v, "int32")
		}
		*(*int32)(fp) = int32(v)
	default:
		*(*int64)(fp) = v
	}
	return nil
}

func setUint(fp unsafe.Pointer, size uint8, v uint64) error {
	switch size {
	case 1:
		if v > math.MaxUint8 {
			return overflowErr(int64(v), "uint8")
		}
		*(*uint8)(fp) = uint8(v)
	case 2:
		if v > math.MaxUint16 {
			return overflowErr(int64(v), "uint16")
		}
		*(*uint16)(fp) = uint16(v)
	case 4:
		if v > math.MaxUint32 {
			return overflowErr(int64(v), "uint32")
		}
		*(*uint32)(fp) = uint32(v)
	default:
		*(*uint64)(fp) = v
	}
	return nil
}

func overflowErr(v int64, typ string) error {
	return fmt.Errorf("json: value %d overflows %s", v, typ)
}

// decodeBytesValue mirrors the codec's bytes read-back: invalid base64 is
// tolerated as raw text so hand-written JSON still loads.
func decodeBytesValue(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return []byte(s)
	}
	return b
}

func decodeArrayObject(n *valuePlan, ps *parser, fp unsafe.Pointer, depth int) (bool, error) {
	ps.skipWS()
	if ps.peek() != '[' {
		return false, ps.errf("expected array")
	}
	ps.pos++
	h := (*sliceHeader)(fp)
	// Decoding replaces the field's contents; it never appends to elements
	// left over from a previous decode into the same target (the container
	// path always binds a fresh slice).
	h.len = 0
	if ps.take(']') {
		setEmptySlice(fp, n)
		return true, nil
	}
	for {
		if h.len == h.cap {
			growSlice(n, h)
		}
		ep := unsafe.Pointer(uintptr(h.data) + uintptr(h.len)*n.elemSize)
		h.len++
		if n.elemPtr {
			p := reflect.New(n.elemType.Elem())
			if _, err := decodeStructObject(n.child, ps, p.UnsafePointer(), depth+1); err != nil {
				return false, err
			}
			*(*unsafe.Pointer)(ep) = p.UnsafePointer()
		} else if _, err := decodeStructObject(n.child, ps, ep, depth+1); err != nil {
			return false, err
		}
		if ps.take(']') {
			return true, nil
		}
		if !ps.take(',') {
			return false, ps.errf("expected ',' or ']' in array, got %q", ps.peek())
		}
	}
}

// decodeArrayTime consumes an array of opaque time objects. Each object
// leaves its element zero; a pointer element still gets allocated, as the
// container's array-of-object binder allocates a child per element.
func decodeArrayTime(n *valuePlan, ps *parser, fp unsafe.Pointer, depth int) (bool, error) {
	ps.skipWS()
	if ps.peek() != '[' {
		return false, ps.errf("expected array")
	}
	ps.pos++
	h := (*sliceHeader)(fp)
	h.len = 0
	if ps.take(']') {
		setEmptySlice(fp, n)
		return true, nil
	}
	for {
		if h.len == h.cap {
			growSlice(n, h)
		}
		ep := unsafe.Pointer(uintptr(h.data) + uintptr(h.len)*n.elemSize)
		h.len++
		ps.skipWS()
		if ps.peek() != '{' {
			return false, ps.errf("expected '{', got %q", ps.peek())
		}
		if err := ps.skipValue(); err != nil {
			return false, err
		}
		if n.elemPtr {
			*(*unsafe.Pointer)(ep) = reflect.New(n.elemType.Elem()).UnsafePointer()
		}
		_ = depth
		if ps.take(']') {
			return true, nil
		}
		if !ps.take(',') {
			return false, ps.errf("expected ',' or ']' in array, got %q", ps.peek())
		}
	}
}

// setEmptySlice stores the plan's shared zero-length, non-nil slice header at
// fp, matching what the container round-trip produces for an empty JSON
// array. Its len and cap are zero, so handing the same header to every field
// is safe: any append reallocates instead of writing into shared storage.
func setEmptySlice(fp unsafe.Pointer, n *valuePlan) {
	*(*sliceHeader)(fp) = n.emptyHdr
}

// growSlice doubles a slice in place through its header. Growth allocates
// through the plan's array ladder — one reflect.New of a [cap]elem type —
// because reflect.MakeSlice boxes a second, header-shaped object for its
// Value on every call. The initialized prefix is copied with reflect.Copy,
// which runs the GC's write barriers for pointer-bearing elements (strings,
// slices, child structs): a raw byte copy would move pointers into the new
// backing array without shading them, which is unsafe during a concurrent
// collection. h.data (an unsafe.Pointer field) keeps the new backing
// reachable afterwards.
func growSlice(n *valuePlan, h *sliceHeader) {
	newCap := h.cap * 2
	if newCap == 0 {
		newCap = 4
	}

	var old reflect.Value
	if h.len > 0 {
		old = reflect.NewAt(n.sliceType, unsafe.Pointer(h)).Elem().Slice(0, h.len)
	}

	var nd unsafe.Pointer
	if i := bits.Len32(uint32(newCap)) - 3; i >= 0 && i < len(n.growTypes) && newCap&(newCap-1) == 0 {
		arr := reflect.New(n.growTypes[i]).Elem()
		if h.len > 0 {
			reflect.Copy(arr.Slice(0, h.len), old)
		}
		nd = arr.Addr().UnsafePointer()
	} else {
		ns := reflect.MakeSlice(n.sliceType, newCap, newCap)
		if h.len > 0 {
			reflect.Copy(ns.Slice(0, h.len), old)
		}
		nd = ns.UnsafePointer()
	}
	h.data = nd
	h.cap = newCap
}

// decodeArray walks a JSON array of leaves, writing each element at its slot
// in the (grown) backing array. The element decode is a direct switch on the
// plan's kind: a closure here would escape and cost an allocation per array.
func decodeArray(n *valuePlan, ps *parser, fp unsafe.Pointer) (bool, error) {
	ps.skipWS()
	if ps.peek() != '[' {
		return false, ps.errf("expected array")
	}
	ps.pos++
	h := (*sliceHeader)(fp)
	// Decoding replaces the field's contents (see decodeArrayObject).
	h.len = 0
	if ps.take(']') {
		setEmptySlice(fp, n)
		return true, nil
	}
	for {
		if h.len == h.cap {
			growSlice(n, h)
		}
		slot := unsafe.Pointer(uintptr(h.data) + uintptr(h.len)*n.elemSize)
		h.len++
		ep := slot
		var p unsafe.Pointer
		if n.elemPtr {
			p = reflect.New(n.elemType.Elem()).UnsafePointer()
			ep = p
		}
		var err error
		switch n.kind {
		case kArrayString:
			var s string
			if s, err = ps.parseString(); err == nil {
				*(*string)(ep) = s
			}
		case kArrayInt:
			var v int64
			if v, err = ps.parseInteger(); err == nil {
				err = setInt(ep, n.size, v)
			}
		case kArrayUint:
			var v int64
			if v, err = ps.parseInteger(); err == nil {
				if v < 0 {
					return false, ps.errf("expected unsigned integer, got %d", v)
				}
				err = setUint(ep, n.size, uint64(v))
			}
		case kArrayFloat:
			var f float64
			if f, err = ps.parseFloat(); err == nil {
				if n.size == 4 {
					*(*float32)(ep) = float32(f)
				} else {
					*(*float64)(ep) = f
				}
			}
		case kArrayBool:
			var b bool
			if b, err = ps.parseBool(); err == nil {
				*(*bool)(ep) = b
			}
		default:
			return false, fmt.Errorf("json: unsupported plan kind %d", n.kind)
		}
		if err != nil {
			return false, err
		}
		if n.elemPtr {
			*(*unsafe.Pointer)(slot) = p
		}
		if ps.take(']') {
			return true, nil
		}
		if !ps.take(',') {
			return false, ps.errf("expected ',' or ']' in array, got %q", ps.peek())
		}
	}
}

// decodeGeometry parses an array of rings into the field's [][]float64 (or
// [][]float32, whose coordinates the binder rejects on read-back).
func decodeGeometry(n *valuePlan, ps *parser, fp unsafe.Pointer) (bool, error) {
	ps.skipWS()
	if ps.peek() != '[' {
		return false, ps.errf("expected array")
	}
	ps.pos++
	h := (*sliceHeader)(fp)
	h.len = 0
	if ps.take(']') {
		setEmptySlice(fp, n)
		return true, nil
	}
	for {
		if h.len == h.cap {
			growSlice(n, h)
		}
		ringSlot := unsafe.Pointer(uintptr(h.data) + uintptr(h.len)*n.elemSize)
		h.len++
		ps.skipWS()
		if ps.peek() != '[' {
			return false, ps.errf("expected '[' in geometry, got %q", ps.peek())
		}
		ps.pos++
		rh := (*sliceHeader)(ringSlot)
		rh.len = 0
		for {
			if rh.len == rh.cap {
				growRing(n, rh)
			}
			v := unsafe.Pointer(uintptr(rh.data) + uintptr(rh.len)*uintptr(n.size))
			rh.len++
			f, err := ps.parseFloat()
			if err != nil {
				return false, err
			}
			if n.size == 4 {
				return false, fmt.Errorf("binding: expected number, got float32")
			}
			*(*float64)(v) = f
			if ps.take(']') {
				break
			}
			if !ps.take(',') {
				return false, ps.errf("expected ',' or ']' in geometry ring, got %q", ps.peek())
			}
		}
		if ps.take(']') {
			return true, nil
		}
		if !ps.take(',') {
			return false, ps.errf("expected ',' or ']' in geometry, got %q", ps.peek())
		}
	}
}

// growRing grows one geometry ring in place. Ring elements are float64 (the
// only accepted coordinate width), so the backing array is allocated directly
// with the right type and copied with reflect.Copy for GC safety.
func growRing(n *valuePlan, h *sliceHeader) {
	newCap := h.cap * 2
	if newCap == 0 {
		newCap = 8
	}
	var old reflect.Value
	if h.len > 0 {
		old = reflect.NewAt(reflect.TypeFor[[]float64](), unsafe.Pointer(h)).Elem().Slice(0, h.len)
	}
	ns := reflect.MakeSlice(reflect.TypeFor[[]float64](), newCap, newCap)
	if h.len > 0 {
		reflect.Copy(ns, old)
	}
	h.data = ns.UnsafePointer()
	h.cap = newCap
}

// ----------------------------------------------------------------------------
// Dynamic JSON values
// ----------------------------------------------------------------------------

// parseAny parses an arbitrary JSON value. Numbers decode to int64 when
// integral and float64 otherwise, matching the container parser.
func (ps *parser) parseAny() (any, error) {
	ps.skipWS()
	switch c := ps.peek(); {
	case c == '"':
		return ps.parseString()
	case c == '{':
		return ps.parseObjectAny()
	case c == '[':
		return ps.parseArrayAny()
	case c == 't':
		if err := ps.literal("true"); err != nil {
			return nil, err
		}
		return true, nil
	case c == 'f':
		if err := ps.literal("false"); err != nil {
			return nil, err
		}
		return false, nil
	case c == 'n':
		if err := ps.literal("null"); err != nil {
			return nil, err
		}
		return nil, nil
	case c == '-' || isDigit(c):
		lit, err := ps.numberLit()
		if err != nil {
			return nil, err
		}
		for _, ch := range lit {
			if ch == '.' || ch == 'e' || ch == 'E' {
				return strconv.ParseFloat(string(lit), 64)
			}
		}
		return strconv.ParseInt(string(lit), 10, 64)
	default:
		return nil, ps.errf("unexpected byte %q", c)
	}
}

func (ps *parser) parseObjectAny() (map[string]any, error) {
	out := map[string]any{}
	if err := ps.expect('{'); err != nil {
		return nil, err
	}
	if ps.take('}') {
		return out, nil
	}
	for {
		key, err := ps.parseString()
		if err != nil {
			return nil, err
		}
		if err := ps.expect(':'); err != nil {
			return nil, err
		}
		v, err := ps.parseAny()
		if err != nil {
			return nil, err
		}
		out[key] = v
		if ps.take('}') {
			return out, nil
		}
		if !ps.take(',') {
			return nil, ps.errf("expected ',' or '}' in object, got %q", ps.peek())
		}
	}
}

func (ps *parser) parseArrayAny() ([]any, error) {
	out := make([]any, 0, 8)
	ps.skipWS()
	if ps.peek() != '[' {
		return nil, ps.errf("expected array")
	}
	ps.pos++
	if ps.take(']') {
		return out, nil
	}
	for {
		v, err := ps.parseAny()
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		if ps.take(']') {
			return out, nil
		}
		if !ps.take(',') {
			return nil, ps.errf("expected ',' or ']' in array, got %q", ps.peek())
		}
	}
}

// ----------------------------------------------------------------------------
// JSON primitives
// ----------------------------------------------------------------------------

func (ps *parser) eof() bool { return ps.pos >= len(ps.data) }

func (ps *parser) peek() byte {
	if ps.eof() {
		return 0
	}
	return ps.data[ps.pos]
}

func (ps *parser) errf(format string, args ...any) error {
	return fmt.Errorf("json: "+format, args...)
}

func (ps *parser) skipWS() {
	for ps.pos < len(ps.data) {
		switch ps.data[ps.pos] {
		case ' ', '\t', '\n', '\r':
			ps.pos++
		default:
			return
		}
	}
}

// take consumes b if it is the next non-whitespace byte, mirroring the
// codec parser's whitespace-tolerant scanning between tokens.
func (ps *parser) take(b byte) bool {
	ps.skipWS()
	if !ps.eof() && ps.data[ps.pos] == b {
		ps.pos++
		return true
	}
	return false
}

func (ps *parser) expect(b byte) error {
	if ps.take(b) {
		return nil
	}
	if ps.eof() {
		return ps.errf("unexpected end of input, expected %q", string(b))
	}
	return ps.errf("expected %q, got %q", string(b), string(ps.data[ps.pos]))
}

func (ps *parser) literal(word string) error {
	if ps.pos+len(word) <= len(ps.data) && string(ps.data[ps.pos:ps.pos+len(word)]) == word {
		ps.pos += len(word)
		return nil
	}
	return ps.errf("invalid literal")
}

func (ps *parser) parseNull() error {
	return ps.literal("null")
}

func (ps *parser) parseBool() (bool, error) {
	ps.skipWS()
	if ps.take('t') {
		return true, ps.literal("rue")
	}
	if ps.take('f') {
		return false, ps.literal("alse")
	}
	return false, ps.errf("expected boolean")
}

func (ps *parser) parseString() (string, error) {
	ps.skipWS()
	if ps.eof() || ps.data[ps.pos] != '"' {
		return "", ps.errf("expected string")
	}
	ps.pos++
	start := ps.pos

	for ps.pos < len(ps.data) {
		c := ps.data[ps.pos]
		if c == '"' {
			s := ps.makeString(ps.data[start:ps.pos])
			ps.pos++
			return s, nil
		}
		if c == '\\' || c < 0x20 {
			break
		}
		ps.pos++
	}

	ps.pos = start
	return ps.parseStringSlow()
}

func (ps *parser) parseStringSlow() (string, error) {
	// Copy the raw literal and unescape into it. Escaped quotes are skipped
	// so the scan finds the real closing quote.
	start := ps.pos
	for ps.pos < len(ps.data) {
		c := ps.data[ps.pos]
		if c == '"' {
			raw := ps.data[start:ps.pos]
			ps.pos++
			return ps.unescapeJSON(raw)
		}
		if c == '\\' {
			ps.pos += 2
			continue
		}
		if c < 0x20 {
			return "", ps.errf("control character in string")
		}
		ps.pos++
	}
	return "", ps.errf("unterminated string")
}

// unescapeJSON decodes a raw JSON string body (no surrounding quotes) into a
// string, reusing the parser's scratch buffer and intern cache.
func (ps *parser) unescapeJSON(raw []byte) (string, error) {
	out := ps.scratch[:0]
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c != '\\' {
			if c < 0x20 {
				return "", fmt.Errorf("json: control character in string")
			}
			out = append(out, c)
			continue
		}
		i++
		if i >= len(raw) {
			return "", fmt.Errorf("json: unterminated escape")
		}
		switch raw[i] {
		case '"':
			out = append(out, '"')
		case '\\':
			out = append(out, '\\')
		case '/':
			out = append(out, '/')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			r, n, err := decodeUnicodeEscape(raw[i+1:])
			if err != nil {
				return "", err
			}
			i += n
			out = utf8.AppendRune(out, r)
		default:
			return "", fmt.Errorf("json: invalid escape %q", string(raw[i]))
		}
	}
	s := ps.makeString(out)
	ps.scratch = out
	return s, nil
}

// decodeUnicodeEscape decodes \uXXXX at the head of b, joining surrogate
// pairs. It returns the rune and the number of bytes consumed (excluding the
// leading 'u'). The logic — including consuming a second escape even when it
// does not form a valid pair — mirrors the schema-driven JSON codec so both
// decode paths produce identical strings.
func decodeUnicodeEscape(b []byte) (rune, int, error) {
	if len(b) < 4 {
		return 0, 0, fmt.Errorf("json: truncated unicode escape")
	}
	r, err := parseHex4(b[:4])
	if err != nil {
		return 0, 0, err
	}
	if utf16.IsSurrogate(r) {
		if len(b) >= 10 && b[4] == '\\' && b[5] == 'u' {
			lo, err := parseHex4(b[6:10])
			if err != nil {
				return 0, 0, err
			}
			if dec := utf16.DecodeRune(r, lo); dec != utf8.RuneError {
				r = dec
			}
			return r, 10, nil
		}
	}
	return r, 4, nil
}

func parseHex4(b []byte) (rune, error) {
	var v rune
	for _, c := range b {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			v |= rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= rune(c-'A') + 10
		default:
			return 0, fmt.Errorf("json: invalid unicode escape")
		}
	}
	return v, nil
}

// numberLit scans a JSON number token.
func (ps *parser) numberLit() ([]byte, error) {
	ps.skipWS()
	start := ps.pos
	if ps.take('-') {
	}
	if ps.eof() {
		return nil, ps.errf("expected number")
	}
	if ps.peek() == '0' {
		ps.pos++
		// Strict JSON forbids leading zeros ("01", "-01").
		if !ps.eof() && ps.data[ps.pos] >= '0' && ps.data[ps.pos] <= '9' {
			return nil, ps.errf("leading zero in number")
		}
	} else if c := ps.peek(); c >= '1' && c <= '9' {
		for !ps.eof() && ps.data[ps.pos] >= '0' && ps.data[ps.pos] <= '9' {
			ps.pos++
		}
	} else {
		return nil, ps.errf("expected number")
	}
	if !ps.eof() && ps.data[ps.pos] == '.' {
		ps.pos++
		if ps.eof() || ps.data[ps.pos] < '0' || ps.data[ps.pos] > '9' {
			return nil, ps.errf("expected digit after '.'")
		}
		for !ps.eof() && ps.data[ps.pos] >= '0' && ps.data[ps.pos] <= '9' {
			ps.pos++
		}
	}
	if !ps.eof() && (ps.data[ps.pos] == 'e' || ps.data[ps.pos] == 'E') {
		ps.pos++
		if !ps.eof() && (ps.data[ps.pos] == '+' || ps.data[ps.pos] == '-') {
			ps.pos++
		}
		if ps.eof() || ps.data[ps.pos] < '0' || ps.data[ps.pos] > '9' {
			return nil, ps.errf("expected digit in exponent")
		}
		for !ps.eof() && ps.data[ps.pos] >= '0' && ps.data[ps.pos] <= '9' {
			ps.pos++
		}
	}
	if ps.pos == start {
		return nil, ps.errf("expected number")
	}
	return ps.data[start:ps.pos], nil
}

func (ps *parser) parseInteger() (int64, error) {
	lit, err := ps.numberLit()
	if err != nil {
		return 0, err
	}
	for _, c := range lit {
		if c == '.' || c == 'e' || c == 'E' {
			return 0, ps.errf("expected integer, got %q", lit)
		}
	}
	n, err := strconv.ParseInt(string(lit), 10, 64)
	if err != nil {
		return 0, ps.errf("invalid integer %q", lit)
	}
	return n, nil
}

func (ps *parser) parseFloat() (float64, error) {
	lit, err := ps.numberLit()
	if err != nil {
		return 0, err
	}
	f, err := strconv.ParseFloat(string(lit), 64)
	if err != nil {
		return 0, ps.errf("invalid number %q", lit)
	}
	return f, nil
}

// skipValue consumes one JSON value of any shape without interpreting it.
func (ps *parser) skipValue() error {
	return ps.skipValueDepth(0)
}

func (ps *parser) skipValueDepth(depth int) error {
	if depth > maxDecodeDepth {
		return ps.errf("JSON nesting too deep")
	}
	ps.skipWS()
	if ps.eof() {
		return ps.errf("unexpected end of input")
	}
	switch c := ps.peek(); c {
	case '"':
		_, err := ps.parseString()
		return err
	case '{':
		ps.pos++
		if ps.take('}') {
			return nil
		}
		for {
			if _, _, err := ps.parseKeySpan(); err != nil {
				return err
			}
			if err := ps.expect(':'); err != nil {
				return err
			}
			if err := ps.skipValueDepth(depth + 1); err != nil {
				return err
			}
			if ps.take('}') {
				return nil
			}
			if !ps.take(',') {
				return ps.errf("expected ',' or '}' in object, got %q", ps.peek())
			}
		}
	case '[':
		ps.pos++
		if ps.take(']') {
			return nil
		}
		for {
			if err := ps.skipValueDepth(depth + 1); err != nil {
				return err
			}
			if ps.take(']') {
				return nil
			}
			if !ps.take(',') {
				return ps.errf("expected ',' or ']' in array, got %q", ps.peek())
			}
		}
	case 't':
		return ps.literal("true")
	case 'f':
		return ps.literal("false")
	case 'n':
		return ps.literal("null")
	default:
		_, err := ps.numberLit()
		return err
	}
}
