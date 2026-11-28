package json

import (
	"bytes"
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/asaidimu/go-anansi/v8/core/schema/binding"
)

// ============================================================================
// DIFFERENTIAL PARITY TESTS
// ============================================================================
//
// Every test drives BOTH the compiled-plan path (Marshal/Unmarshal) and the
// schema-driven container path (binding.Pool + SerializeJSON/DecodeJSONInto +
// Bind) over the same input and requires identical observable behavior: same
// bytes on success, both erroring on failure. The container path is the
// correctness oracle for the plan; there is no runtime fallback.

// --- shapes ---

type Address struct {
	Street string `anansi:"street" json:"street"`
	City   string `anansi:"city" json:"city"`
	Zip    string `anansi:"zip" json:"zip"`
}

type OrderLine struct {
	SKU       string  `anansi:"sku" json:"sku"`
	Quantity  int     `anansi:"qty" json:"qty"`
	UnitPrice float64 `anansi:"unit_price" json:"unit_price"`
}

type Order struct {
	ID       string      `anansi:"id" json:"id"`
	Customer string      `anansi:"customer" json:"customer"`
	Status   string      `anansi:"status" json:"status"`
	Priority int         `anansi:"priority" json:"priority"`
	Total    float64     `anansi:"total" json:"total"`
	Paid     bool        `anansi:"paid" json:"paid"`
	Tags     []string    `anansi:"tags" json:"tags"`
	Billing  Address     `anansi:"billing" json:"billing"`
	Lines    []OrderLine `anansi:"lines" json:"lines"`
}

type AllScalars struct {
	I32  int32     `anansi:"i32"`
	I64  int64     `anansi:"i64"`
	I    int       `anansi:"i"`
	U64  uint64    `anansi:"u64"`
	F64  float64   `anansi:"f64"`
	B    bool      `anansi:"b"`
	S    string    `anansi:"s"`
	IAry []int     `anansi:"iary"`
	UAry []uint64  `anansi:"uary"`
	FAry []float64 `anansi:"fary"`
	SAry []string  `anansi:"sary"`
	BAry []bool    `anansi:"bary"`
}

// UnsupportedScalars is a write-error shape: the container coercion layer only
// accepts int, int32, int64, uint64 and float64. The plan compiles these fields
// with per-node encErr so they fail only when actually encoded, exactly as the
// container path does.
type UnsupportedScalars struct {
	I8  int8    `anansi:"i8"`
	I16 int16   `anansi:"i16"`
	U   uint    `anansi:"u"`
	U8  uint8   `anansi:"u8"`
	U32 uint32  `anansi:"u32"`
	F32 float32 `anansi:"f32"`
}

type AllOmit struct {
	Name  string   `anansi:"name,omitempty"`
	Count int      `anansi:"count,omitempty"`
	Ratio float64  `anansi:"ratio,omitempty"`
	Flag  bool     `anansi:"flag,omitempty"`
	Items []string `anansi:"items,omitempty"`
	Child Inner    `anansi:"child,omitempty"`
}

type Inner struct {
	A string `anansi:"a"`
	B int    `anansi:"b,omitempty"`
}

type Nested struct {
	Level1 struct {
		Level2 struct {
			Leaf string `anansi:"leaf"`
			Num  int    `anansi:"num,omitempty"`
		} `anansi:"level2"`
		Other int `anansi:"other"`
	} `anansi:"level1"`
	Top string `anansi:"top"`
}

type Embedded struct {
	Address `anansi:"addr"` // hmm: embed flattening — tags on the embed name it
	Extra   string          `anansi:"extra"`
}

type Wide struct {
	Aa string `anansi:"aa"`
	Ab string `anansi:"ab"`
	Ac string `anansi:"ac"`
	Ad string `anansi:"ad"`
	Ae string `anansi:"ae"`
	Af string `anansi:"af"`
	Ag string `anansi:"ag"`
	Ah string `anansi:"ah"`
	Ai string `anansi:"ai"`
	Aj string `anansi:"aj"`
	Ak string `anansi:"ak"`
	Al string `anansi:"al"`
	Am string `anansi:"am"`
	An string `anansi:"an"`
	Ao string `anansi:"ao"`
	Ap string `anansi:"ap"`
	Aq string `anansi:"aq"`
	Ar string `anansi:"ar"`
	As string `anansi:"as"`
	At string `anansi:"at"`
	Au string `anansi:"au"`
	Av string `anansi:"av"`
	Aw string `anansi:"aw"`
	Ax string `anansi:"ax"`
	Ay string `anansi:"ay"`
	Az string `anansi:"az"`
}

