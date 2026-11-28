package json

import (
	"bytes"
	"encoding/base64"
	stdjson "encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"unsafe"

	"github.com/asaidimu/go-anansi/v8/core/schema/binding"
)

// ============================================================================
// PLAN-DRIVEN ENCODER
// ============================================================================
//
// Encodes a struct directly into a byte buffer through its compiled plan: no
// per-call reflection, no boxing into container slots, no intermediate maps,
// no sort. Writers reproduce the container serializer's byte-exact output
// (HTML-escaped strings, whole-value float formatting, base64 bytes, sorted
// map keys).

const maxPooledEncodeBuffer = 64 * 1024

var encPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 512)
		return &b
	},
}

// sliceHeader mirrors the runtime slice header; the plan stores element sizes
// and types, so arrays are walked without knowing their concrete element type.
type sliceHeader struct {
	data unsafe.Pointer
	len  int
	cap  int
}

var errNilValue = errors.New("json: nil value")

// planValue resolves v to an addressable struct value for offset-based field
// access. Value inputs are copied into a fresh cell once (pointer inputs — the
// hot path — skip this).
func planValue(v any) (reflect.Value, error) {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return reflect.Value{}, errNilValue
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return reflect.Value{}, fmt.Errorf("json: value must be a struct, got %T", v)
	}
	if !rv.CanAddr() {
		fresh := reflect.New(rv.Type())
		fresh.Elem().Set(rv)
		rv = fresh.Elem()
	}
	return rv, nil
}

