package document

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// These tests pin down how the address of a field behaves today, so that a
// change to the algorithm (see devnote #addr-20261206-001) is deliberate.
//
// Ids are UUIDv7-shaped and sort by their leading digits, standing in for
// creation order: a later id means a field added later.
const (
	asIDField  = "019f4065-0a3d-7ea1-bc46-bbaeed4bfd6d"
	asIDMeta   = "019f4065-0a3d-7ecf-a2eb-7af6e1fdd6f0"
	asMetaSch  = "019f4065-0a3d-7ed7-8ab1-417acc881135"
	asName     = "01a00000-0000-7000-8000-000000000001"
	asEmail    = "01a00000-0000-7000-8000-000000000002"
	asAge      = "01a00000-0000-7000-8000-000000000003"
	asAddr     = "01a00000-0000-7000-8000-000000000004"
	asAddrSch  = "01a00000-0000-7000-8000-0000000000a4"
	asStreet   = "01a00000-0000-7000-8000-0000000000a5"
	asCity     = "01a00000-0000-7000-8000-0000000000a6"
	asTags     = "01a00000-0000-7000-8000-000000000007"
	asBilling  = "01a00000-0000-7000-8000-000000000008"
	asBillSch  = "01a00000-0000-7000-8000-0000000000b8"
	asBillStr  = "01a00000-0000-7000-8000-0000000000b9"
	asAppended = "01b00000-0000-7000-8000-000000000009" // later than every existing field
	asInserted = "019f9000-0000-7000-8000-000000000009" // sorts after the system fields, before the rest
	asZip      = "01b00000-0000-7000-8000-0000000000b1" // nested field added later
)

type asField struct{ id, json string }

func asF(id, name, typ, extra string) asField {
	return asField{id, fmt.Sprintf(`"%s":{"name":"%s","type":"%s"%s}`, id, name, typ, extra)}
}

const asMetaSchema = `"` + asMetaSch + `":{"fields":{
 "019f32a2-1eb3-7c39-885e-c3d545f981ac":{"name":"version","required":true,"type":"number"},
 "019f32a2-1eb5-72a9-a0d6-086140f78a85":{"name":"updated","required":true,"type":"string"},
 "019f32a2-1eb5-7440-b104-8d774438853a":{"name":"checksum","required":true,"type":"string"}}}`

func asBuild(root, addr []asField, rng *rand.Rand, extra ...string) string {
	join := func(fs []asField) string {
		c := append([]asField(nil), fs...)
		if rng != nil {
			rng.Shuffle(len(c), func(i, j int) { c[i], c[j] = c[j], c[i] })
		}
		parts := make([]string, len(c))
		for i, x := range c {
			parts[i] = x.json
		}
		return strings.Join(parts, ",")
	}
	schemas := asMetaSchema
	if len(addr) > 0 {
		schemas += `,"` + asAddrSch + `":{"fields":{` + join(addr) + `}}`
	}
	for _, e := range extra {
		schemas += "," + e
	}
	return `{"name":"_t_","version":"1.0.0","fields":{` + join(root) + `},"schemas":{` + schemas + `}}`
}

func asBaseRoot() []asField {
	return []asField{
		asF(asIDField, "_id_", "string", `,"required":true,"unique":true`),
		asF(asIDMeta, "_metadata_", "object", `,"schema":{"id":"`+asMetaSch+`"}`),
		asF(asName, "name", "string", ""),
		asF(asEmail, "email", "string", ""),
		asF(asAge, "age", "number", ""),
		asF(asAddr, "address", "object", `,"schema":{"id":"`+asAddrSch+`"}`),
		asF(asTags, "tags", "array", `,"itemsType":"string"`),
	}
}

func asBaseAddr() []asField {
	return []asField{asF(asStreet, "street", "string", ""), asF(asCity, "city", "string", "")}
}

var asProbe = []string{"name", "email", "age", "address.street", "address.city", "address.zip", "tags", "mail", "billing.street"}

func asAddresses(t *testing.T, schemaJSON string) map[string]string {
	t.Helper()
	pool, err := NewDocumentPoolFromJSON([]byte(schemaJSON))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	d, err := pool.New()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, p := range asProbe {
		rp, _, err := d.resolvePath(p)
		if err != nil {
			continue // not part of this variant
		}
		out[p] = fmt.Sprint(pool.CompiledSchema().Address(rp))
	}
	return out
}

