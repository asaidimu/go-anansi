// Package json implements the schema-driven JSON codec over
// *container.DataContainer typed slots and anansi-tagged structs. Marshal and
// Unmarshal accept either data structure, plus documents that expose a
// schema-stamped container or the standard json.Marshaler/Unmarshaler hooks:
//
//   - a *container.DataContainer stamped with a schema ref encodes and decodes
//     its typed slots directly (no intermediate maps, keys ordered by field
//     name);
//   - a document value implementing json.Marshaler/Unmarshaler is delegated to
//     those hooks, which decode into its stamped container;
//   - an anansi-tagged struct derives and caches a compiled schema and a
//     per-type plan (plan.go) on first use. The plan is the struct path's only
//     implementation: it encodes and decodes fields directly, with no
//     per-call reflection, boxing, container traffic, or whole-object fallback.
//
// Shapes the container path rejects at a particular field (time.Time on write,
// []byte on write, unsupported numeric widths on write, non-string map keys on
// read, …) compile with an error attached to that field's plan node, so they
// fail only when the value is actually encountered. Genuine compilation
// failures (invalid schema shapes, excessive nesting, …) are returned to the
// caller.
//
// The struct path is document-free: a binding.Pool compiles the schema without
// the document model's _id_/_metadata_ enrichment, so output carries no
// generated identity, no checksum and no timestamps.
package json

import (
	"fmt"
	"reflect"

	"github.com/asaidimu/go-anansi/v8/core/container"
	"github.com/asaidimu/go-anansi/v8/core/schema"
)

// Marshal serializes v to schema-driven JSON. v may be a schema-stamped
// *container.DataContainer, a value implementing json.Marshaler (such as a
// document), or an anansi-tagged struct/pointer. Structs encode through their
// cached type plan, which is byte-identical to the container serializer.
func Marshal(v any) ([]byte, error) {
	if c, ok := v.(*container.DataContainer); ok {
		return marshalContainer(c)
	}
	if m, ok := v.(interface{ MarshalJSON() ([]byte, error) }); ok {
		return m.MarshalJSON()
	}
	t := structTypeOf(v)
	if t == nil {
		return nil, fmt.Errorf("json: value must be a struct or *container.DataContainer, got %T", v)
	}
	e := planFor(t)
	if e.err != nil {
		return nil, e.err
	}
	return encodeWithPlan(e.root, v)
}

// MarshalAppend appends the JSON encoding of v to dst and returns the
// extended buffer. The bytes are exactly Marshal's output. It exists for
// long-running callers that serialize in a loop: reusing one buffer across
// calls — buf = json.MarshalAppend(buf[:0], v) — makes the steady state
// allocation-free, so a hot endpoint generates no serialization garbage for
// the GC to collect (Marshal's returned buffer, however sized, is per-call
// garbage by contract since the caller owns it).
//
// The returned slice may share dst's array and is only valid until dst is
// reused; copy it if the bytes must outlive the next call. On error, dst is
// returned unchanged.
func MarshalAppend(dst []byte, v any) ([]byte, error) {
	if c, ok := v.(*container.DataContainer); ok {
		out, err := marshalContainer(c)
		if err != nil {
			return dst, err
		}
		return append(dst, out...), nil
	}
	if m, ok := v.(interface{ MarshalJSON() ([]byte, error) }); ok {
		out, err := m.MarshalJSON()
		if err != nil {
			return dst, err
		}
		return append(dst, out...), nil
	}
	t := structTypeOf(v)
	if t == nil {
		return dst, fmt.Errorf("json: value must be a struct or *container.DataContainer, got %T", v)
	}
	e := planFor(t)
	if e.err != nil {
		return dst, e.err
	}
	return marshalAppendPlan(dst, e.root, v)
}

// Unmarshal parses schema-driven JSON into v. v may be a schema-stamped
// *container.DataContainer, a value implementing json.Unmarshaler (such as a
// document), or a non-nil pointer to an anansi-tagged struct. Structs decode
// through their cached type plan. Fields absent from the payload keep their
// zero values. Decoding never aliases the input buffer: strings are fresh
// copies on both paths.
func Unmarshal(data []byte, v any) error {
	if c, ok := v.(*container.DataContainer); ok {
		return unmarshalContainer(data, c)
	}
	if u, ok := v.(interface{ UnmarshalJSON([]byte) error }); ok {
		return u.UnmarshalJSON(data)
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("json: unmarshal target must be a non-nil pointer to struct or *container.DataContainer, got %T", v)
	}
	e, err := planForDecode(rv.Elem().Type())
	if err != nil {
		return err
	}
	return decodeWithPlan(e.root, data, v)
}

// structTypeOf resolves a struct value or pointer-to-struct to its struct type.
// It returns nil for every other shape (including nil interfaces).
func structTypeOf(v any) reflect.Type {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	return t
}

// containerRef returns the immutable schema context attached to c.
func containerRef(c *container.DataContainer) (*schema.Ref, error) {
	if c == nil {
		return nil, fmt.Errorf("json: cannot serialize a nil container")
	}
	p := c.Ref()
	if p == nil {
		return nil, fmt.Errorf("json: container is not schema-bound; acquire it from a schema-bound pool")
	}
	r := (*schema.Ref)(p)
	if r == nil || r.CS == nil {
		return nil, fmt.Errorf("json: container carries an empty schema ref")
	}
	return r, nil
}

// marshalContainer serializes a schema-stamped container. A root container
// (slot 0, no path) uses the full-document path; a view (slot 0 with a path)
// serializes the subtree at that path; a nested child (nonzero slot) emits its
// local fields.
func marshalContainer(c *container.DataContainer) ([]byte, error) {
	r, err := containerRef(c)
	if err != nil {
		return nil, err
	}
	switch {
	case r.Slot == 0 && len(r.Path) == 0:
		return serializeJSONFiltered(r.CS, c, "", nil)
	case r.Slot == 0:
		return SerializeJSONPrefix(r.CS, c, r.DottedPath())
	default:
		return serializeContainerAt(r.CS, c, r.Slot)
	}
}

func unmarshalContainer(data []byte, c *container.DataContainer) error {
	r, err := containerRef(c)
	if err != nil {
		return err
	}
	switch {
	case r.Slot == 0 && len(r.Path) == 0:
		return DecodeJSONInto(r.CS, data, c, r.Containers)
	case r.Slot == 0:
		return fmt.Errorf("json: cannot decode into a nested view container; decode a root container")
	default:
		return decodeContainerAt(r.CS, data, c, r.Slot, r.Path, r.Containers)
	}
}