func encodeWithPlan(root *objPlan, v any) ([]byte, error) {
	rv, err := planValue(v)
	if err != nil {
		if err == errNilValue {
			// A nil struct pointer has no fields to walk and emits an empty
			// document.
			return []byte("{}"), nil
		}
		return nil, err
	}

	bp := encPool.Get().(*[]byte)
	dst := (*bp)[:0]
	if cap(dst) < root.sizeHint {
		dst = make([]byte, 0, root.sizeHint)
	}

	dst, err = encodeObject(root, dst, unsafe.Pointer(rv.UnsafeAddr()))

	res := bytes.Clone(dst)
	if cap(dst) <= maxPooledEncodeBuffer {
		*bp = dst[:0]
		encPool.Put(bp)
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

// marshalAppendPlan encodes v onto dst through the compiled plan, writing
// straight into the caller's buffer: no pooled scratch, no output clone, no
// per-call garbage. On error, dst is returned truncated to its original
// length — a failed append leaves the buffer untouched.
func marshalAppendPlan(dst []byte, root *objPlan, v any) ([]byte, error) {
	rv, err := planValue(v)
	if err != nil {
		if err == errNilValue {
			return append(dst, '{', '}'), nil
		}
		return dst, err
	}
	mark := len(dst)
	out, err := encodeObject(root, dst, unsafe.Pointer(rv.UnsafeAddr()))
	if err != nil {
		return dst[:mark], err
	}
	return out, nil
}

// encodeFieldPtr resolves the effective value pointer for a field: the last
// non-omitted duplicate binding, or none. Synthetic dotted-path nodes map
// straight onto the containing struct and never carry bindings of their own.
func encodeFieldPtr(n *fieldNode, base unsafe.Pointer) (unsafe.Pointer, bool) {
	if n.synthetic {
		return base, true
	}
	chosen := -1
	for i := range n.binds {
		b := &n.binds[i]
		if b.omitEmpty && b.zeroFn(unsafe.Pointer(uintptr(base)+b.offset)) {
			continue
		}
		chosen = i
	}
	if chosen < 0 {
		return nil, false
	}
	return unsafe.Pointer(uintptr(base) + n.binds[chosen].offset), true
}

func encodeObject(p *objPlan, dst []byte, base unsafe.Pointer) ([]byte, error) {
	dst = append(dst, '{')
	first := true
	for i := range p.fields {
		n := &p.fields[i]
		fp, ok := encodeFieldPtr(n, base)
		if !ok {
			continue
		}

		objMark := len(dst)
		prevFirst := first
		if !first {
			dst = append(dst, ',')
		}
		entryMark := len(dst)
		first = false
		dst = append(dst, n.keyLit...)

		var err error
		dst, err = encodeValue(&n.valuePlan, dst, fp)
		if err != nil {
			return nil, err
		}

		// A flattened object whose leaves were all omitted emits nothing at
		// all in the container path (an empty map writes no entries); roll
		// the key and separator back out.
		if n.kind == kObject && len(dst) == entryMark+len(n.keyLit)+2 {
			dst = dst[:objMark]
			first = prevFirst
		}
	}
	return append(dst, '}'), nil
}

func encodeValue(n *valuePlan, dst []byte, fp unsafe.Pointer) ([]byte, error) {
	switch n.kind {
	case kString:
		return appendJSONString(dst, *(*string)(fp)), nil
	case kInt:
		if n.encErr != nil {
			return nil, n.encErr
		}
		return appendInt(dst, intValue(fp, n.size)), nil
	case kUint:
		if n.encErr != nil {
			return nil, n.encErr
		}
		return appendInt(dst, int64(uintValue(fp, n.size))), nil
	case kFloat:
		if n.encErr != nil {
			return nil, n.encErr
		}
		return appendFloat(dst, floatValue(fp, n.size))
	case kBool:
		if *(*bool)(fp) {
			return append(dst, "true"...), nil
		}
		return append(dst, "false"...), nil
	case kBytes, kTime:
		if n.encErr == nil {
			return nil, fmt.Errorf("json: value of type %s cannot be encoded", n.typ)
		}
		return nil, n.encErr
	case kObject:
		return encodeObject(n.child, dst, fp)
	case kPtr:
		p := *(*unsafe.Pointer)(fp)
		if p == nil {
			switch n.elem.kind {
			case kObject, kTime:
				return nil, fmt.Errorf("binding: expected an object (map), got <nil>")
			case kArrayObject, kArrayTime:
				// A nil slice behind a pointer still materializes as an empty
				// array through the array-of-object container slot.
				return append(dst, '[', ']'), nil
			default:
				return append(dst, "null"...), nil
			}
		}
		return encodeValue(n.elem, dst, p)
	case kArrayObject:
		return encodeArrayObject(n, dst, fp)
	case kArrayTime:
		return encodeArrayTime(n, dst, fp)
	case kArrayString:
		return encodeStringArray(n, dst, fp), nil
	case kArrayInt:
		return encodeIntArray(n, dst, fp)
	case kArrayUint:
		return encodeUintArray(n, dst, fp)
	case kArrayFloat:
		return encodeFloatArray(n, dst, fp)
	case kArrayBool:
		return encodeBoolArray(n, dst, fp)
	case kGeometry:
		return encodeGeometry(n, dst, fp)
	case kRecord, kUnknown:
		v := reflect.NewAt(n.typ, fp).Elem().Interface()
		norm, err := binding.NormalizeValue(v)
		if err != nil {
			return nil, err
		}
		return appendAny(dst, norm)
	default:
		return nil, fmt.Errorf("json: unsupported plan kind %d", n.kind)
	}
}

func intValue(fp unsafe.Pointer, size uint8) int64 {
	switch size {
	case 1:
		return int64(*(*int8)(fp))
	case 2:
		return int64(*(*int16)(fp))
	case 4:
		return int64(*(*int32)(fp))
	default:
		return *(*int64)(fp)
	}
}

func uintValue(fp unsafe.Pointer, size uint8) uint64 {
	switch size {
	case 1:
		return uint64(*(*uint8)(fp))
	case 2:
		return uint64(*(*uint16)(fp))
	case 4:
		return uint64(*(*uint32)(fp))
	default:
		return *(*uint64)(fp)
	}
}

func floatValue(fp unsafe.Pointer, size uint8) float64 {
	if size == 4 {
		return float64(*(*float32)(fp))
	}
	return *(*float64)(fp)
}

// scalarKind returns the element kind of an array field, unwrapping pointer
// elements (slices of pointers are coerced element-wise by the container).
func scalarKind(n *valuePlan) reflect.Kind {
	if n.elemPtr {
		return n.elemType.Elem().Kind()
	}
	return n.elemType.Kind()
}

func encodeArrayObject(n *valuePlan, dst []byte, fp unsafe.Pointer) ([]byte, error) {
	h := (*sliceHeader)(fp)
	dst = append(dst, '[')
	for i := 0; i < h.len; i++ {
		if i > 0 {
			dst = append(dst, ',')
		}
		ep := unsafe.Pointer(uintptr(h.data) + uintptr(i)*n.elemSize)
		if n.elemPtr {
			p := *(*unsafe.Pointer)(ep)
			if p == nil {
				return nil, fmt.Errorf("binding: array element %d is not an object (map), got <nil>", i)
			}
			ep = p
		}
		var err error
		dst, err = encodeObject(n.child, dst, ep)
		if err != nil {
			return nil, err
		}
	}
	return append(dst, ']'), nil
}

// encodeArrayTime: the container path converts a time.Time element to its
// concrete value and then rejects it as a non-map array element. An empty
// array still serializes as [].
func encodeArrayTime(n *valuePlan, dst []byte, fp unsafe.Pointer) ([]byte, error) {
	h := (*sliceHeader)(fp)
	if h.len == 0 {
		return append(dst, '[', ']'), nil
	}
	return nil, fmt.Errorf("binding: array element 0 is not an object (map), got time.Time")
}

func encodeStringArray(n *valuePlan, dst []byte, fp unsafe.Pointer) []byte {
	h := (*sliceHeader)(fp)
	dst = append(dst, '[')
	for i := 0; i < h.len; i++ {
		if i > 0 {
			dst = append(dst, ',')
		}
		ep := unsafe.Pointer(uintptr(h.data) + uintptr(i)*n.elemSize)
		if n.elemPtr {
			p := *(*unsafe.Pointer)(ep)
			if p == nil {
				// The walker turns a nil *string element into nil, which the
				// string coercion renders with %v.
				dst = appendJSONString(dst, "<nil>")
				continue
			}
			ep = p
		}
		dst = appendJSONString(dst, *(*string)(ep))
	}
	return append(dst, ']')
}

func encodeIntArray(n *valuePlan, dst []byte, fp unsafe.Pointer) ([]byte, error) {
	h := (*sliceHeader)(fp)
	dst = append(dst, '[')
	if h.len > 0 {
		kind := scalarKind(n)
		if kind != reflect.Int && kind != reflect.Int32 && kind != reflect.Int64 {
			return nil, fmt.Errorf("binding: expected integer, got %s", kind)
		}
	}
	for i := 0; i < h.len; i++ {
		if i > 0 {
			dst = append(dst, ',')
		}
		ep := unsafe.Pointer(uintptr(h.data) + uintptr(i)*n.elemSize)
		if n.elemPtr {
			p := *(*unsafe.Pointer)(ep)
			if p == nil {
				return nil, fmt.Errorf("binding: expected integer, got <nil>")
			}
			ep = p
		}
		dst = appendInt(dst, intValue(ep, n.size))
	}
	return append(dst, ']'), nil
}

func encodeUintArray(n *valuePlan, dst []byte, fp unsafe.Pointer) ([]byte, error) {
	h := (*sliceHeader)(fp)
	dst = append(dst, '[')
	if h.len > 0 && scalarKind(n) != reflect.Uint64 {
		return nil, fmt.Errorf("binding: expected integer, got %s", scalarKind(n))
	}
	for i := 0; i < h.len; i++ {
		if i > 0 {
			dst = append(dst, ',')
		}
		ep := unsafe.Pointer(uintptr(h.data) + uintptr(i)*n.elemSize)
		if n.elemPtr {
			p := *(*unsafe.Pointer)(ep)
			if p == nil {
				return nil, fmt.Errorf("binding: expected integer, got <nil>")
			}
			ep = p
		}
		dst = appendInt(dst, int64(uintValue(ep, n.size)))
	}
	return append(dst, ']'), nil
}

func encodeFloatArray(n *valuePlan, dst []byte, fp unsafe.Pointer) ([]byte, error) {
	h := (*sliceHeader)(fp)
	dst = append(dst, '[')
	if h.len > 0 && scalarKind(n) != reflect.Float64 {
		return nil, fmt.Errorf("binding: expected number, got %s", scalarKind(n))
	}
	for i := 0; i < h.len; i++ {
		if i > 0 {
			dst = append(dst, ',')
		}
		ep := unsafe.Pointer(uintptr(h.data) + uintptr(i)*n.elemSize)
		if n.elemPtr {
			p := *(*unsafe.Pointer)(ep)
			if p == nil {
				return nil, fmt.Errorf("binding: expected number, got <nil>")
			}
			ep = p
		}
		var err error
		dst, err = appendFloat(dst, floatValue(ep, n.size))
		if err != nil {
			return nil, err
		}
	}
	return append(dst, ']'), nil
}

func encodeBoolArray(n *valuePlan, dst []byte, fp unsafe.Pointer) ([]byte, error) {
	kind := scalarKind(n)
	if kind != reflect.Bool {
		return nil, fmt.Errorf("binding: expected boolean, got %s", kind)
	}
	h := (*sliceHeader)(fp)
	dst = append(dst, '[')
	for i := 0; i < h.len; i++ {
		if i > 0 {
			dst = append(dst, ',')
		}
		ep := unsafe.Pointer(uintptr(h.data) + uintptr(i)*n.elemSize)
		if n.elemPtr {
			p := *(*unsafe.Pointer)(ep)
			if p == nil {
				return nil, fmt.Errorf("binding: expected boolean, got <nil>")
			}
			ep = p
		}
		if *(*bool)(ep) {
			dst = append(dst, "true"...)
		} else {
			dst = append(dst, "false"...)
		}
	}
	return append(dst, ']'), nil
}

// encodeGeometry writes [][]float64. A nil or empty slice writes []; float32
// coordinates are rejected (the container's float coercion does not accept
// float32) only when a coordinate is actually present.
func encodeGeometry(n *valuePlan, dst []byte, fp unsafe.Pointer) ([]byte, error) {
	h := (*sliceHeader)(fp)
	dst = append(dst, '[')
	for i := 0; i < h.len; i++ {
		if n.size == 4 {
			return nil, fmt.Errorf("binding: expected number, got float32")
		}
		if i > 0 {
			dst = append(dst, ',')
		}
		ring := (*sliceHeader)(unsafe.Pointer(uintptr(h.data) + uintptr(i)*n.elemSize))
		dst = append(dst, '[')
		for j := 0; j < ring.len; j++ {
			if j > 0 {
				dst = append(dst, ',')
			}
			f := *(*float64)(unsafe.Pointer(uintptr(ring.data) + uintptr(j)*8))
			var err error
			dst, err = appendFloat(dst, f)
			if err != nil {
				return nil, err
			}
		}
		dst = append(dst, ']')
	}
	return append(dst, ']'), nil
}

// appendAny mirrors the container serializer's writeAny byte for byte: maps
// sort their keys, typed floats use the same whole-value formatting, and
// values outside the dynamic vocabulary fall through to encoding/json.
func appendAny(dst []byte, v any) ([]byte, error) {
	switch t := v.(type) {
	case nil:
		return append(dst, "null"...), nil
	case bool:
		if t {
			return append(dst, "true"...), nil
		}
		return append(dst, "false"...), nil
	case string:
		return appendJSONString(dst, t), nil
	case int64:
		return appendInt(dst, t), nil
	case float64:
		return appendFloat(dst, t)
	case []byte:
		return appendBase64(dst, t), nil
	case []any:
		dst = append(dst, '[')
		for i, e := range t {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = appendAny(dst, e)
			if err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		dst = append(dst, '{')
		for i, k := range keys {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONString(dst, k)
			dst = append(dst, ':')
			var err error
			dst, err = appendAny(dst, t[k])
			if err != nil {
				return nil, err
			}
		}
		return append(dst, '}'), nil
	default:
		enc, err := stdjson.Marshal(v)
		if err != nil {
			return nil, err
		}
		return append(dst, enc...), nil
	}
}

// appendJSONString escapes exactly like the container serializer's writeString:
// quotes, backslash, control bytes, and the HTML-sensitive <, >, &.
func appendJSONString(dst []byte, s string) []byte {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\\' || c < 0x20 || c == '<' || c == '>' || c == '&' {
			return appendEscapedString(dst, s, i)
		}
	}
	dst = append(dst, '"')
	dst = append(dst, s...)
	return append(dst, '"')
}

func appendEscapedString(dst []byte, s string, first int) []byte {
	dst = append(dst, '"')
	dst = appendEscaped(dst, s[:first])
	dst = appendEscaped(dst, s[first:])
	return append(dst, '"')
}

// appendEscaped writes the escaping for one string span (used for key
// literals at plan-build time and by the slow string path).
func appendEscaped(dst []byte, s string) []byte {
	const hex = "0123456789abcdef"
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '"' && c != '\\' && c >= 0x20 && c != '<' && c != '>' && c != '&' {
			continue
		}
		dst = append(dst, s[start:i]...)
		switch c {
		case '"':
			dst = append(dst, '\\', '"')
		case '\\':
			dst = append(dst, '\\', '\\')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		case '\t':
			dst = append(dst, '\\', 't')
		case '<':
			dst = append(dst, `\u003c`...)
		case '>':
			dst = append(dst, `\u003e`...)
		case '&':
			dst = append(dst, `\u0026`...)
		default:
			dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xF])
		}
		start = i + 1
	}
	return append(dst, s[start:]...)
}

func appendInt(dst []byte, v int64) []byte {
	return strconv.AppendInt(dst, v, 10)
}

func appendFloat(dst []byte, f float64) ([]byte, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, fmt.Errorf("json: cannot serialize non-finite float %v", f)
	}
	format := byte('f')
	abs := math.Abs(f)
	if abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		format = 'e'
	}
	return strconv.AppendFloat(dst, f, format, -1, 64), nil
}

func appendBase64(dst []byte, b []byte) []byte {
	dst = append(dst, '"')
	n := base64.StdEncoding.EncodedLen(len(b))
	start := len(dst)
	for i := 0; i < n; i++ {
		dst = append(dst, 0)
	}
	base64.StdEncoding.Encode(dst[start:], b)
	return append(dst, '"')
}