// --- container-only shapes that the plan now models directly ---

type WithTime struct {
	When time.Time `anansi:"when"`
	Name string    `anansi:"name"`
}

type WithMap struct {
	Meta map[string]any `anansi:"meta"`
	Name string         `anansi:"name"`
}

type WithPtrScalar struct {
	Note *string `anansi:"note"`
	Name string  `anansi:"name"`
}

type WithPtrStruct struct {
	Billing *Address `anansi:"billing"`
	Name    string   `anansi:"name"`
}

type WithDottedTag struct {
	Leaf string `anansi:"meta.title"`
	Name string `anansi:"name"`
}

type WithBytes struct {
	Blob []byte `anansi:"blob"`
	Name string `anansi:"name"`
}

type WithGeometry struct {
	Area [][]float64 `anansi:"area"`
	Name string      `anansi:"name"`
}

type WithAny struct {
	Any  any    `anansi:"any"`
	Name string `anansi:"name"`
}

type WithFixedArray struct {
	Fix  [3]int `anansi:"fix"`
	Name string `anansi:"name"`
}

// WithDuplicateTag binds two Go fields to one schema name. Marshal takes the
// last non-omitted bind; Unmarshal writes every bind, matching the container binder.
type WithDuplicateTag struct {
	A    string `anansi:"x"`
	B    string `anansi:"x"`
	Name string `anansi:"name"`
}

// UnsupportedSlices pins the container's field-at-a-time width check: an empty
// slice serializes as [], while a populated slice fails only when an element is
// actually coerced.
type UnsupportedSlices struct {
	I8  []int8    `anansi:"i8"`
	F32 []float32 `anansi:"f32"`
}

type WithSliceOfPtr struct {
	Lines []*OrderLine `anansi:"lines"`
	Name  string       `anansi:"name"`
}

type EmptyChild struct {
	Child struct{} `anansi:"child"`
	Name  string   `anansi:"name"`
}

// Recursive verifies the builder's memo: the plan reuses the in-progress node
// for Next instead of rebuilding the type forever.
type Recursive struct {
	Value string     `anansi:"value"`
	Next  *Recursive `anansi:"next,omitempty"`
}

// --- harness ---

// marshalContainerOracle serializes v through the schema-driven container
// path: derive a schema-bound pool, populate its typed slots, then serialize.
// It is the byte-level reference the plan must match.
func marshalContainerOracle(v any) ([]byte, error) {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	pool, err := binding.PoolForType(t)
	if err != nil {
		return nil, err
	}
	c := pool.Acquire()
	defer pool.Release(c)
	if err := pool.Populate(c, v); err != nil {
		return nil, err
	}
	return SerializeJSON(pool.CS, c)
}

// unmarshalContainerOracle decodes into typed container slots and binds the
// result into a fresh struct. That is the reference decode behavior.
func unmarshalContainerOracle(data []byte, v any) error {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	pool, err := binding.PoolForType(t)
	if err != nil {
		return err
	}
	c := pool.Acquire()
	defer pool.Release(c)
	if err := DecodeJSONInto(pool.CS, data, c, pool.Containers); err != nil {
		return err
	}
	return pool.Bind(c, v, context.Background())
}

func assertMarshalParity(t *testing.T, name string, v any) {
	t.Helper()
	want, wantErr := marshalContainerOracle(v)
	got, gotErr := Marshal(v)

	if (wantErr == nil) != (gotErr == nil) {
		t.Fatalf("%s: error mismatch: container err=%v, plan err=%v", name, wantErr, gotErr)
	}
	if wantErr != nil {
		return
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("%s: output mismatch\ncontainer: %s\nplan:      %s", name, want, got)
	}
}