// moved lists the probed paths present in both layouts whose address differs.
func moved(before, after map[string]string) []string {
	var out []string
	for _, p := range asProbe {
		if b, ok := before[p]; ok {
			if a, ok := after[p]; ok && a != b {
				out = append(out, p)
			}
		}
	}
	return out
}

// For one schema the addresses never varied: not across recompiles, and not
// with the order of the entries in the JSON.
func TestAddressStability_SameSchemaSameAddresses(t *testing.T) {
	base := asAddresses(t, asBuild(asBaseRoot(), asBaseAddr(), nil))

	for i := 0; i < 100; i++ {
		if got := moved(base, asAddresses(t, asBuild(asBaseRoot(), asBaseAddr(), nil))); len(got) > 0 {
			t.Fatalf("recompile %d moved %v", i, got)
		}
		rng := rand.New(rand.NewSource(int64(i)))
		if got := moved(base, asAddresses(t, asBuild(asBaseRoot(), asBaseAddr(), rng))); len(got) > 0 {
			t.Fatalf("shuffled order %d moved %v", i, got)
		}
	}
}

// How an existing field's address responds to a change in the schema.
// "Today" because the algorithm is positional; if a reserved-ids mechanism or
// a different scheme lands, the cases marked "shifts" are expected to change.
func TestAddressStability_CurrentBehaviourAcrossSchemaChanges(t *testing.T) {
	withBilling := func(addr []asField) string {
		root := append(asBaseRoot(), asF(asBilling, "billing", "object", `,"schema":{"id":"`+asBillSch+`"}`))
		return asBuild(root, addr, nil, `"`+asBillSch+`":{"fields":{`+asF(asBillStr, "street", "string", "").json+`}}`)
	}
	without := func(id string) []asField {
		var out []asField
		for _, x := range asBaseRoot() {
			if x.id != id {
				out = append(out, x)
			}
		}
		return out
	}
	renamed := asBaseRoot()
	for i := range renamed {
		if renamed[i].id == asEmail {
			renamed[i] = asF(asEmail, "mail", "string", "")
		}
	}

	cases := []struct {
		name   string
		base   string
		change string
		shifts bool
	}{
		{"rename keeps the address", asBuild(asBaseRoot(), asBaseAddr(), nil), asBuild(renamed, asBaseAddr(), nil), false},
		{"root field appended with a later id",
			asBuild(asBaseRoot(), asBaseAddr(), nil),
			asBuild(append(asBaseRoot(), asF(asAppended, "new", "string", "")), asBaseAddr(), nil), false},
		{"nested field appended to the last nested object",
			asBuild(asBaseRoot(), asBaseAddr(), nil),
			asBuild(asBaseRoot(), append(asBaseAddr(), asF(asZip, "zip", "string", "")), nil), false},
		{"field inserted with an earlier id",
			asBuild(asBaseRoot(), asBaseAddr(), nil),
			asBuild(append(asBaseRoot(), asF(asInserted, "early", "string", "")), asBaseAddr(), nil), true},
		{"field removed",
			asBuild(asBaseRoot(), asBaseAddr(), nil),
			asBuild(without(asEmail), asBaseAddr(), nil), true},
		{"nested object grows while another object follows it",
			withBilling(asBaseAddr()),
			withBilling(append(asBaseAddr(), asF(asZip, "zip", "string", ""))), true},
		{"a projection as its own subset schema",
			asBuild(asBaseRoot(), asBaseAddr(), nil),
			asBuild(without(asAge), asBaseAddr(), nil), true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before, after := asAddresses(t, tc.base), asAddresses(t, tc.change)
			got := moved(before, after)
			if tc.shifts && len(got) == 0 {
				t.Errorf("expected existing addresses to shift, none did")
			}
			if !tc.shifts && len(got) > 0 {
				t.Errorf("expected existing addresses to stay, but %v moved", got)
			}
		})
	}

	// A renamed field keeps the address it had under its old name.
	before := asAddresses(t, asBuild(asBaseRoot(), asBaseAddr(), nil))
	after := asAddresses(t, asBuild(renamed, asBaseAddr(), nil))
	if before["email"] == "" || before["email"] != after["mail"] {
		t.Errorf("renamed field address = %q, want %q", after["mail"], before["email"])
	}
}
