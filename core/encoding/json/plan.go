package json

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/asaidimu/go-anansi/v8/core/schema/binding"
	"github.com/asaidimu/go-anansi/v8/core/schema/definition"
)

// ============================================================================
// TYPE PLAN COMPILER
// ============================================================================
//
// The plan compiles, once per Go type, a static tree describing exactly how the
// struct maps to and from JSON bytes: field offsets, precomputed escaped key
// literals, per-field codecs, schema required-field flags, and dotted-tag
// grouping. Marshal and Unmarshal run that tree directly — no per-call
// reflection, boxing, path resolution, or container traffic for the shapes
// whose semantics are static.
//
// Shapes the container path rejects outright (time.Time on write, []byte on
// write, unsupported integer/float widths on write, non-string map keys on
// read, …) are still compiled, but their node carries an error that surfaces
// only when that value is actually encoded or decoded. This mirrors the
// container path's field-at-a-time failures (e.g. an omitempty int8 field is
// harmless when zero) without any whole-object fallback.
//
// Dynamic shapes (maps, interface values, fixed arrays, nested unknown
// slices) compile to nodes that normalize through binding.NormalizeValue on
// write and bind through binding.SetFieldValue on read — exactly the value
// semantics the container walker uses — while the surrounding object tree
// remains plan-driven.

type fieldKind uint8

const (
	kString fieldKind = iota
	kInt              // signed integer, storage width in size
	kUint             // unsigned integer, storage width in size
	kFloat            // float32 or float64
	kBool
	kBytes // []byte: decodable, not encodable through the container coercion
	kTime  // time.Time: decodable as an opaque object, not encodable
	kObject
	kPtr
	kArrayObject
	kArrayTime
	kArrayString
	kArrayInt
	kArrayUint
	kArrayFloat
	kArrayBool
	kGeometry // [][]float64 (or [][]float32, which the container rejects on write)
	kRecord   // map[string]T
	kUnknown  // interface, fixed array, uintptr, nested unknown slices, …
)

// maxPlanDepth bounds object nesting. Recursive Go types are handled by the
// builder's per-type/per-slot memo; this is a safety net for pathological
// anonymous nesting, not a reachable limit for ordinary structs.
const maxPlanDepth = 256

var errDepth = fmt.Errorf("json: struct nesting too deep to compile")

type valuePlan struct {
	kind fieldKind
	typ  reflect.Type // Go type of the value slot itself
	size uint8        // numeric storage width (scalars and array elements)

	child *objPlan // kObject / kArrayObject element plan
	elem  *valuePlan

	// Slice machinery (kArray*, kBytes, kGeometry).
	elemType  reflect.Type // element type (pointer type for slices of pointers)
	elemSize  uintptr
	elemPtr   bool
	sliceType reflect.Type
	emptyHdr  sliceHeader
	growTypes []reflect.Type

	// encErr / decErr surface field-level failures exactly when the field is
	// actually encoded or decoded. A nil error means the node is usable.
	encErr error
	decErr error
}

type fieldBind struct {
	offset    uintptr
	omitEmpty bool
	zeroFn    func(unsafe.Pointer) bool
}

type fieldNode struct {
	valuePlan

	name      string
	keyLit    []byte // `"name":` with JSON escaping applied, precomputed
	binds     []fieldBind
	required  bool
	synthetic bool // dotted-tag grouping: maps straight onto the parent base
}

type objPlan struct {
	fields    []fieldNode // emit order (subtree-min name order, see sortFields)
	byName    map[string]*fieldNode
	required  []int16 // indices into fields of schema-required entries
	nRequired int
	sizeHint  int
}

type planEntry struct {
	root *objPlan
	err  error
}

var planCache sync.Map // reflect.Type -> *planEntry

// initSliceGrowth precomputes the allocation machinery for a slice field:
// the header of a shared zero-length, non-nil slice (an empty JSON array is
// decoded by copying it in) and the typed array ladder growth allocates
// through. Each doubling is a single reflect.New of a [cap]elem type;
// reflect.MakeSlice would box a second, header-shaped object for its Value
// on every call.
func initSliceGrowth(n *valuePlan, elem reflect.Type) {
	n.elemType = elem
	n.sliceType = reflect.SliceOf(elem)
	n.elemSize = elem.Size()
	v := reflect.MakeSlice(n.sliceType, 0, 0)
	n.emptyHdr = sliceHeader{data: v.UnsafePointer(), len: 0, cap: 0}
	for cap := 4; cap <= 1024; cap *= 2 {
		n.growTypes = append(n.growTypes, reflect.ArrayOf(cap, elem))
	}
}