func assertUnmarshalParity(t *testing.T, name string, data []byte, target any) {
	t.Helper()
	targetType := reflect.TypeOf(target)

	wantPtr := reflect.New(targetType.Elem())
	wantErr := unmarshalContainerOracle(data, wantPtr.Interface())

	gotPtr := reflect.New(targetType.Elem())
	gotErr := Unmarshal(data, gotPtr.Interface())

	if (wantErr == nil) != (gotErr == nil) {
		t.Fatalf("%s: error mismatch: container err=%v, plan err=%v", name, wantErr, gotErr)
	}
	if wantErr != nil {
		return
	}
	if !reflect.DeepEqual(wantPtr.Elem().Interface(), gotPtr.Elem().Interface()) {
		t.Fatalf("%s: decode mismatch\ncontainer: %+v\nplan:      %+v",
			name, wantPtr.Elem().Interface(), gotPtr.Elem().Interface())
	}
}

// requirePlan asserts the type compiles into a plan. Every tagged shape in
// this suite must be handled by the plan — there is no runtime fallback.
func requirePlan(t *testing.T, v any) {
	t.Helper()
	tt := reflect.TypeOf(v)
	for tt != nil && tt.Kind() == reflect.Pointer {
		tt = tt.Elem()
	}
	if tt == nil || tt.Kind() != reflect.Struct {
		return
	}
	if e := planFor(tt); e.err != nil {
		t.Fatalf("%s: plan compilation failed: %v", tt, e.err)
	}
}

// --- marshal parity over representative values ---

func sampleOrder() Order {
	return Order{
		ID:       "ord-000123",
		Customer: "Acme <Corporation> & Co",
		Status:   "shipped",
		Priority: 2,
		Total:    199.99,
		Paid:     true,
		Tags:     []string{"priority", "gift", "export"},
		Billing: Address{
			Street: "1 Billing \"Way\"",
			City:   "Springfield",
			Zip:    "10001",
		},
		Lines: []OrderLine{
			{SKU: "SKU-001", Quantity: 3, UnitPrice: 19.99},
			{SKU: "SKU-002", Quantity: 1, UnitPrice: 139.99},
			{SKU: "SKU-003", Quantity: 2, UnitPrice: 9.99},
		},
	}
}

func TestMarshalParity(t *testing.T) {
	o := sampleOrder()
	requirePlan(t, &o)

	for _, tc := range marshalCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			requirePlan(t, tc.v)
			assertMarshalParity(t, tc.name, tc.v)
		})
	}
}

