package definition

import (
	"encoding/json"
	"sort"

	"github.com/asaidimu/go-anansi/v8/core/common"
)

type BaseSchema struct {
	Name        string                      `json:"name,omitempty"`
	Description string                      `json:"description,omitempty"`
	Fields      map[FieldId]Field           `json:"fields,omitempty"`
	Indexes     map[IndexID]Index           `json:"indexes,omitempty"`
	Constraints map[ConstraintId]Constraint `json:"constraints,omitempty"`
	Metadata    map[string]any              `json:"metadata,omitempty"`
}

// FindField finds a field by its name.
func (b BaseSchema) FindField(name string) (FieldId, *Field) {
	for id, field := range b.Fields {
		if string(field.Name) == name {
			return id, &field
		}
	}
	return "", nil
}

// FieldNames returns all field names in the schema, sorted alphabetically.
func (b BaseSchema) FieldNames() []string {
	names := make([]string, 0, len(b.Fields))
	for _, field := range b.Fields {
		names = append(names, string(field.Name))
	}
	sort.Strings(names)
	return names
}

type NestedSchemaMode byte

const (
	NestedSchemaModeField NestedSchemaMode = iota + 1
	NestedSchemaModeSchema
)

type NestedSchema struct {
	// The shema part
	BaseSchema

	// The field definition part
	FieldProperties

	Values   LiteralValues `json:"values,omitempty"`
	Concrete bool           `json:"concrete,omitempty"`
}

func (ns NestedSchema) MarshalJSON() ([]byte, error) {
	type Alias NestedSchema

	proxy := struct {
		Alias
		Default *LiteralValue         `json:"default,omitempty"`
		Schema  *FieldSchemaReference `json:"schema,omitempty"`
	}{
		Alias: Alias(ns),
	}

	if !ns.Default.IsZero() && !ns.Default.IsNull() {
		proxy.Default = &ns.FieldProperties.Default
	}

	if !ns.Schema.IsZero() {
		proxy.Schema = &ns.FieldProperties.Schema
	}

	return json.Marshal(proxy)
}

// @note #addr-20261206-002 todo : Schemas gain an optional "reserved" field to keep addresses stable
// @priority high
// @tags #addressing #schema #evolution
// @author claude
// @see #addr-20261206-001
//
// Proposal: every schema and nested schema may carry a top-level optional "reserved" of type
// Record<"field" | "schema", string[]>, listing ids that were removed and must not be reused, for example
// {"field": ["01a0..."], "schema": ["01a0..."]}. It lets a removal leave the layout alone instead of shifting every
// address after it (the removal case in #addr-20261206-001), as protobuf's reserved does.
//
// Open points:
//   - A reserved field id keeps its place in the id ordering and its slot, so later addresses do not move. A reserved
//     schema id alone does not say how large the removed sub-block was, and that footprint decides the addresses of later
//     siblings. Either record the footprint (for example {"id": ..., "footprint": n}), or accept that removing an object
//     field still shifts later siblings.
//   - Inserting a field whose id sorts before existing or reserved ids still shifts everything after it. Enforce that new
//     ids sort after every existing and reserved id (UUIDv7 ids do when generated later), in validation and in schema diff.
//   - Validation: a reserved id must not also appear in fields or schemas, and the compiler should report the clash.
//   - Removal becomes "move the id to reserved" in the schema diff, in migrations and in the lockfile, and codegen has to
//     keep the tombstones when it computes addresses and translation tables.
//   - Reserved slots are never reclaimed, so they count against the 2^14 single-step and 2^27 multi-step limits; long-lived
//     schemas need a deliberate way to retire them (a layout version bump).
//   - The reserved list is part of the layout, so it belongs in the layout fingerprint.

type Schema struct {
	Version *common.Version `json:"version"`
	BaseSchema
	Schemas map[SchemaId]NestedSchema `json:"schemas,omitempty"`
}

// MarshalJSON serializes the schema via the walker-based ToJSON pipeline, so
// that encoding/json output matches ToJSON exactly. The default struct-tag
// marshaling would otherwise leak internal state — most notably it emits an
// empty "id" on inline schema references (see Rule 20 in schema_rules.md,
// which forbids ids on inline descriptors).
func (s Schema) MarshalJSON() ([]byte, error) {
	return s.ToJSON(), nil
}

// Helper function to check if schema effectively represents an object
func (schema NestedSchema) isEffectivelyObject(parentSchema *Schema, depth ...int) bool {
	d := 0
	if len(depth) > 0 {
		d = depth[0]
	}
	if d > 500 {
		return false
	}

	// Schema mode: has Fields
	if len(schema.Fields) > 0 {
		return true
	}

	// Type mode: check the type
	switch schema.Type {
	case FieldTypeObject, FieldTypeRecord:
		return true
	case FieldTypeComposite:
		if schema.Schema.IsZero() || !schema.Schema.IsMultiple() {
			return false
		}

		refs, err := FieldSchemaAs[[]SchemaReference](schema.Schema)
		if err != nil {
			return false
		}
		for _, componentRef := range refs {
			componentSchema, exists := parentSchema.Schemas[componentRef.ID]
			if !exists {
				return false
			}
			if !componentSchema.isEffectivelyObject(parentSchema, d+1) {
				return false
			}
		}
		return true

	case FieldTypeUnion:
		if schema.Schema.IsZero() || !schema.Schema.IsMultiple() {
			return false
		}

		refs, err := FieldSchemaAs[[]SchemaReference](schema.Schema)
		if err != nil {
			return false
		}
		for _, variantRef := range refs {
			variantSchema, exists := parentSchema.Schemas[variantRef.ID]
			if !exists || !variantSchema.isEffectivelyObject(parentSchema, d+1) {
				return false
			}
		}
		return true

	default:
		return false
	}
}