var timeType = reflect.TypeFor[time.Time]()

// planFor returns the cached compiled encode plan for t (a struct type).
// Compilation failures are cached too, so unsupported types pay the probe once.
func planFor(t reflect.Type) *planEntry {
	if v, ok := planCache.Load(t); ok {
		return v.(*planEntry)
	}
	e := &planEntry{}
	root, err := buildPlan(t, nil, 0, 0)
	if err != nil {
		e.err = err
	} else {
		e.root = root
	}
	actual, _ := planCache.LoadOrStore(t, e)
	return actual.(*planEntry)
}

// planForDecode builds (or loads) the plan with schema required-flags bound
// in, via the same cached pool the container path uses.
func planForDecode(t reflect.Type) (*planEntry, error) {
	key := decodePlanKey{t}
	if v, ok := planCache.Load(key); ok {
		e := v.(*planEntry)
		return e, e.err
	}
	pool, err := binding.PoolForType(t)
	if err != nil {
		e := &planEntry{err: err}
		actual, _ := planCache.LoadOrStore(key, e)
		return actual.(*planEntry), actual.(*planEntry).err
	}
	root, err := buildPlan(t, pool.CS, 0, 0)
	e := &planEntry{err: err}
	if err == nil {
		e.root = root
	}
	actual, _ := planCache.LoadOrStore(key, e)
	return actual.(*planEntry), actual.(*planEntry).err
}

type decodePlanKey struct{ t reflect.Type }

// slotFieldIndex returns the position of name within a schema slot, or -1.
func slotFieldIndex(cs *definition.CompiledSchema, slot definition.SchemaSlot, name string) int {
	for j := uint16(0); j < slot.FieldCount; j++ {
		if cs.FieldsMeta[int(slot.FieldStart)+int(j)].Name == name {
			return int(j)
		}
	}
	return -1
}

// ----------------------------------------------------------------------------
// Builder
// ----------------------------------------------------------------------------

type planKey struct {
	t    reflect.Type
	slot int
}

type planBuilder struct {
	cs   *definition.CompiledSchema
	memo map[planKey]*objPlan
}

// buildPlan compiles t's fields into an objPlan. When cs is non-nil the schema
// slot at slotIdx supplies required flags and per-child slots.
func buildPlan(t reflect.Type, cs *definition.CompiledSchema, slotIdx int, depth int) (*objPlan, error) {
	b := &planBuilder{cs: cs, memo: make(map[planKey]*objPlan)}
	return b.build(t, slotIdx, depth)
}

// buildField is the schema-independent tree node assembled from FieldSpecs
// before the final objPlan is frozen. Intermediate dotted-path segments create
// synthetic nodes that only group JSON keys; they do not advance the base
// pointer because their leaves live in the same Go struct as their siblings.
type buildObj struct {
	fields []*buildField
	byName map[string]*buildField
}

type buildField struct {
	name      string
	leaf      bool
	synthetic bool
	typ       reflect.Type
	binds     []fieldBind
	children  *buildObj
	required  bool
	fd        definition.FieldDescriptor
	hasFD     bool
}

func newBuildObj() *buildObj {
	return &buildObj{byName: make(map[string]*buildField)}
}

func (o *buildObj) add(f *buildField) {
	o.fields = append(o.fields, f)
	o.byName[f.name] = f
}

func (b *planBuilder) build(t reflect.Type, slotIdx int, depth int) (*objPlan, error) {
	if depth > maxPlanDepth {
		return nil, errDepth
	}
	if b.cs != nil && (slotIdx < 0 || slotIdx >= len(b.cs.Schemas)) {
		return nil, fmt.Errorf("json: schema slot %d out of range", slotIdx)
	}
	// A type already under construction at the same schema slot is recursive
	// (through a pointer, slice, or map). Reuse the in-progress plan; its fields
	// are filled before the enclosing compile returns. Different slots get
	// separate plans because their required-field sets can differ.
	key := planKey{t: t, slot: slotIdx}
	if p, ok := b.memo[key]; ok {
		return p, nil
	}
	specs, err := binding.FieldsForType(t)
	if err != nil {
		return nil, err
	}

	p := &objPlan{byName: make(map[string]*fieldNode, len(specs))}
	b.memo[key] = p

	root := newBuildObj()
	for i := range specs {
		spec := &specs[i]
		if spec.IsSystemEmbed {
			// The extracted schema omits embedded system models, so the
			// container path cannot resolve their fields either; report the
			// same unsupported shape instead of silently dropping it.
			return nil, fmt.Errorf("json: %s: embedded system-model fields are not supported by the struct codec", t)
		}
		if err := b.addSpec(root, t, spec, slotIdx); err != nil {
			return nil, err
		}
	}
	if err := b.finishObj(p, root, depth); err != nil {
		return nil, err
	}
	return p, nil
}