// marshalCases is the shared parity set: representative shapes, edge shapes
// (empty/nil arrays, omission extremes) and shapes whose container semantics
// are encoded as per-node plan errors. All of them go through the plan.
func marshalCases() []struct {
	name string
	v    any
} {
	return []struct {
		name string
		v    any
	}{
		{"order/populated", sampleOrder()},
		{"order/zero", Order{}},
		{"order/nil-lines", func() Order { v := sampleOrder(); v.Lines = nil; return v }()},
		{"order/empty-lines", func() Order { v := sampleOrder(); v.Lines = []OrderLine{}; return v }()},
		{"order/empty-line-elem", func() Order { v := sampleOrder(); v.Lines = []OrderLine{{}}; return v }()},
		{"order/nil-tags", func() Order { v := sampleOrder(); v.Tags = nil; return v }()},
		{"order/empty-tags", func() Order { v := sampleOrder(); v.Tags = []string{}; return v }()},
		{"order/empty-strings", func() Order { v := sampleOrder(); v.ID = ""; v.Customer = ""; return v }()},
		{"address/populated", Address{Street: "1 Market St", City: "Berlin", Zip: "10115"}},
		{"address/zero", Address{}},
		{"scalars/extremes", AllScalars{
			I32: math.MinInt32, I64: math.MinInt64, I: math.MinInt,
			U64: math.MaxUint64,
			F64: 1e308,
			B:   true, S: "hello\tworld\n\"quoted\"<html>&amp;",
			IAry: []int{1, -2, 3}, UAry: []uint64{1, 2, math.MaxUint64},
			FAry: []float64{1e-7, 1e21, 0.1, -0.0, 123456789.123456789},
			SAry: []string{"a", "", "<b>&"}, BAry: []bool{true},
		}},
		{"scalars/zero", AllScalars{}},
		{"scalars/nil-arrays", AllScalars{IAry: nil, SAry: nil}},
		{"scalars/empty-arrays", AllScalars{
			IAry: []int{}, UAry: []uint64{}, FAry: []float64{}, SAry: []string{}, BAry: []bool{},
		}},
		{"omit/zero", AllOmit{}},
		{"omit/partial", AllOmit{Name: "x", Flag: true}},
		{"omit/full", AllOmit{Name: "x", Count: 1, Ratio: 0.5, Flag: true, Items: []string{"a"},
			Child: Inner{A: "a", B: 1}}},
		{"omit/empty-items", AllOmit{Name: "x", Items: []string{}}},
		{"omit/empty-child-nonzero", AllOmit{Name: "x", Child: Inner{B: 3}}},
		{"nested/populated", nestedPopulated()},
		{"nested/zero-leaf", nestedZeroLeaf()},
		{"wide/populated", widePopulated()},
		{"wide/zero", Wide{}},

		// Shapes whose semantics are modeled by the plan's dynamic nodes and
		// per-node encode errors; still pinned byte-for-byte to the container.
		{"plan/time", WithTime{When: time.Unix(1700000000, 0).UTC(), Name: "x"}},
		{"plan/map", WithMap{Meta: map[string]any{"k": "v"}, Name: "x"}},
		{"plan/ptr-scalar", func() any { s := "hi"; return WithPtrScalar{Note: &s, Name: "x"} }()},
		{"plan/ptr-struct", func() any {
			return WithPtrStruct{Billing: &Address{City: "SF"}, Name: "x"}
		}()},
		{"plan/dotted-tag", WithDottedTag{Leaf: "x", Name: "y"}},
		{"plan/bytes", WithBytes{Blob: []byte{1, 2, 3}, Name: "x"}},
		{"plan/geometry", WithGeometry{Area: [][]float64{{1, 2}, {3, 4}}, Name: "x"}},
		{"plan/any", WithAny{Any: map[string]any{"b": 2, "a": 1}, Name: "x"}},
		{"plan/any-float", WithAny{Any: 1e-7, Name: "x"}},
		{"plan/fixed-array", WithFixedArray{Fix: [3]int{1, 2, 3}, Name: "x"}},
		{"plan/duplicate-tag", WithDuplicateTag{A: "first", B: "second", Name: "x"}},
		{"plan/slice-of-ptr", WithSliceOfPtr{Lines: []*OrderLine{{SKU: "a"}}, Name: "x"}},
		{"plan/recursive", Recursive{Value: "a", Next: &Recursive{Value: "b"}}},
		{"plan/empty-child", EmptyChild{Name: "x"}},
		{"plan/unsupported-scalars", UnsupportedScalars{I8: 1, U: 2, F32: 1.5}},
		{"plan/unsupported-slices/empty", UnsupportedSlices{I8: []int8{}, F32: []float32{}}},
		{"plan/unsupported-slices/i8", UnsupportedSlices{I8: []int8{1}}},
		{"plan/unsupported-slices/f32", UnsupportedSlices{F32: []float32{1.5}}},
	}
}

// TestMarshalAppendParity pins MarshalAppend to Marshal byte-for-byte over
// the same case set — nil destination and pre-sized destination alike —
// including shapes whose plan nodes surface container-equivalent errors.
func TestMarshalAppendParity(t *testing.T) {
	for _, tc := range marshalCases() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			want, wantErr := Marshal(tc.v)

			got, gotErr := MarshalAppend(nil, tc.v)
			assertAppendEqual(t, "nil-dst", want, wantErr, got, gotErr)

			scratch := make([]byte, 0, 4096)
			got, gotErr = MarshalAppend(scratch, tc.v)
			assertAppendEqual(t, "presized-dst", want, wantErr, got, gotErr)
		})
	}
}

func assertAppendEqual(t *testing.T, label string, want []byte, wantErr error, got []byte, gotErr error) {
	t.Helper()
	if (wantErr == nil) != (gotErr == nil) {
		t.Fatalf("%s: error mismatch: Marshal err=%v, MarshalAppend err=%v", label, wantErr, gotErr)
	}
	if wantErr != nil {
		return
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("%s: output mismatch\nMarshal:       %s\nMarshalAppend: %s", label, want, got)
	}
}

// TestMarshalAppendSteadyStateAllocs is the GC-churn contract: a warm caller
// reusing one buffer generates zero allocations, so a hot endpoint produces
// no serialization garbage for the collector at all.
func TestMarshalAppendSteadyStateAllocs(t *testing.T) {
	o := sampleOrder()
	buf := make([]byte, 0, 1024)
	MarshalAppend(buf[:0], &o) // warm the plan cache and buffer
	avg := testing.AllocsPerRun(200, func() {
		buf, _ = MarshalAppend(buf[:0], &o)
	})
	if avg > 0 {
		t.Fatalf("warm MarshalAppend allocates %v times/op (output %d bytes), want 0", avg, len(buf))
	}
}

// TestMarshalAppendErrorRollback: a mid-encode failure (non-finite float)
// leaves the destination buffer exactly as it was.
func TestMarshalAppendErrorRollback(t *testing.T) {
	o := sampleOrder()
	o.Lines[0].UnitPrice = math.NaN()

	dst := []byte("KEEP")
	got, err := MarshalAppend(dst, &o)
	if err == nil {
		t.Fatalf("expected non-finite float error")
	}
	if string(got) != "KEEP" {
		t.Fatalf("failed append must return dst unchanged, got %q", got)
	}
	if _, err := Marshal(&o); err == nil {
		t.Fatalf("Marshal should fail the same way")
	}
}

func TestMarshalAppendNilPointer(t *testing.T) {
	var p *Order
	if got, err := MarshalAppend(nil, p); err != nil || string(got) != "{}" {
		t.Fatalf("nil pointer: want {}, got %q, err=%v", got, err)
	}
	dst := []byte("PRE")
	if got, err := MarshalAppend(dst, p); err != nil || string(got) != "PRE{}" {
		t.Fatalf("nil pointer onto buffer: want PRE{}, got %q, err=%v", got, err)
	}
	var pv any
	if _, err := MarshalAppend(nil, pv); err == nil {
		t.Fatalf("nil interface: want error")
	}
	if _, err := MarshalAppend(nil, 42); err == nil {
		t.Fatalf("non-struct: want error")
	}
}

func nestedPopulated() Nested {
	var n Nested
	n.Level1.Level2.Leaf = "deep"
	n.Level1.Level2.Num = 7
	n.Level1.Other = 3
	n.Top = "top"
	return n
}

func nestedZeroLeaf() Nested {
	var n Nested
	n.Level1.Other = 1
	n.Top = "t"
	return n
}

func widePopulated() Wide {
	var w Wide
	// Fill every field with a distinct value to exercise ordering.
	names := []string{"aa", "ab", "ac", "ad", "ae", "af", "ag", "ah", "ai", "aj",
		"ak", "al", "am", "an", "ao", "ap", "aq", "ar", "as", "at", "au", "av", "aw", "ax", "ay", "az"}
	rv := reflect.ValueOf(&w).Elem()
	for i, n := range names {
		rv.FieldByName(strings.ToUpper(n[:1]) + n[1:]).SetString("v" + strings.Repeat("x", i))
	}
	return w
}

func TestMarshalNilPointer(t *testing.T) {
	var p *Order
	assertMarshalParity(t, "nil-ptr", p)
	var pv any
	assertMarshalParity(t, "nil-interface", pv)
	assertMarshalParity(t, "non-struct", 42)
}

// --- unmarshal parity ---