// addSpec routes one bindable field into the build tree, creating synthetic
// object nodes for every dotted-path segment except the leaf.
func (b *planBuilder) addSpec(root *buildObj, owner reflect.Type, spec *binding.FieldSpec, slotIdx int) error {
	if spec.Name == "" {
		return fmt.Errorf("json: %s: empty field name", owner)
	}
	segs := strings.Split(spec.Name, ".")
	for _, seg := range segs {
		if seg == "" {
			return fmt.Errorf("json: %s: invalid dotted field name %q", owner, spec.Name)
		}
	}

	// Resolve the schema descriptors for every segment (the object's slot →
	// … → leaf) so required flags and child slots attach to the right node.
	var fds []definition.FieldDescriptor
	if b.cs != nil {
		slot := slotIdx
		for i, seg := range segs {
			slotDef := b.cs.Schemas[slot]
			j := slotFieldIndex(b.cs, slotDef, seg)
			if j < 0 {
				return fmt.Errorf("json: %s: field %q is absent from the derived schema", owner, spec.Name)
			}
			fd := b.cs.Descriptors[int(slotDef.FieldStart)+j]
			fds = append(fds, fd)
			if i != len(segs)-1 {
				if fd.Terminal() || fd.ChildSchemaIdx() == definition.FdNoChild {
					return fmt.Errorf("json: %s: field %q is not an object", owner, spec.Name)
				}
				slot = int(fd.ChildSchemaIdx())
			}
		}
	}

	off, err := offsetOf(owner, spec.Index)
	if err != nil {
		return err
	}

	obj := root
	for i, seg := range segs {
		last := i == len(segs)-1
		f := obj.byName[seg]
		if last {
			if f == nil {
				f = &buildField{name: seg, leaf: true, typ: spec.Type}
				obj.add(f)
			} else if !f.leaf {
				return fmt.Errorf("json: %s: field %q collides with a nested field group", owner, spec.Name)
			} else if f.typ != spec.Type {
				return fmt.Errorf("json: %s: duplicate field %q has conflicting types %s and %s",
					owner, spec.Name, f.typ, spec.Type)
			}
			f.binds = append(f.binds, fieldBind{
				offset:    off,
				omitEmpty: spec.OmitEmpty,
				zeroFn:    zeroFunc(spec.Type),
			})
			if len(fds) > 0 {
				f.fd = fds[len(fds)-1]
				f.hasFD = true
				f.required = f.required || f.fd.Required()
			}
			return nil
		}

		if f == nil {
			f = &buildField{name: seg, synthetic: true, children: newBuildObj()}
			if len(fds) > 0 {
				f.fd = fds[i]
				f.hasFD = true
				f.required = f.fd.Required()
			}
			obj.add(f)
		} else if f.leaf || !f.synthetic {
			return fmt.Errorf("json: %s: field %q collides with a nested field group", owner, spec.Name)
		} else if len(fds) > 0 {
			// A sibling dotted path resolved the same synthetic group; the
			// group is required if any leaf (or the group itself) is.
			f.required = f.required || fds[i].Required()
		}
		obj = f.children
	}
	return nil
}

// finishObj freezes a build tree into an objPlan, classifying leaves and
// recursively freezing synthetic children.
func (b *planBuilder) finishObj(p *objPlan, bo *buildObj, depth int) error {
	p.fields = make([]fieldNode, 0, len(bo.fields))
	for _, f := range bo.fields {
		n := fieldNode{
			name:   f.name,
			keyLit: appendKeyLit(nil, f.name),
		}
		if f.synthetic {
			n.kind = kObject
			n.synthetic = true
			n.typ = nil
			n.required = f.required
			n.child = &objPlan{byName: make(map[string]*fieldNode)}
			if err := b.finishObj(n.child, f.children, depth+1); err != nil {
				return err
			}
		} else {
			n.binds = f.binds
			n.required = f.required
			childSlot := 0
			if b.cs != nil && f.hasFD {
				childSlot = int(childSlotIdx(b.cs, f.fd))
			}
			if err := b.classify(&n.valuePlan, f.typ, f.fd, childSlot, depth); err != nil {
				return err
			}
		}
		p.fields = append(p.fields, n)
	}

	if p.nRequired > 0 {
		p.required = p.required[:0]
	}
	p.nRequired = 0
	for i := range p.fields {
		if p.fields[i].required {
			p.nRequired++
		}
	}
	if p.nRequired > 0 {
		for i := range p.fields {
			if p.fields[i].required {
				p.required = append(p.required, int16(i))
			}
		}
	}

	sortFields(p)
	for i := range p.fields {
		p.byName[p.fields[i].name] = &p.fields[i]
		p.sizeHint += fieldSizeHint(&p.fields[i])
	}
	return nil
}