func TestUnmarshalParity(t *testing.T) {
	// Valid payloads: container-produced bytes must decode identically.
	payloads := []struct {
		name   string
		data   string
		target any
	}{
		{"order/full", string(mustMarshalContainerOracle(t, sampleOrder())), &Order{}},
		{"order/zero", string(mustMarshalContainerOracle(t, Order{})), &Order{}},
		{"order/missing-keys", `{"id":"x"}`, &Order{}},
		{"order/unknown-keys", `{"id":"x","nope":123,"also":{"deep":[1,2]}}`, &Order{}},
		{"order/nulls", `{"id":null,"total":null,"lines":null,"billing":null,"tags":null,"paid":null,"priority":null}`, &Order{}},
		{"order/empty-object", `{}`, &Order{}},
		{"order/null-document", `null`, &Order{}},
		{"scalars/full", string(mustMarshalContainerOracle(t, AllScalars{
			I32: -32, I64: -64, I: 1, U64: math.MaxUint64, F64: 1.25, B: true, S: "s",
			IAry: []int{1, 2}, UAry: []uint64{3}, FAry: []float64{0.5}, SAry: []string{"x"}, BAry: []bool{true},
		})), &AllScalars{}},
		{"scalars/zero", string(mustMarshalContainerOracle(t, AllScalars{})), &AllScalars{}},
		{"nested/full", string(mustMarshalContainerOracle(t, nestedPopulated())), &Nested{}},
		{"nested/partial", `{"level1":{"level2":{"leaf":"l"}},"top":"t"}`, &Nested{}},
		{"lines/empty-elem", `{"lines":[{}]}`, &Order{}},
		{"lines/whitespace", "  \t\n { \"id\" : \"x\" , \"priority\" : 4 } \n ", &Order{}},
		{"strings/escaped", `{"id":"a\"b\\c\nd\ne<>&"}`, &Order{}},
		{"strings/unicode", `{"id":"héllo \u2028 \U0001F600"}`, &Order{}},
		{"strings/surrogates", `{"id":"😀"}`, &Order{}},
		{"strings/unpaired-high", `{"id":"\ud800"}`, &Order{}},
		{"strings/unpaired-low", `{"id":"\udc00x"}`, &Order{}},
		{"strings/unpaired-pair", `{"id":"\ud800\ud800"}`, &Order{}},
		{"strings/escaped-keys", `{"\u0069d":"a","pri\u006frity":2}`, &Order{}},
		{"numbers/floats", `{"total":3.5,"unit":0}`, &struct {
			Total float64 `anansi:"total"`
			Unit  float64 `anansi:"unit"`
		}{}},
		{"numbers/ints", `{"priority":9223372036854775807}`, &Order{}},
		{"arrays/empty", `{"tags":[],"lines":[]}`, &Order{}},

		// Dynamic and container-only shapes now handled directly by the plan.
		{"map", `{"meta":{"k":"v","n":3},"name":"x"}`, &WithMap{}},
		{"ptr-scalar", `{"note":"hi"}`, &WithPtrScalar{}},
		{"ptr-scalar/null", `{"note":null}`, &WithPtrScalar{}},
		{"ptr-struct", `{"billing":{"a":"a"}}`, &WithPtrStruct{}},
		{"ptr-struct/empty", `{"billing":{}}`, &WithPtrStruct{}},
		{"dotted-tag", `{"meta":{"title":"x"},"name":"y"}`, &WithDottedTag{}},
		{"bytes", `{"blob":"AQID","name":"x"}`, &WithBytes{}},
		{"geometry", `{"area":[[1,2],[3,4]],"name":"x"}`, &WithGeometry{}},
		{"time/object", `{"when":{},"name":"x"}`, &WithTime{}},
		{"any", `{"any":{"b":2,"a":1},"name":"x"}`, &WithAny{}},
		{"any/float", `{"any":1e-7,"name":"x"}`, &WithAny{}},
		{"fixed-array", `{"fix":[1,2,3],"name":"x"}`, &WithFixedArray{}},
		{"duplicate-tag", `{"x":"v","name":"x"}`, &WithDuplicateTag{}},
		{"slice-of-ptr", `{"lines":[{"a":"a"},{}]}`, &WithSliceOfPtr{}},
		{"recursive", `{"value":"a","next":{"value":"b"}}`, &Recursive{}},
		{"unsupported-slices", `{"i8":[1,2],"f32":[1.5]}`, &UnsupportedSlices{}},
	}

	for _, tc := range payloads {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			assertUnmarshalParity(t, tc.name, []byte(tc.data), tc.target)
		})
	}
}

func TestUnmarshalParityErrors(t *testing.T) {
	// Both paths must reject these; only error-vs-nil parity is asserted —
	// message text legitimately differs.
	bad := []struct {
		name   string
		data   string
		target any
	}{
		{"int/fractional", `{"priority":3.5}`, &Order{}},
		{"int/float-form", `{"priority":3.0}`, &Order{}},
		{"int/exponent", `{"priority":3e2}`, &Order{}},
		{"int/overflow", `{"priority":9223372036854775808}`, &Order{}},
		{"int/string", `{"priority":"3"}`, &Order{}},
		{"int/bool", `{"priority":true}`, &Order{}},
		{"int/object", `{"priority":{}}`, &Order{}},
		{"int/array", `{"priority":[]}`, &Order{}},
		{"float/string", `{"total":"3.5"}`, &Order{}},
		{"float/trailing-dot", `{"total":1.}`, &Order{}},
		{"float/trailing-dot-exp", `{"total":1.e5}`, &Order{}},
		{"float/bare-exp", `{"total":1e}`, &Order{}},
		{"float/bare-exp-sign", `{"total":1e+}`, &Order{}},
		{"float/leading-dot", `{"total":.5}`, &Order{}},
		{"bool/string", `{"paid":"true"}`, &Order{}},
		{"bool/number", `{"paid":1}`, &Order{}},
		{"string/number", `{"id":5}`, &Order{}},
		{"string/object", `{"id":{}}`, &Order{}},
		{"object/scalar", `{"billing":5}`, &Order{}},
		{"object/array", `{"billing":[1]}`, &Order{}},
		{"array/scalar", `{"lines":5}`, &Order{}},
		{"array/object-elem", `{"lines":[5]}`, &Order{}},
		{"array/null-elem", `{"lines":[null]}`, &Order{}},
		{"array/string-elem", `{"tags":[1]}`, &Order{}},
		{"array/bool-elem", `{"tags":[true]}`, &Order{}},
		{"nested/mismatch", `{"level1":5}`, &Nested{}},
		{"trailing/garbage", `{"id":"x"} trailing`, &Order{}},
		{"trailing/second-doc", `{"id":"x"}{"id":"y"}`, &Order{}},
		{"empty/input", ``, &Order{}},
		{"empty/only-ws", `   `, &Order{}},
		{"malformed/truncated", `{"id":`, &Order{}},
		{"malformed/no-colon", `{"id" "x"}`, &Order{}},
		{"malformed/bad-literal", `{"paid":tru}`, &Order{}},
		{"malformed/bad-number", `{"priority":01}`, &Order{}},
		{"malformed/leading-plus", `{"priority":+1}`, &Order{}},
		{"malformed/lone-comma", `{"id":"x",}`, &Order{}},
		{"malformed/bad-escape", `{"id":"\x"}`, &Order{}},
		{"malformed/control-in-string", "{\"id\":\"a\x01b\"}", &Order{}},
		{"malformed/unterminated-string", `{"id":"abc}`, &Order{}},
		{"malformed/unterminated-object", `{"id":"x"`, &Order{}},
		{"malformed/array-no-close", `{"tags":["a"`, &Order{}},
		{"malformed/top-level-array", `[1]`, &Order{}},
		{"malformed/top-level-scalar", `5`, &Order{}},
		{"scalars/type-swap", string(mustMarshalContainerOracle(t, AllScalars{I32: 1})), &Order{}},
	}

	for _, tc := range bad {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			assertUnmarshalParity(t, tc.name, []byte(tc.data), tc.target)
		})
	}
}

// escapedTagOrder exercises field names that the emitter escapes (`&`, `<`,
// `"`) and therefore keys that the decoder must unescape before lookup.
type escapedTagOrder struct {
	Amp   string `anansi:"a&b"`
	Lt    string `anansi:"c<d"`
	Quote string `anansi:"e\"f"`
	Plain string `anansi:"plain"`
}