// classify fills in a value node from its Go type. Encode/description errors
// are attached to the node rather than failing compilation: the container path
// fails per field, so an omitted value must stay harmless.
func (b *planBuilder) classify(n *valuePlan, t reflect.Type, fd definition.FieldDescriptor, childSlot int, depth int) error {
	n.typ = t
	switch t.Kind() {
	case reflect.String:
		n.kind = kString
	case reflect.Int, reflect.Int32, reflect.Int64:
		n.kind, n.size = kInt, uint8(t.Size())
	case reflect.Int8, reflect.Int16:
		n.kind, n.size = kInt, uint8(t.Size())
		n.encErr = fmt.Errorf("binding: expected integer, got %s", t)
	case reflect.Uint64:
		n.kind, n.size = kUint, uint8(t.Size())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32:
		n.kind, n.size = kUint, uint8(t.Size())
		n.encErr = fmt.Errorf("binding: expected integer, got %s", t)
	case reflect.Float64:
		n.kind, n.size = kFloat, 8
	case reflect.Float32:
		n.kind, n.size = kFloat, 4
		n.encErr = fmt.Errorf("binding: expected number, got %s", t)
	case reflect.Bool:
		n.kind = kBool
	case reflect.Slice:
		return b.classifySlice(n, t, childSlot, depth)
	case reflect.Struct:
		if t == timeType {
			n.kind = kTime
			n.encErr = fmt.Errorf("binding: expected an object (map), got time.Time")
			return nil
		}
		n.kind = kObject
		child, err := b.build(t, childSlot, depth+1)
		if err != nil {
			return err
		}
		n.child = child
	case reflect.Map:
		n.kind = kRecord
		if t.Key().Kind() != reflect.String {
			// The container binder would panic on a non-string map key; fail
			// the field instead of reproducing a crash.
			n.decErr = fmt.Errorf("json: cannot decode an object into map with non-string key type %s", t)
		}
	case reflect.Pointer:
		n.kind = kPtr
		n.elemType = t.Elem()
		elem := &valuePlan{}
		if err := b.classify(elem, t.Elem(), fd, childSlot, depth); err != nil {
			return err
		}
		n.elem = elem
	default:
		// interface, fixed arrays, uintptr, complex, chan, func, … all map to
		// the schema's unknown channel. Writes normalize and serialize the
		// dynamic value; reads bind it back through the binder's coercion.
		n.kind = kUnknown
	}
	return nil
}

func (b *planBuilder) classifySlice(n *valuePlan, t reflect.Type, childSlot int, depth int) error {
	elem := t.Elem()
	initSliceGrowth(n, elem)

	switch {
	case elem.Kind() == reflect.Uint8:
		n.kind = kBytes
		n.encErr = fmt.Errorf("binding: expected bytes, got []interface {}")
		return nil
	case elem.Kind() == reflect.Struct && elem == timeType:
		n.kind = kArrayTime
		return nil
	case elem.Kind() == reflect.Struct:
		n.kind = kArrayObject
		child, err := b.build(elem, childSlot, depth+1)
		if err != nil {
			return err
		}
		n.child = child
		return nil
	case elem.Kind() == reflect.Pointer:
		pe := elem.Elem()
		n.elemPtr = true
		switch pe.Kind() {
		case reflect.Struct:
			if pe == timeType {
				n.kind = kArrayTime
				return nil
			}
			n.kind = kArrayObject
			child, err := b.build(pe, childSlot, depth+1)
			if err != nil {
				return err
			}
			n.child = child
			return nil
		case reflect.String:
			n.kind = kArrayString
		case reflect.Int, reflect.Int32, reflect.Int64, reflect.Int8, reflect.Int16:
			n.kind, n.size = kArrayInt, uint8(pe.Size())
		case reflect.Uint64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32:
			n.kind, n.size = kArrayUint, uint8(pe.Size())
		case reflect.Float64, reflect.Float32:
			n.kind, n.size = kArrayFloat, uint8(pe.Size())
		case reflect.Bool:
			n.kind = kArrayBool
		default:
			n.kind = kUnknown
		}
		return nil
	case elem.Kind() == reflect.Slice:
		inner := elem.Elem()
		if inner.Kind() == reflect.Float64 || inner.Kind() == reflect.Float32 {
			n.kind = kGeometry
			n.size = uint8(inner.Size())
			return nil
		}
		n.kind = kUnknown
		return nil
	}

	switch elem.Kind() {
	case reflect.String:
		n.kind = kArrayString
	case reflect.Int, reflect.Int32, reflect.Int64, reflect.Int8, reflect.Int16:
		n.kind, n.size = kArrayInt, uint8(elem.Size())
	case reflect.Uint64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32:
		n.kind, n.size = kArrayUint, uint8(elem.Size())
	case reflect.Float64, reflect.Float32:
		n.kind, n.size = kArrayFloat, uint8(elem.Size())
	case reflect.Bool:
		n.kind = kArrayBool
	default:
		// interface, fixed arrays, nested maps, uintptr, … → array unknown.
		n.kind = kUnknown
	}
	return nil
}

func childSlotIdx(cs *definition.CompiledSchema, fd definition.FieldDescriptor) uint8 {
	if cs == nil {
		return 0
	}
	if !fd.Terminal() && fd.ChildSchemaIdx() != definition.FdNoChild {
		return fd.ChildSchemaIdx()
	}
	return 0
}

// offsetOf accumulates field offsets along a flattened index path. Every
// intermediate hop is an anonymous struct embed (value kind — pointer embeds
// are never flattened by the binder), so plain offset arithmetic matches
// reflect's FieldByIndex exactly.
func offsetOf(t reflect.Type, index []int) (uintptr, error) {
	var off uintptr
	ct := t
	for _, i := range index {
		if ct.Kind() != reflect.Struct {
			return 0, fmt.Errorf("json: %s: invalid field index path", t)
		}
		if i < 0 || i >= ct.NumField() {
			return 0, fmt.Errorf("json: %s: invalid field index %d", t, i)
		}
		off += ct.Field(i).Offset
		ct = ct.Field(i).Type
	}
	return off, nil
}

// zeroFunc mirrors the walker's reflect.Value.IsZero check for omitempty.
func zeroFunc(t reflect.Type) func(unsafe.Pointer) bool {
	return func(fp unsafe.Pointer) bool {
		return reflect.NewAt(t, fp).Elem().IsZero()
	}
}

// sortFields orders each level by the smallest full dotted name in each
// subtree — the same order the serializer's sort-then-group emit produces
// (direct leaves group with their segment in dotted-sorted position).
func sortFields(p *objPlan) {
	sort.SliceStable(p.fields, func(i, j int) bool {
		return subtreeMinName(&p.fields[i]) < subtreeMinName(&p.fields[j])
	})
	for i := range p.fields {
		if p.fields[i].child != nil {
			sortFields(p.fields[i].child)
		}
	}
	for i := range p.fields {
		p.byName[p.fields[i].name] = &p.fields[i]
	}
}

func subtreeMinName(n *fieldNode) string {
	if n.child == nil || n.kind != kObject {
		return n.name
	}
	min := ""
	for i := range n.child.fields {
		full := n.name + "." + subtreeMinName(&n.child.fields[i])
		if min == "" || full < min {
			min = full
		}
	}
	if min == "" {
		return n.name
	}
	return min
}

// maxSizeHintDepth bounds the buffer-size estimate's walk through pointer
// chains. A recursive Go type reuses its in-progress plan, so the estimate must
// not follow its own kPtr edge forever.
const maxSizeHintDepth = 4

func fieldSizeHint(n *fieldNode) int { return fieldSizeHintDepth(n, 0) }

func fieldSizeHintDepth(n *fieldNode, depth int) int {
	if depth >= maxSizeHintDepth {
		return 32
	}
	switch n.kind {
	case kString:
		return 48
	case kInt, kUint:
		return 16
	case kFloat:
		return 24
	case kBool:
		return 8
	case kObject:
		return 2 + n.child.sizeHint
	case kPtr:
		return 8 + n.elem.sizeHintDepth(depth+1)
	case kArrayObject:
		return 32 + n.child.sizeHint
	default:
		return 32
	}
}

func (n *valuePlan) sizeHint() int { return n.sizeHintDepth(0) }

func (n *valuePlan) sizeHintDepth(depth int) int {
	if depth >= maxSizeHintDepth {
		return 32
	}
	switch n.kind {
	case kObject:
		return 2 + n.child.sizeHint
	case kPtr:
		return 8 + n.elem.sizeHintDepth(depth+1)
	default:
		return 32
	}
}

func (p *objPlan) lenFields() int { return len(p.fields) }

// appendKeyLit appends the escaped `"name":` key literal.
func appendKeyLit(dst []byte, name string) []byte {
	dst = append(dst, '"')
	dst = appendEscaped(dst, name)
	return append(dst, '"', ':')
}