func TestEscapedObjectKeysRoundTrip(t *testing.T) {
	want := escapedTagOrder{Amp: "x", Lt: "y", Quote: "z", Plain: "p"}
	data, err := Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`\u0026`)) || !bytes.Contains(data, []byte(`\u003c`)) {
		t.Fatalf("expected HTML-escaped keys, got %s", data)
	}
	var got escapedTagOrder
	if err := Unmarshal(data, &got); err != nil {
		t.Fatalf("round trip of escaped keys: %v (payload %s)", err, data)
	}
	if got != want {
		t.Fatalf("escaped-key round trip mismatch: got %+v want %+v", got, want)
	}
	// Hand-written escapes (including a unicode escape inside a plain key)
	// must resolve too, and agree with the container path.
	for _, payload := range []string{
		`{"a\u0026b":"x","c\u003cd":"y","e\"f":"z","plain":"p"}`,
		`{"pl\u0061in":"p"}`,
	} {
		assertUnmarshalParity(t, "escaped-keys", []byte(payload), &escapedTagOrder{})
	}
}

// TestUnmarshalReplacesExistingSlices pins that a decode replaces a field's
// contents instead of appending to elements left over from a previous decode
// into the same target (the container path always binds a fresh slice).
func TestUnmarshalReplacesExistingSlices(t *testing.T) {
	src := sampleOrder()
	data := mustMarshalContainerOracle(t, src)
	stale := sampleOrder()
	stale.Tags = []string{"old-1", "old-2", "old-3", "old-4", "old-5"}
	stale.Lines = []OrderLine{{SKU: "old-a"}, {SKU: "old-b"}, {SKU: "old-c"}}

	wantOut := stale
	if err := unmarshalContainerOracle(data, &wantOut); err != nil {
		t.Fatal(err)
	}
	gotOut := stale
	if err := Unmarshal(data, &gotOut); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotOut, wantOut) {
		t.Fatalf("plan differs from container on prepopulated target:\nplan=%+v\ncontainer=%+v", gotOut, wantOut)
	}
	if !reflect.DeepEqual(gotOut, src) {
		t.Fatalf("prepopulated target not replaced: got %+v want %+v", gotOut, src)
	}
}

func TestUnmarshalNilPointer(t *testing.T) {
	var p *Order
	wantErr := unmarshalContainerOracle([]byte(`{}`), p)
	gotErr := Unmarshal([]byte(`{}`), p)
	if (wantErr == nil) != (gotErr == nil) {
		t.Fatalf("nil target: container err=%v plan err=%v", wantErr, gotErr)
	}
}

// --- round trips through the plan ---

func TestPlanRoundTrip(t *testing.T) {
	shapes := []any{sampleOrder(), Address{City: "x"}, AllScalars{
		I32: -1, I64: 9, U64: 7, F64: 1.5, B: true, S: "s",
		IAry: []int{1, 2}, UAry: []uint64{3}, FAry: []float64{2.5}, SAry: []string{"a"}, BAry: []bool{false},
	}, nestedPopulated(), AllOmit{Name: "n", Child: Inner{A: "a"}}}
	for _, in := range shapes {
		b, err := Marshal(in)
		if err != nil {
			t.Fatalf("Marshal(%T): %v", in, err)
		}
		out := reflect.New(reflect.TypeOf(in)).Interface()
		if err := Unmarshal(b, out); err != nil {
			t.Fatalf("Unmarshal(%T): %v (payload %s)", in, err, b)
		}
		if got := reflect.ValueOf(out).Elem().Interface(); !reflect.DeepEqual(in, got) {
			t.Fatalf("%T round trip mismatch:\n in=%+v\nout=%+v\npayload=%s", in, in, got, b)
		}
	}
}

// Determinism: repeated marshals through the plan are byte-identical.
func TestPlanDeterministic(t *testing.T) {
	first, err := Marshal(sampleOrder())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		again, err := Marshal(sampleOrder())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, again) {
			t.Fatal("plan marshal is nondeterministic")
		}
	}
}

func mustMarshalContainerOracle(t *testing.T, v any) []byte {
	t.Helper()
	b, err := marshalContainerOracle(v)
	if err != nil {
		t.Fatalf("container marshal(%T): %v", v, err)
	}
	return b
}
