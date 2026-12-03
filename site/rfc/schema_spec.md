# Schema Definition Specification

> **Version:** 1.0.0
> **Name:** SchemaDefinition
> **Description:** Meta-schema defining the structure of schema definitions

---

## Preface

This document is a language-agnostic specification of the schema definition system. It is organized so that any implementer can:

1. Understand **what must be validated** (the semantic rules).
2. Implement **named predicates** that enforce those rules, with a consistent naming convention.
3. Attach each predicate at the **correct scope** and understand why.

**Predicate names are normative; the function bodies are not.** Two implementations may share the same predicate names while using different internal logic, as long as the behaviour described here is preserved.
---

## Table of Contents

- [Part I — Conventions](#part-i--conventions)
  - [1.1 Normative Language](#11-normative-language)
  - [1.2 Predicate Naming Convention](#12-predicate-naming-convention)
  - [1.3 Validation Model](#13-validation-model)
  - [1.4 Validation Context](#14-validation-context)
- [Part II — Predicate Reference](#part-ii--predicate-reference)
  - [2.1 SchemaDefinition-scoped Predicates](#21-schemadefinition-scoped-predicates)
  - [2.2 NestedSchemaDefinition-scoped Predicates](#22-nestedschemadefinition-scoped-predicates)
  - [2.3 FieldDefinition-scoped Predicates](#23-fielddefinition-scoped-predicates)
  - [2.4 SchemaReference-scoped Predicates](#24-schemareference-scoped-predicates)
  - [2.5 IndexDefinition-scoped Predicates](#25-indexdefinition-scoped-predicates)
  - [2.6 IndexCondition-scoped Predicates](#26-indexcondition-scoped-predicates)
  - [2.7 Constraint-scoped Predicates](#27-constraint-scoped-predicates)
- [Part III — Semantic Rules](#part-iii--semantic-rules)
- [Part IV — Type System](#part-iv--type-system)
- [Part V — Constraint Catalogue](#part-v--constraint-catalogue)
- [Part VI — Formal Meta-Schema](#part-vi--formal-meta-schema)

---

## Part I — Conventions

### 1.1 Normative Language

| Term | Meaning |
|------|---------|
| **MUST** | An absolute requirement. |
| **MUST NOT** | An absolute prohibition. |
| **SHOULD** | Recommended, but deviations are permitted if justified. |
| **Predicate** | A named validation function. The name is normative; the implementation is not. |
| **Constraint** | A named entry in a `constraints` map. Its `name` is a stable identifier; its `predicate` is the predicate name defined here. |
| **Scope** | The type whose `constraints` map carries the predicate. |
| **Rule** | A normative semantic statement in Part III. |

A document is **valid** iff every predicate invoked against it returns `Valid`.

---

### 1.2 Predicate Naming Convention

All predicate names are `snake_case` and **start with a canonical verb prefix**. The prefix determines the shape of the check and makes the catalogue scannable.

| Prefix | Meaning | Example |
|--------|---------|---------|
| `require_` | The subject MUST have the stated property | `require_field_name` |
| `prohibit_` | The subject MUST NOT have the stated property | `prohibit_schema_on_primitives` |
| `exclusive_` | The subject MUST be exactly one of the stated shapes | `exclusive_constraint_shapes` |
| `match_` | Two values MUST be mutually compatible | `match_default_to_field_type` |
| `resolve_` | Referenced identifiers MUST exist in scope | `resolve_schema_references` |
| `unique_` | The stated set MUST contain no duplicates | `unique_field_ids` |
| `cardinality_` | The subject MUST have the stated cardinality | `cardinality_record_schema_zero_or_one` |

**One predicate = one rule.** Where a semantic rule spans multiple checks (e.g. Rule 5 covers both cardinality and object-likeness), it is split into multiple predicates. Predicates are never overloaded.

**Naming stability.** The names below are the canonical predicate names. Implementations MUST use these names in the `predicate` field of `ConstraintRule`. The `name` field of the enclosing `Constraint` remains the human-readable constraint identifier (preserved from the existing meta-schema for backward compatibility; see Part V).

---

### 1.3 Validation Model

Validation proceeds in three phases:

1. **Structural phase** — the document is parsed against the type system (Part IV). Field types must be known, records must have the right shape.
2. **Predicate phase** — every predicate attached to a `constraints` map is invoked against its scope, in the order listed in Part V.
3. **Resolution phase** — predicates whose results depend on the whole document (`resolve_*`, `unique_*`) are re-run after all fragments are parsed.

Predicates are **pure**: given the same `(value, context)` they MUST return the same result. Predicates MUST NOT mutate their inputs.

**Return type.** Every predicate returns one of:

```text
Valid
Invalid { reason: string, path?: string[] }
```

Implementations MAY return additional diagnostic fields; only `reason` is normative.

---

### 1.4 Validation Context

Every predicate receives the value at its **scope** plus a **validation context**. The context is read-only.

```text
ValidationContext {
  root:           SchemaDefinition            // the top-level document
  schemaStack:    NestedSchemaDefinition[]    // ancestry of the current schema
  fieldStack:     FieldDefinition[]           // ancestry of the current field
  path:           string[]                    // e.g. ["schemas", "0193…", "fields", "0193…"]
  schemaIndex:    Map<string, NestedSchemaDefinition>  // all named schemas, for resolve_*
}
```

`schemaIndex` is what makes cross-reference predicates (`resolve_schema_references`, `resolve_index_fields`, `resolve_constraint_fields`) implementable without re-walking the document.

---

## Part II — Predicate Reference

Each entry below is one predicate. Fields:

- **Scope** — where the predicate is attached. The rationale explains why.
- **Signature** — inputs and return type.
- **Behaviour** — what the predicate checks, step by step.
- **Rules applied** — references into Part III.
- **Rationale** — why this predicate lives at this scope.
- **Alias** — the constraint `name` currently used in the formal meta-schema (for traceability; see Part V).

---

### 2.1 SchemaDefinition-scoped Predicates

These run once per top-level `SchemaDefinition`. They need the whole document to be meaningful, which is why they live here rather than on individual fields.

---

#### `unique_field_ids`

**Scope:** `SchemaDefinition.constraints`

**Signature:**
```text
unique_field_ids(root: SchemaDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. Traverse `root.fields` and, recursively, every `NestedSchemaDefinition` reachable through `root.schemas`.
2. Collect every `FieldId` key encountered.
3. If any key appears more than once, return `Invalid` with the duplicated key and both paths.
4. Otherwise return `Valid`.

**Rules applied:** [Rule 1](#rule-1-global-field-id-uniqueness)

**Rationale:** Uniqueness is a cross-cutting concern — it requires seeing every field in the hierarchy. It cannot be checked at `FieldDefinition` scope because a single field has no knowledge of its siblings across nested schemas. `SchemaDefinition` is the narrowest scope with the full picture.

**Alias:** `global_field_id_uniqueness`

---

#### `resolve_schema_references`

**Scope:** `SchemaDefinition.constraints` (and re-used at `SchemaReference.constraints`, see [2.4](#24-schemareference-scoped-predicates))

**Signature:**
```text
resolve_schema_references(root: SchemaDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. Walk every `FieldDefinition.schema` reference (all three forms — see [Rule 20](#rule-20-schema-reference-forms-and-mutual-exclusivity)).
2. For each `id` encountered, look it up in `ctx.schemaIndex`.
3. If any `id` is absent, return `Invalid` with the dangling id and the path where it was referenced.
4. Otherwise return `Valid`.

**Rules applied:** [Rule 14](#rule-14-schema-reference-integrity)

**Rationale:** Reference resolution needs the complete `schemaIndex`, which only exists after the whole document is parsed. `SchemaDefinition` is the only scope that guarantees this view. The same predicate is re-attached at `SchemaReference` scope (see 2.4) so that a reference can be validated in isolation during incremental parsing.

**Alias:** `schema_reference_integrity`

---

#### `require_schema_name`

**Scope:** `SchemaDefinition.constraints` **and** `NestedSchemaDefinition.constraints`

**Signature:**
```text
require_schema_name(schema: SchemaDefinition | NestedSchemaDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `schema.name` is absent or an empty string, return `Invalid` with reason `"schema name is required"`.
2. Otherwise return `Valid`.

**Rules applied:** [Rule 21](#rule-21-naming-and-identifier-requirements)

**Rationale:** `name` is a local property of the schema. It is attached at both `SchemaDefinition` and `NestedSchemaDefinition` because both types carry a `name` field, and both must be named. It is not attached at `FieldDefinition` because fields have their own predicate (`require_field_name`).

**Alias:** `schema_name_required`

---

#### `require_uuidv7_field_ids`

**Scope:** `SchemaDefinition.constraints`

**Signature:**
```text
require_uuidv7_field_ids(root: SchemaDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. For every key in every `fields` record (top-level and nested), parse the key as a UUIDv7.
2. If any key fails parsing (wrong format, wrong version nibble, wrong variant), return `Invalid` with the offending key and path.
3. Otherwise return `Valid`.

**Rules applied:** [Rule 21](#rule-21-naming-and-identifier-requirements)

**Rationale:** Field IDs are keys in a record, not a property of any individual field value. The check spans the whole hierarchy and therefore belongs at `SchemaDefinition` scope, not `FieldDefinition` scope.

**Alias:** `field_id_must_be_uuidv7`

---

### 2.2 NestedSchemaDefinition-scoped Predicates

These run once per nested schema. They check properties of the nested schema itself, independent of its children.

---

#### `exclusive_nested_schema_modes`

**Scope:** `NestedSchemaDefinition.constraints`

**Signature:**
```text
exclusive_nested_schema_modes(nested: NestedSchemaDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. Compute whether the nested schema is in **Schema mode** (any of `fields`, `indexes`, `constraints`, `metadata` populated).
2. Compute whether it is in **Type mode** (any of `type`, `schema`, `values` populated).
3. If both are true, return `Invalid` with reason `"nested schema mixes Schema mode and Type mode"`.
4. If neither is true, return `Invalid` with reason `"nested schema must declare a mode"`.
5. If the nested schema is in Type mode and `type == "object"`, return `Invalid` (object is never valid in Type mode).
6. Otherwise return `Valid`.

**Rules applied:** [Rule 2](#rule-2-nested-schema-mode-exclusivity)

**Rationale:** Mode exclusivity is a property of one nested schema, evaluated against its own fields. It does not need the parent or the whole document. Attaching it at `NestedSchemaDefinition` gives a precise error path (`schemas.<id>`), and keeps the predicate cheap.

**Alias:** `nested_schema_mode_exclusive`

---

### 2.3 FieldDefinition-scoped Predicates

These run once per field. They check the relationship between the field's `type` and its `schema`/`default`/`unique` properties.

---

#### `prohibit_schema_on_primitives`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
prohibit_schema_on_primitives(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type` is one of `string`, `number`, `integer`, `decimal`, `boolean`, `bytes`, `geometry`, `unknown` **and** `field.schema` is present, return `Invalid` with reason `"<type> fields must not declare a schema"`.
2. Otherwise return `Valid`.

**Rules applied:** [Rule 3](#rule-3-primitive-schema-references), [Rule 19](#rule-19-bytes-field-semantics)

**Rationale:** This is a local check on a single field. It needs no ancestor context. Attaching it at `FieldDefinition` reports the failure at the field's own path (`fields.<id>`) and allows parallel validation.

**Alias:** `primitives_no_schema`

---

#### `require_valid_enum_reference`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
require_valid_enum_reference(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type != "enum"`, return `Valid` (this predicate is vacuous for non-enums).
2. If `field.schema` is absent, return `Invalid` with reason `"enum fields require a schema reference"`.
3. Resolve the referenced schema via `ctx.schemaIndex`. If the schema does not exist, return `Invalid` (also caught by `resolve_schema_references`, but reported here for clarity).
4. If the referenced schema's `type` is not one of `string`, `number`, `integer`, `decimal`, return `Invalid`.
5. If the referenced schema's `values` is absent or empty, return `Invalid`.
6. Return `Valid`.

**Rules applied:** [Rule 4](#rule-4-enum-requirements)

**Rationale:** The check is triggered by `field.type == "enum"`, so it is attached at the field whose type triggers it. It depends on the referenced schema, which is looked up via `ctx.schemaIndex` — that is why the context carries a `schemaIndex`. If the enum were instead checked at `NestedSchemaDefinition` scope, the same schema could be an enum for one field and a plain string for another, and the attachment would be wrong.

**Alias:** `enum_fields_valid`

---

#### `require_multiple_schemas_on_composite`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
require_multiple_schemas_on_composite(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type != "composite"`, return `Valid`.
2. If `field.schema` is not a `SchemaReferenceArray` of length ≥ 2, return `Invalid` with reason `"composite fields require at least two schema references"`.
3. Return `Valid`.

**Rules applied:** [Rule 5](#rule-5-composite-field-semantics) (cardinality half)

**Rationale:** Cardinality is a property of the field's `schema` value. It is local to the field.

**Alias:** `composites_require_multiple_schemas`

---

#### `require_composite_references_are_objects`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
require_composite_references_are_objects(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type != "composite"`, return `Valid`.
2. For each reference in `field.schema`, resolve via `ctx.schemaIndex`.
3. Determine whether the resolved schema is *effectively an object*:
   - Schema mode with `fields` non-empty → object-like
   - Type mode with `type == "object"` → object-like
   - Type mode with `type == "record"` → object-like
   - Type mode with `type == "union"` and every variant object-like → object-like
   - Otherwise → **not** object-like
4. If any reference is not object-like, return `Invalid`.
5. Return `Valid`.

**Rules applied:** [Rule 5](#rule-5-composite-field-semantics) (object-likeness half)

**Rationale:** The check is triggered by the field's `type` and inspects the field's references. It is split from `require_multiple_schemas_on_composite` because the two checks fail for different reasons and should be reported separately. Both live at `FieldDefinition` scope because both inspect the field's own `schema` value.

**Alias:** `composite_referenced_schemas_must_be_objects`

---

#### `require_multiple_schemas_on_union`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
require_multiple_schemas_on_union(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type != "union"`, return `Valid`.
2. If `field.schema` is not a `SchemaReferenceArray` of length ≥ 2, return `Invalid`.
3. Return `Valid`.

**Rules applied:** [Rule 6](#rule-6-union-field-semantics)

**Rationale:** Local to the field; needs no ancestor context.

**Alias:** `unions_require_multiple_schemas`

---

#### `require_schema_on_array`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
require_schema_on_array(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type != "array"`, return `Valid`.
2. If `field.schema` is absent or not exactly one reference (named or inline), return `Invalid`.
3. Return `Valid`.

**Rules applied:** [Rule 7](#rule-7-array-field-semantics)

**Rationale:** Local to the field.

**Alias:** `arrays_require_schema`

---

#### `require_schema_on_object`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
require_schema_on_object(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type != "object"`, return `Valid`.
2. If `field.schema` is absent, return `Invalid`.
3. If `field.schema` is a `SchemaReferenceArray` (form 2), return `Invalid` — `object` requires a single named reference.
4. If `field.schema` is an `InlineTypeDescriptor` (form 3) with `type == "object"`, return `Invalid` — `object` is never valid inline.
5. Return `Valid`.

**Rules applied:** [Rule 8](#rule-8-object-field-semantics), [Rule 20](#rule-20-schema-reference-forms-and-mutual-exclusivity)

**Rationale:** Local to the field. Splitting `require_schema_on_object` from `require_object_schema_has_fields` lets the implementation report "missing schema" and "schema has no fields" as distinct failures.

**Alias:** `objects_require_schema`

---

#### `require_object_schema_has_fields`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
require_object_schema_has_fields(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type != "object"`, return `Valid`.
2. If `field.schema` is not a named reference, return `Valid` (the sibling predicate handles it).
3. Resolve the referenced schema via `ctx.schemaIndex`.
4. If the resolved schema is not in Schema mode with `fields` populated, return `Invalid`.
5. Return `Valid`.

**Rules applied:** [Rule 8](#rule-8-object-field-semantics)

**Rationale:** Same trigger as `require_schema_on_object` — `field.type == "object"`. Kept separate because the failure reason is different. The `ctx.schemaIndex` lookup is why the context carries the index.

**Alias:** `object_referenced_schema_has_fields`

---

#### `cardinality_record_schema_zero_or_one`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
cardinality_record_schema_zero_or_one(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.type != "record"`, return `Valid`.
2. If `field.schema` is a `SchemaReferenceArray` with length ≠ 1, return `Invalid`.
3. Return `Valid`.

**Rules applied:** [Rule 9](#rule-9-record-field-semantics)

**Rationale:** The name records the cardinality explicitly (`zero_or_one`) so the rule is readable from the predicate name. Local to the field.

**Alias:** `records_allow_optional_schema`

---

#### `match_default_to_field_type`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
match_default_to_field_type(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.default` is absent, return `Valid`.
2. Determine the effective shape of `field` from `field.type` and `field.schema` (resolving through `ctx.schemaIndex` for named references).
3. If `field.default` does not conform to that shape, return `Invalid` with reason `"default does not match field type"`.
4. Return `Valid`.

**Rules applied:** [Rule 15](#rule-15-default-value-constraints)

**Rationale:** `default` is a property of the field; its correctness depends on the field's own `type` and `schema`. It is the canonical `match_*` predicate — two values (the default and the field type) must agree. Local to the field.

**Alias:** `default_value_type_match`

---

#### `exclusive_schema_reference_forms`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
exclusive_schema_reference_forms(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.schema` is absent, return `Valid`.
2. Classify `field.schema`:
   - **Form 1** (named reference): an object with `id`, no `type`.
   - **Form 2** (named reference array): an array of objects, each with `id` and no `type`.
   - **Form 3** (inline descriptor): an object with `type` (and optionally `values`), no `id`.
3. If the value does not match exactly one form, return `Invalid` with reason identifying the mixed/malformed form.
4. Return `Valid`.

**Rules applied:** [Rule 20](#rule-20-schema-reference-forms-and-mutual-exclusivity)

**Rationale:** The three forms are mutually exclusive. The check operates on the field's own `schema` value; no ancestor context is needed. Attaching at `FieldDefinition` means every field is checked exactly once.

**Alias:** `schema_reference_form_correct`

---

#### `require_valid_inline_descriptor`

**Scope:** `FieldDefinition.constraints` (applies when `field.schema` is Form 3)

**Signature:**
```text
require_valid_inline_descriptor(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.schema` is absent or not Form 3, return `Valid`.
2. If `field.schema.type` is not in `{string, number, integer, decimal, boolean, bytes, unknown, record}`, return `Invalid`.
3. If `field.schema.values` is present:
   - `field.schema.type` MUST be a scalar primitive (`string`, `number`, `integer`, `decimal`, `boolean`).
   - `field.schema.values` MUST be an array.
   - Otherwise return `Invalid`.
4. Return `Valid`.

**Rules applied:** [Rule 20](#rule-20-schema-reference-forms-and-mutual-exclusivity)

**Rationale:** The inline descriptor is a self-contained value. Validating it needs only the descriptor, not ancestor context. It is attached at `FieldDefinition` (rather than at a separate `InlineTypeDescriptor` scope) because inline descriptors are anonymous and only ever appear as a field's `schema` value — there is no other attachment point.

**Alias:** `inline_type_descriptor_valid`

---

#### `require_field_name`

**Scope:** `FieldDefinition.constraints`

**Signature:**
```text
require_field_name(field: FieldDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.name` is absent or empty, return `Invalid`.
2. Return `Valid`.

**Rules applied:** [Rule 21](#rule-21-naming-and-identifier-requirements)

**Rationale:** A purely local property of the field. Attaching here reports the failure at the field's path.

**Alias:** `field_name_required`

---

#### `unique_elements`

**Scope:** `FieldDefinition.constraints` (invoked at *data-validation* time, not schema-definition time)

**Signature:**
```text
unique_elements(field: FieldDefinition, value: unknown, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `field.unique != true`, return `Valid`.
2. Determine the scope of uniqueness from `field.type`:
   - `array` → elements of the array must be distinct.
   - `record` → values of the map must be distinct.
   - other → field values across the dataset must be distinct (delegated to the data-validation layer).
3. If the applicable collection contains duplicates, return `Invalid`.
4. Return `Valid`.

**Rules applied:** [Rule 24](#rule-24-element-uniqueness)

**Rationale:** `unique` is a flag on the field, but the *check* is a data-validation concern. It is listed here because the formal meta-schema declares a constraint entry for it, but implementations SHOULD classify it as a data-time predicate, not a schema-definition-time predicate. Attaching it at `FieldDefinition` scope keeps the flag near the field it describes.

**Alias:** `elements_must_be_unique`

---

### 2.4 SchemaReference-scoped Predicates

These run per named reference. They are a subset of the field-level checks, re-attached so that a single `SchemaReference` can be validated in isolation during incremental parsing or when references are constructed programmatically.

---

#### `require_schema_reference_id`

**Scope:** `SchemaReference.constraints`

**Signature:**
```text
require_schema_reference_id(ref: SchemaReference, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `ref.id` is absent or empty, return `Invalid`.
2. Return `Valid`.

**Rules applied:** [Rule 20](#rule-20-schema-reference-forms-and-mutual-exclusivity)

**Rationale:** A `SchemaReference` is a first-class value (it can be built and validated independently of any field). Attaching `id` presence here means a reference is always self-consistent, regardless of the field that hosts it.

**Alias:** `schema_reference_id_required`

---

#### `resolve_schema_references` (re-attached)

**Scope:** `SchemaReference.constraints`

**Signature:**
```text
resolve_schema_references(ref: SchemaReference, ctx: ValidationContext) -> Result
```

**Behaviour:** Identical to the `SchemaDefinition`-scoped version (see 2.1), but operating on a single reference. Uses `ctx.schemaIndex` for resolution.

**Rules applied:** [Rule 14](#rule-14-schema-reference-integrity)

**Rationale:** Re-attached here so that a reference can be validated without re-walking the whole document. The `SchemaDefinition`-scoped copy exists for whole-document validation; this one exists for incremental or programmatic construction.

**Alias:** `schema_reference_integrity`

---

### 2.5 IndexDefinition-scoped Predicates

These run once per index.

---

#### `require_non_empty_index_fields`

**Scope:** `IndexDefinition.constraints`

**Signature:**
```text
require_non_empty_index_fields(index: IndexDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `index.fields` is absent or empty, return `Invalid`.
2. Return `Valid`.

**Rules applied:** [Rule 11](#rule-11-index-field-references)

**Rationale:** `fields` is a property of the index. Attaching at `IndexDefinition` gives the error path `indexes.<id>.fields`.

**Alias:** `index_fields_not_empty`

---

#### `resolve_index_fields`

**Scope:** `IndexDefinition.constraints`

**Signature:**
```text
resolve_index_fields(index: IndexDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. For each entry in `index.fields`, walk the schema hierarchy (using `ctx.schemaStack` + `ctx.fieldStack` and, where an index sits on a nested schema, the parent's fields) to determine whether the path exists.
2. If any entry does not resolve, return `Invalid` with the offending path.
3. Return `Valid`.

**Rules applied:** [Rule 11](#rule-11-index-field-references)

**Rationale:** Index field names are paths into the schema tree. Resolving them requires the schema ancestry, which `ctx.schemaStack` and `ctx.fieldStack` carry. The check is per-index, so `IndexDefinition` scope is correct.

**Alias:** `index_fields_exist`

---

#### `require_spatial_index_on_geometry`

**Scope:** `IndexDefinition.constraints`

**Signature:**
```text
require_spatial_index_on_geometry(index: IndexDefinition, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `index.type != "spatial"`, return `Valid`.
2. For each entry in `index.fields`, resolve the referenced field via the schema hierarchy.
3. If any resolved field's `type` is not `geometry`, return `Invalid` with the offending path.
4. Return `Valid`.

**Rules applied:** [Rule 11](#rule-11-index-field-references)

**Rationale:** Triggered by `index.type == "spatial"`, so it belongs at `IndexDefinition` scope. Resolving field types requires the schema hierarchy, available via the context.

**Alias:** `spatial_index_on_geometry_field`

---

#### `match_index_condition_value_to_field_type`

**Scope:** `IndexDefinition.constraints` **and** `IndexCondition.constraints`

**Signature:**
```text
match_index_condition_value_to_field_type(
  condition: IndexCondition | IndexConditionGroup,
  indexedFields: string[],
  ctx: ValidationContext
) -> Result
```

**Behaviour:**
1. For each leaf `IndexCondition` (recursively, in the case of a group):
   - Resolve `condition.field` in the schema hierarchy.
   - Check that `condition.value` is compatible with the resolved field's type.
   - If incompatible, return `Invalid` with the field path, expected type, and actual value type.
2. Return `Valid`.

**Rules applied:** [Rule 12](#rule-12-index-value-type-matching)

**Rationale:** The check is triggered by an index condition. Attaching it at both `IndexDefinition` (so the whole condition tree is validated as a unit) and `IndexCondition` (so a leaf condition can be validated in isolation) mirrors the pattern used for `resolve_schema_references`. The `indexedFields` parameter is supplied by the host to constrain which fields the condition may reference.

**Alias:** `index_condition_value_type_match`

---

### 2.6 IndexCondition-scoped Predicates

---

#### `exclusive_index_condition_shapes`

**Scope:** `IndexCondition.constraints` and `IndexConditionGroup.constraints`

**Signature:**
```text
exclusive_index_condition_shapes(condition: IndexCondition | IndexConditionGroup, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. Classify the value:
   - **Leaf**: has `field`, `operator`, `value`; does not have `conditions`.
   - **Group**: has `operator`, `conditions`; does not have `field` or `value`.
2. If the value matches neither or both, return `Invalid`.
3. Return `Valid`.

**Rules applied:** [Rule 23](#rule-23-index-condition-structural-exclusivity)

**Rationale:** Structural exclusivity is a property of the condition value itself. Attaching at both `IndexCondition` and `IndexConditionGroup` ensures the check runs regardless of which variant is parsed, without needing parent context.

**Alias:** `index_condition_exclusive_type`

---

### 2.7 Constraint-scoped Predicates

---

#### `exclusive_constraint_shapes`

**Scope:** `ConstraintRule.constraints` and `ConstraintGroup.constraints`

**Signature:**
```text
exclusive_constraint_shapes(constraint: ConstraintRule | ConstraintGroup, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. Classify the value:
   - **Rule**: has `predicate`; does not have `operator` or `rules`.
   - **Group**: has `operator` and `rules`; does not have `predicate`.
2. If the value matches neither or both, return `Invalid`.
3. Return `Valid`.

**Rules applied:** [Rule 22](#rule-22-constraint-structural-integrity)

**Rationale:** A `Constraint` is the composite of `ConstraintMetadata` and a `ConstraintUnion`. The union's exclusivity is a property of the value. Attaching at both branches of the union means it is checked regardless of which branch is parsed.

**Alias:** `constraint_type_exclusive`

---

#### `require_predicate_on_constraint_rule`

**Scope:** `ConstraintRule.constraints`

**Signature:**
```text
require_predicate_on_constraint_rule(rule: ConstraintRule, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. If `rule.predicate` is absent or empty, return `Invalid`.
2. Return `Valid`.

**Rules applied:** [Rule 22](#rule-22-constraint-structural-integrity)

**Rationale:** Local to `ConstraintRule`; the value cannot exist without a predicate. Attaching at the rule scope gives the path `constraints.<id>.predicate`.

**Alias:** `constraint_rule_requires_predicate`

---

#### `resolve_constraint_fields`

**Scope:** `ConstraintRule.constraints`

**Signature:**
```text
resolve_constraint_fields(rule: ConstraintRule, ctx: ValidationContext) -> Result
```

**Behaviour:**
1. For each path in `rule.fields`, walk the schema hierarchy to determine whether the path exists.
2. If any path does not resolve, return `Invalid` with the offending path.
3. Return `Valid`.

**Rules applied:** [Rule 13](#rule-13-constraint-field-references)

**Rationale:** Constraint field paths are resolved against the schema in which the constraint is declared. Attaching at `ConstraintRule` scope means each rule is self-checking. The context supplies the schema ancestry.

**Alias:** `constraint_fields_exist`

---

## Part III — Semantic Rules

The rules below are the normative source of truth. Each rule names the predicates that enforce it. Examples are preserved from the original specification.

---

### Rule 1 — Global Field ID Uniqueness

All `FieldId` keys MUST be unique within a `Schema`, including across all nested schemas in the hierarchy.

**Predicate:** [`unique_field_ids`](#unique_field_ids)

**Example:**
```json
{
  "name": "UserSchema",
  "version": "1.0.0",
  "fields": {
    "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": {
      "name": "email",
      "type": "string"
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": {
      "name": "address",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f": {
          "name": "street",
          "type": "string"
        }
        // ❌ Cannot reuse "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f" here
      }
    }
  }
}
```

---

### Rule 2 — Nested Schema Mode Exclusivity

A `NestedSchema` MUST use exactly one mode:

- **Schema mode**: `BaseSchema` properties are populated (Fields, Indexes, Constraints, Metadata). `FieldProperties` MUST be zero/empty.
- **Type mode**: `FieldProperties` are populated (Type, Schema). `BaseSchema` collections (Fields, Indexes, Constraints) MUST be empty. Type mode describes secondary type information — the kind of thing contained within or referenced by a field. `object` is **never** a valid Type mode type.
- **Enum mode** (special case): Type is set to `enum`, and `Values` is populated. This is a variant of Type mode.

A nested schema with both modes populated is invalid.

**Predicate:** [`exclusive_nested_schema_modes`](#exclusive_nested_schema_modes)

**Schema Mode Example:**
```json
{
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": {
      "name": "address",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": {
          "name": "street",
          "type": "string"
        },
        "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": {
          "name": "city",
          "type": "string"
        }
      }
    }
  }
}
```

**Type Mode Example:**
```json
{
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": {
      "name": "email_type",
      "type": "string"
    }
  }
}
```

**Enum Mode Example:**
```json
{
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "status_values",
      "type": "string",
      "values": ["active", "inactive", "pending"]
    }
  }
}
```

**❌ Invalid Example (Both Modes):**
```json
{
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": {
      "name": "invalid",
      "type": "string",              // Type mode
      "fields": {                    // Schema mode
        "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": {
          "name": "something",
          "type": "string"
        }
      }
    }
  }
}
```

---

### Rule 3 — Primitive Schema References

Primitive types (`string`, `number`, `integer`, `decimal`, `boolean`, `bytes`, `geometry`, `unknown`) MUST NOT have a `Schema` reference.

- `number`: IEEE 754 double-precision float.
- `integer`: whole number, no fractional component.
- `decimal`: arbitrary-precision decimal, distinct from `number` and `integer`. Use where exact representation matters (e.g. monetary values, scientific measurements).
- `bytes`: raw binary payload. No element type or schema reference applies. See Rule 19.
- `geometry`: array of numerical tuples. See Rule 10.
- `unknown`: no structural constraint. See Rule 17.

**Note:** `enum` is **not** a primitive type.

**Predicate:** [`prohibit_schema_on_primitives`](#prohibit_schema_on_primitives)

**✅ Valid:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": {
      "name": "username",
      "type": "string"
    }
  }
}
```

**Valid Data:**
```json
{ "username": "john_doe" }
```

**❌ Invalid:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": {
      "name": "username",
      "type": "string",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f"}
    }
  }
}
```

---

### Rule 4 — Enum Requirements

An `enum` field MUST have a `Schema` reference. The referenced schema MUST declare a type that is numerical (`number`, `integer`, `decimal`) or `string`, and MUST have a populated `Values` entry. Only enum-type schemas MAY have `Values` populated.

**Predicate:** [`require_valid_enum_reference`](#require_valid_enum_reference)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": {
      "name": "status",
      "type": "enum",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": {
      "name": "status_enum",
      "type": "string",
      "values": ["active", "inactive", "suspended"]
    }
  }
}
```

**Valid Data:** `{ "status": "active" }`
**Invalid Data:** `{ "status": "deleted" }`

---

### Rule 5 — Composite Field Semantics

A `composite` field MUST reference multiple schemas (≥ 2). Data MUST match ALL referenced schemas (logical AND). Each referenced schema MUST effectively represent an object type:

- Schema mode with `Fields` defined, OR
- Type mode with `Object`, OR
- Type mode with `Record`, OR
- Type mode with `Union` where all variants are themselves effectively objects.

The rationale: composition only makes semantic sense when merging object structures.

**Predicates:** [`require_multiple_schemas_on_composite`](#require_multiple_schemas_on_composite), [`require_composite_references_are_objects`](#require_composite_references_are_objects)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": {
      "name": "timestamped_entity",
      "type": "composite",
      "schema": [
        {"id": "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f"},
        {"id": "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f"}
      ]
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": {
      "name": "entity",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": { "name": "id", "type": "string" }
      }
    },
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "timestamps",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": { "name": "created_at", "type": "string" },
        "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": { "name": "updated_at", "type": "string" }
      }
    }
  }
}
```

**Valid Data:**
```json
{
  "timestamped_entity": {
    "id": "user_123",
    "created_at": "2024-01-15T10:30:00Z",
    "updated_at": "2024-01-15T14:45:00Z"
  }
}
```

**Invalid Data (missing required field):**
```json
{
  "timestamped_entity": {
    "id": "user_123",
    "created_at": "2024-01-15T10:30:00Z"
  }
}
```

---

### Rule 6 — Union Field Semantics

A `union` field MUST reference multiple schemas (≥ 2). Data MUST match ONE of the referenced schemas (logical OR). Referenced schemas MAY be in either Schema mode or Type mode.

**Predicate:** [`require_multiple_schemas_on_union`](#require_multiple_schemas_on_union)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": {
      "name": "flexible_value",
      "type": "union",
      "schema": [
        {"id": "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f"},
        {"id": "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f"},
        {"id": "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f"}
      ]
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f": { "name": "string_type", "type": "string" },
    "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": {
      "name": "string_array", "type": "array",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f"}
    },
    "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": {
      "name": "string_record", "type": "record",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f"}
    }
  }
}
```

Valid data: `"hello"`, `["tag1", "tag2"]`, or `{"key1": "value1"}`.
Invalid data: `42`.

---

### Rule 7 — Array Field Semantics

An `array` field MUST reference a single schema that defines the element type. All elements MUST conform to the referenced schema. Referenced schema MAY be in either Schema mode or Type mode.

**Predicate:** [`require_schema_on_array`](#require_schema_on_array)

**Type Mode Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": {
      "name": "tags", "type": "array",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": { "name": "tag_type", "type": "string" }
  }
}
```

**Schema Mode Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "addresses", "type": "array",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": {
      "name": "address",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": { "name": "street", "type": "string" },
        "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": { "name": "city", "type": "string" }
      }
    }
  }
}
```

---

### Rule 8 — Object Field Semantics

An `object` field represents a typed map with string keys. It MUST reference a schema that has `Fields` defined (Schema mode). Values MUST match the field definitions from the referenced schema. Field optionality is determined by the `Required` property.

**Predicates:** [`require_schema_on_object`](#require_schema_on_object), [`require_object_schema_has_fields`](#require_object_schema_has_fields)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": {
      "name": "contact_info", "type": "object",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": {
      "name": "contact",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": {
          "name": "email", "type": "string", "required": true
        },
        "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": {
          "name": "phone", "type": "string", "required": false
        }
      }
    }
  }
}
```

Valid: all required present, optional omitted.
Invalid: required missing.

---

### Rule 9 — Record Field Semantics

A `record` field is an untyped map (`map[string]any`) without a schema reference, or a typed map (`map[string]Shape`) with one. The referenced schema MAY be in Schema mode or Type mode. It MUST reference exactly zero or one schema.

**Predicate:** [`cardinality_record_schema_zero_or_one`](#cardinality_record_schema_zero_or_one)

**Type Mode Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "metadata", "type": "record",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": { "name": "string_value", "type": "string" }
  }
}
```

**Schema Mode Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": {
      "name": "address_book", "type": "record",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": {
      "name": "address",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": { "name": "street", "type": "string" },
        "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f": { "name": "city", "type": "string" }
      }
    }
  }
}
```

**Untyped Record Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": { "name": "flexible_data", "type": "record" }
  }
}
```

---

### Rule 10 — Geometry Field Semantics

A `geometry` field represents an array of numerical tuples: `Array<Array<number>>`. Inner arrays contain numerical values. `number` includes `number`, `integer`, or `decimal`.

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": { "name": "polygon", "type": "geometry" }
  }
}
```

**Valid Data:**
```json
{
  "polygon": [[0.0, 0.0], [10.5, 0.0], [10.5, 10.5], [0.0, 10.5], [0.0, 0.0]]
}
```

*(No predicate: the shape is structural.)*

---

### Rule 11 — Index Field References

Indexes MAY only reference existing paths within the schema. Index field lists MUST be non-empty. Spatial indexes MAY only reference fields of type `geometry`.

**Predicates:** [`require_non_empty_index_fields`](#require_non_empty_index_fields), [`resolve_index_fields`](#resolve_index_fields), [`require_spatial_index_on_geometry`](#require_spatial_index_on_geometry)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": { "name": "email", "type": "string" },
    "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": { "name": "location", "type": "geometry" }
  },
  "indexes": {
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "email_idx", "type": "unique", "fields": ["email"]
    },
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": {
      "name": "location_idx", "type": "spatial", "fields": ["location"]
    }
  }
}
```

---

### Rule 12 — Index Value Type Matching

Index condition values MUST match the type of the field being indexed.

**Predicate:** [`match_index_condition_value_to_field_type`](#match_index_condition_value_to_field_type)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": { "name": "age", "type": "integer" }
  },
  "indexes": {
    "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": {
      "name": "adult_idx", "type": "normal", "fields": ["age"],
      "condition": { "field": "age", "operator": "gte", "value": 18 }
    }
  }
}
```

**❌ Invalid (Type Mismatch):** `{ "field": "age", "operator": "gte", "value": "18" }`

---

### Rule 13 — Constraint Field References

Constraints reference fields by path notation and MUST reference existing fields.

**Path notation:** Concatenation of field names, e.g. `user.address.street`.

**Predicate:** [`resolve_constraint_fields`](#resolve_constraint_fields)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": {
      "name": "user", "type": "object",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f": {
      "name": "user_schema",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": { "name": "email", "type": "string" }
      }
    }
  },
  "constraints": {
    "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": {
      "name": "valid_email", "predicate": "email_format", "fields": ["user.email"]
    }
  }
}
```

---

### Rule 14 — Schema Reference Integrity

All schema references MUST resolve to existing schemas in the schema hierarchy.

**Predicate:** [`resolve_schema_references`](#resolve_schema_references)

**✅ Valid:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": {
      "name": "profile", "type": "object",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": { "name": "profile_schema", "fields": {} }
  }
}
```

**❌ Invalid (Dangling Reference):**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "profile", "type": "object",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-nonexistent"}
    }
  }
}
```

---

### Rule 15 — Default Value Constraints

Default values MUST match the field's declared type.

**Predicate:** [`match_default_to_field_type`](#match_default_to_field_type)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": {
      "name": "status", "type": "string", "default": "active"
    },
    "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": {
      "name": "count", "type": "integer", "default": 0
    },
    "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": {
      "name": "tags", "type": "array",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f"},
      "default": []
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": { "name": "string_type", "type": "string" }
  }
}
```

---

### Rule 16 — Circular References

Schemas MAY reference themselves directly or transitively. Depth validation is a runtime concern, not a schema-definition concern.

*(No predicate: circular references are permitted.)*

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f": {
      "name": "student", "type": "object",
      "schema": {"id": "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f"}
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": {
      "name": "person",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": { "name": "name", "type": "string" },
        "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": {
          "name": "emergency_contact", "type": "object",
          "schema": {"id": "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f"}
        }
      }
    }
  }
}
```

---

### Rule 17 — Unknown Field Type

`FieldTypeUnknown` is an escape hatch with no structural rules. Validation is handled exclusively through user-defined constraints.

*(No predicate: `unknown` is intentionally unconstrained.)*

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": { "name": "custom_data", "type": "unknown" }
  },
  "constraints": {
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "custom_validator", "predicate": "validate_custom",
      "fields": ["custom_data"]
    }
  }
}
```

---

### Rule 18 — Constraint Specificity and Override

Constraints follow a specificity hierarchy. Constraint names determine override behaviour.

**Specificity hierarchy (lowest to highest):**
1. **Nested Schema Constraints** — defined in the nested schema itself
2. **Schema Reference Constraints** — defined in the `SchemaReference`
3. **Top-Level Field Constraints** — defined at the top-level schema

**Override Rule:** When constraints share the same `name` across specificity levels, the more specific constraint completely replaces the less specific one.

*(No predicate: this is a resolution rule, not a validation rule.)*

**Example — Overriding:**
```json
{
  "name": "UserSchema",
  "version": "1.0.0",
  "fields": {
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": {
      "name": "email", "type": "object",
      "schema": {
        "id": "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f",
        "constraints": {
          "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": {
            "name": "email_validation", "predicate": "email_strict",
            "fields": ["address"],
            "parameters": { "require_company_domain": true }
          }
        }
      }
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": {
      "name": "email_contact",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": { "name": "address", "type": "string" },
        "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f": { "name": "verified", "type": "boolean" }
      },
      "constraints": {
        "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": {
          "name": "email_validation", "predicate": "email_format", "fields": ["address"]
        },
        "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": {
          "name": "verified_check", "predicate": "is_true", "fields": ["verified"]
        }
      }
    }
  },
  "constraints": {
    "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": {
      "name": "email_validation", "predicate": "email_relaxed",
      "fields": ["email.address"],
      "parameters": { "allow_subaddressing": true }
    }
  }
}
```

**Effective constraints:**
1. Top-level `email_validation` (`email_relaxed`) — **applied**
2. Schema reference `email_validation` (`email_strict`) — ignored (overridden)
3. Nested schema `email_validation` (`email_format`) — ignored (overridden)
4. Nested schema `verified_check` — **applied** (no conflict)

**Another Example — No Overrides:**
```json
{
  "name": "ProductSchema",
  "version": "1.0.0",
  "fields": {
    "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": {
      "name": "price", "type": "object",
      "schema": {
        "id": "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f",
        "constraints": {
          "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": {
            "name": "positive_amount", "predicate": "greater_than",
            "fields": ["amount"], "parameters": {"min": 0}
          }
        }
      }
    }
  },
  "schemas": {
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "money",
      "fields": {
        "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": { "name": "amount", "type": "decimal" },
        "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": { "name": "currency", "type": "string" }
      },
      "constraints": {
        "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": {
          "name": "valid_currency", "predicate": "in_set",
          "fields": ["currency"], "parameters": {"values": ["KES", "USD", "EUR"]}
        }
      }
    }
  }
}
```

---

### Rule 19 — Bytes Field Semantics

A `bytes` field represents a raw binary payload. It is a primitive type and MUST NOT have a `Schema` reference. It has no element type, length constraint, or encoding assumption at the schema level.

**Predicate:** [`prohibit_schema_on_primitives`](#prohibit_schema_on_primitives)

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": { "name": "avatar", "type": "bytes" }
  }
}
```

**❌ Invalid (schema reference on bytes):**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": {
      "name": "avatar", "type": "bytes",
      "schema": { "id": "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f" }
    }
  }
}
```

---

### Rule 20 — Schema Reference Forms and Mutual Exclusivity

A field's `schema` property MUST take exactly one of three forms. The forms are mutually exclusive.

**Predicates:** [`exclusive_schema_reference_forms`](#exclusive_schema_reference_forms), [`require_schema_reference_id`](#require_schema_reference_id), [`require_valid_inline_descriptor`](#require_valid_inline_descriptor)

#### Form 1 — Named Reference
```json
{ "id": "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f" }
```
Used for `array`, `record`, `object`, `enum`.

#### Form 2 — Named Reference Array
```json
[
  { "id": "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f" },
  { "id": "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f" }
]
```
Used exclusively for `union` and `composite`.

#### Form 3 — Inline Type Descriptor
```json
{ "type": "string" }
{ "type": "string", "values": ["Nairobi", "Mombasa", "Kisumu"] }
```
Used for self-contained, single-use types.

**Valid inline types:** `string`, `number`, `integer`, `decimal`, `boolean`, `bytes`, `unknown`, `record`. Structural types (`array`, `object`, `enum`, `union`, `composite`, `geometry`) are **never** valid inline.

**`values` is only valid** alongside a scalar primitive inline type. **Inline schemas are not valid** for `object` fields. **Inline schemas are not valid** as standalone entries in the top-level `schemas` map.

**✅ Valid — named reference:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": {
      "name": "addresses", "type": "array",
      "schema": { "id": "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f" }
    }
  }
}
```

**✅ Valid — named reference array (union):**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f": {
      "name": "value", "type": "union",
      "schema": [
        { "id": "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f" },
        { "id": "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f" }
      ]
    }
  }
}
```

**✅ Valid — inline element type:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-8a9b0c1d2e3f": {
      "name": "tags", "type": "array", "schema": { "type": "string" }
    }
  }
}
```

**✅ Valid — inline enum:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-9a0b1c2d3e4f": {
      "name": "city", "type": "enum",
      "schema": { "type": "string", "values": ["Nairobi", "Mombasa", "Kisumu"] }
    }
  }
}
```

**✅ Valid — inline with constraint augmentation:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-0a1b2c3d4e5f": {
      "name": "tags", "type": "array",
      "schema": {
        "type": "string",
        "constraints": {
          "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": {
            "name": "non_empty", "predicate": "min_length",
            "fields": [], "parameters": { "min": 1 }
          }
        }
      }
    }
  }
}
```

**❌ Invalid — mixed inline and named ref:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": {
      "name": "value", "type": "union",
      "schema": [
        { "type": "string" },
        { "id": "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f" }
      ]
    }
  }
}
```

**❌ Invalid — `id` and `type` together:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-4a5b6c7d8e9f": {
      "name": "tags", "type": "array",
      "schema": { "id": "01934d8a-7c24-7b3e-9f12-5a6b7c8d9e0f", "type": "string" }
    }
  }
}
```

**❌ Invalid — inline used for object:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-6a7b8c9d0e1f": {
      "name": "contact", "type": "object", "schema": { "type": "object" }
    }
  }
}
```

**❌ Invalid — structural type inline:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-7a8b9c0d1e2f": {
      "name": "nested", "type": "array", "schema": { "type": "array" }
    }
  }
}
```

---

### Rule 21 — Naming and Identifier Requirements

Every named construct MUST carry a non-empty name, and every field identifier MUST be a valid UUIDv7.

**Predicates:** [`require_field_name`](#require_field_name), [`require_schema_name`](#require_schema_name), [`require_uuidv7_field_ids`](#require_uuidv7_field_ids)

**❌ Invalid (missing field name):**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": { "type": "string" }
  }
}
```

**❌ Invalid (missing schema name):** `{ "version": "1.0.0" }`

**❌ Invalid (non-UUIDv7 field ID):**
```json
{
  "fields": {
    "not-a-uuid": { "name": "email", "type": "string" }
  }
}
```

---

### Rule 22 — Constraint Structural Integrity

A `Constraint` MUST be exactly one of `ConstraintRule` or `ConstraintGroup` — never both, never neither. A `ConstraintRule` MUST carry a non-empty `predicate` string.

**Predicates:** [`exclusive_constraint_shapes`](#exclusive_constraint_shapes), [`require_predicate_on_constraint_rule`](#require_predicate_on_constraint_rule)

**❌ Invalid (missing predicate):**
```json
{
  "constraints": {
    "01934d8a-7c24-7b3e-9f12-1a2b3c4d5e6f": {
      "name": "broken", "fields": ["email"]
    }
  }
}
```

**❌ Invalid (mixed rule and group):**
```json
{
  "constraints": {
    "01934d8a-7c24-7b3e-9f12-2a3b4c5d6e7f": {
      "name": "mixed", "predicate": "email_format",
      "operator": "and", "rules": []
    }
  }
}
```

---

### Rule 23 — Index Condition Structural Exclusivity

An `IndexCondition` MUST be exactly one of a leaf `IndexCondition` or an `IndexConditionGroup` — never a mixture.

**Predicate:** [`exclusive_index_condition_shapes`](#exclusive_index_condition_shapes)

**❌ Invalid (mixed condition and group):**
```json
{
  "condition": {
    "field": "age", "operator": "gte", "value": 18,
    "conditions": [], "operator": "and"
  }
}
```

---

### Rule 24 — Element Uniqueness

When a field is marked `unique: true`, its values MUST be distinct. The precise scope of uniqueness (array elements, record values, or field values across the dataset) is determined by the field type and is validated at runtime.

**Predicate:** [`unique_elements`](#unique_elements) *(data-validation, not schema-definition)*

**Example:**
```json
{
  "fields": {
    "01934d8a-7c24-7b3e-9f12-3a4b5c6d7e8f": {
      "name": "tags", "type": "array", "unique": true,
      "schema": { "type": "string" }
    }
  }
}
```

**Valid Data:** `{ "tags": ["red", "green", "blue"] }`
**Invalid Data:** `{ "tags": ["red", "green", "red"] }`

---

## Part IV — Type System

Each type lists the rules that constrain it. Predicates are shown only by their canonical name; full specs are in Part II.

### 4.1 Enumerations

```ts
type FieldType =
  | "unknown" | "string" | "number" | "integer" | "decimal"
  | "boolean" | "array" | "enum" | "object" | "record"
  | "union" | "composite" | "geometry" | "bytes";

type InlineTypeKind =
  | "string" | "number" | "integer" | "decimal"
  | "boolean" | "bytes" | "unknown" | "record";

type ComparisonOperator =
  | "eq" | "neq" | "lt" | "lte" | "gt" | "gte"
  | "in" | "nin" | "contains" | "ncontains"
  | "exists" | "nexists";

type IndexType = "normal" | "unique" | "primary" | "spatial" | "fulltext";

type LogicalOperatorEnum = "and" | "or" | "not" | "nor" | "xor" | "nand" | "xnor";

type IndexOrder = "asc" | "desc";
```

**Semantic notes:**
- `number`: IEEE 754 double-precision float.
- `integer`: whole number, no fractional component.
- `decimal`: arbitrary-precision decimal, distinct from `number` and `integer`.
- `bytes`: raw binary payload (Rule 19).
- `geometry`: array of numerical tuples (Rule 10).
- `unknown`: no structural constraint (Rule 17).
- `enum` is **not** a primitive type (Rule 4).
- Structural types are **never** valid inline (Rule 20).

### 4.2 Primitive Aliases

```ts
type String = string;
type Unknown = unknown;
```

### 4.3 Field Types

```ts
interface FieldDefinition {
  default?: unknown;
  deprecated?: boolean;
  description?: string;
  metadata?: unknown;
  name: string;
  nullable?: boolean;
  required?: boolean;
  schema?: SchemaReference | SchemaReferenceArray | InlineTypeDescriptor;
  type: FieldType;
  unique?: boolean;
}
```

**Predicates attached:**

| Predicate | Trigger | Rule |
|-----------|---------|------|
| `prohibit_schema_on_primitives` | `type` is primitive | 3, 19 |
| `require_valid_enum_reference` | `type == "enum"` | 4 |
| `require_multiple_schemas_on_composite` | `type == "composite"` | 5 |
| `require_composite_references_are_objects` | `type == "composite"` | 5 |
| `require_multiple_schemas_on_union` | `type == "union"` | 6 |
| `require_schema_on_array` | `type == "array"` | 7 |
| `require_schema_on_object` | `type == "object"` | 8, 20 |
| `require_object_schema_has_fields` | `type == "object"` | 8 |
| `cardinality_record_schema_zero_or_one` | `type == "record"` | 9 |
| `match_default_to_field_type` | `default` present | 15 |
| `exclusive_schema_reference_forms` | `schema` present | 20 |
| `require_valid_inline_descriptor` | `schema` is Form 3 | 20 |
| `require_field_name` | always | 21 |
| `unique_elements` | `unique == true` (data-time) | 24 |

```ts
interface SchemaReference {
  constraints?: Record<string, Constraint>;
  id: string;
  indexes?: Record<string, IndexDefinition>;
}

type SchemaReferenceArray = SchemaReference[];

interface InlineTypeDescriptor {
  type: InlineTypeKind;
  values?: Unknown[];
}
```

**Predicates attached to `SchemaReference`:**

| Predicate | Rule |
|-----------|------|
| `require_schema_reference_id` | 20 |
| `resolve_schema_references` | 14 |

### 4.4 Constraint Types

```ts
interface ConstraintMetadata {
  description?: string;
  name: string;
}

interface ConstraintRule {
  fields?: String[];
  parameters?: unknown;
  predicate: string;
}

interface ConstraintGroup {
  operator: LogicalOperatorEnum;
  rules: ConstraintUnion[];
}

type ConstraintUnion = ConstraintRule | ConstraintGroup;

type Constraint = ConstraintMetadata & ConstraintUnion;
```

**Predicates attached:**

| Scope | Predicate | Rule |
|-------|-----------|------|
| `ConstraintRule` | `exclusive_constraint_shapes` | 22 |
| `ConstraintRule` | `require_predicate_on_constraint_rule` | 22 |
| `ConstraintRule` | `resolve_constraint_fields` | 13 |
| `ConstraintGroup` | `exclusive_constraint_shapes` | 22 |

### 4.5 Index Types

```ts
interface IndexCondition {
  field: string;
  operator: ComparisonOperator;
  value: unknown;
}

interface IndexConditionGroup {
  conditions: IndexConditionUnion[];
  operator: LogicalOperatorEnum;
}

type IndexConditionUnion = IndexCondition | IndexConditionGroup;

interface IndexDefinition {
  condition?: IndexCondition | IndexConditionGroup;
  description?: string;
  fields: String[];
  name: string;
  order?: IndexOrder;
  type: IndexType;
  unique?: boolean;
}
```

**Predicates attached:**

| Scope | Predicate | Rule |
|-------|-----------|------|
| `IndexDefinition` | `require_non_empty_index_fields` | 11 |
| `IndexDefinition` | `resolve_index_fields` | 11 |
| `IndexDefinition` | `require_spatial_index_on_geometry` | 11 |
| `IndexDefinition` | `match_index_condition_value_to_field_type` | 12 |
| `IndexCondition` | `exclusive_index_condition_shapes` | 23 |
| `IndexCondition` | `match_index_condition_value_to_field_type` | 12 |
| `IndexConditionGroup` | `exclusive_index_condition_shapes` | 23 |

### 4.6 Schema Types

```ts
interface NestedSchemaDefinition {
  concrete?: boolean;
  constraints?: Record<string, Constraint>;
  default?: unknown;
  description?: string;
  fields?: Record<string, FieldDefinition>;
  indexes?: Record<string, IndexDefinition>;
  metadata?: unknown;
  name: string;
  schema?: SchemaReference | SchemaReferenceArray | InlineTypeDescriptor;
  type?: FieldType;
  values?: Unknown[];
}

interface SchemaDefinition {
  constraints?: Record<string, Constraint>;
  description?: string;
  fields?: Record<string, FieldDefinition>;
  indexes?: Record<string, IndexDefinition>;
  metadata?: unknown;
  name: string;
  schemas?: Record<string, NestedSchemaDefinition>;
  version: string;
}
```

**Predicates attached:**

| Scope | Predicate | Rule |
|-------|-----------|------|
| `SchemaDefinition` | `unique_field_ids` | 1 |
| `SchemaDefinition` | `resolve_schema_references` | 14 |
| `SchemaDefinition` | `require_schema_name` | 21 |
| `SchemaDefinition` | `require_uuidv7_field_ids` | 21 |
| `NestedSchemaDefinition` | `exclusive_nested_schema_modes` | 2 |
| `NestedSchemaDefinition` | `require_schema_name` | 21 |

---

## Part V — Constraint Catalogue

This catalogue maps **canonical predicate names** to their scope, the rules they enforce, and the alias used in the current meta-schema. The alias column exists for backward compatibility; new implementations SHOULD use the canonical name in both `Constraint.name` and `ConstraintRule.predicate`.

| Canonical predicate | Scope | Rule(s) | Legacy alias (`Constraint.name`) |
|---------------------|-------|---------|----------------------------------|
| `unique_field_ids` | SchemaDefinition | 1 | `global_field_id_uniqueness` |
| `exclusive_nested_schema_modes` | NestedSchemaDefinition | 2 | `nested_schema_mode_exclusive` |
| `prohibit_schema_on_primitives` | FieldDefinition | 3, 19 | `primitives_no_schema` |
| `require_valid_enum_reference` | FieldDefinition | 4 | `enum_fields_valid` |
| `require_multiple_schemas_on_composite` | FieldDefinition | 5 | `composites_require_multiple_schemas` |
| `require_composite_references_are_objects` | FieldDefinition | 5 | `composite_referenced_schemas_must_be_objects` |
| `require_multiple_schemas_on_union` | FieldDefinition | 6 | `unions_require_multiple_schemas` |
| `require_schema_on_array` | FieldDefinition | 7 | `arrays_require_schema` |
| `require_schema_on_object` | FieldDefinition | 8 | `objects_require_schema` |
| `require_object_schema_has_fields` | FieldDefinition | 8 | `object_referenced_schema_has_fields` |
| `cardinality_record_schema_zero_or_one` | FieldDefinition | 9 | `records_allow_optional_schema` |
| `require_non_empty_index_fields` | IndexDefinition | 11 | `index_fields_not_empty` |
| `resolve_index_fields` | IndexDefinition | 11 | `index_fields_exist` |
| `require_spatial_index_on_geometry` | IndexDefinition | 11 | `spatial_index_on_geometry_field` |
| `match_index_condition_value_to_field_type` | IndexDefinition, IndexCondition | 12 | `index_condition_value_type_match` |
| `resolve_constraint_fields` | ConstraintRule | 13 | `constraint_fields_exist` |
| `resolve_schema_references` | SchemaDefinition, SchemaReference | 14 | `schema_reference_integrity` |
| `match_default_to_field_type` | FieldDefinition | 15 | `default_value_type_match` |
| `exclusive_schema_reference_forms` | FieldDefinition | 20 | `schema_reference_form_correct` |
| `require_schema_reference_id` | SchemaReference | 20 | `schema_reference_id_required` |
| `require_valid_inline_descriptor` | FieldDefinition | 20 | `inline_type_descriptor_valid` |
| `require_field_name` | FieldDefinition | 21 | `field_name_required` |
| `require_schema_name` | SchemaDefinition, NestedSchemaDefinition | 21 | `schema_name_required` |
| `require_uuidv7_field_ids` | SchemaDefinition | 21 | `field_id_must_be_uuidv7` |
| `exclusive_constraint_shapes` | ConstraintRule, ConstraintGroup | 22 | `constraint_type_exclusive` |
| `require_predicate_on_constraint_rule` | ConstraintRule | 22 | `constraint_rule_requires_predicate` |
| `exclusive_index_condition_shapes` | IndexCondition, IndexConditionGroup | 23 | `index_condition_exclusive_type` |
| `unique_elements` | FieldDefinition (data-time) | 24 | `elements_must_be_unique` |

### Legacy → Canonical Predicate Mapping

For implementations migrating from the previous predicate names, the following substitutions apply. New code SHOULD use the canonical names.

| Legacy predicate | Canonical predicate |
|------------------|---------------------|
| `global_field_id_uniqueness` | `unique_field_ids` |
| `nested_schema_exclusive_mode` | `exclusive_nested_schema_modes` |
| `primitives_prohibit_schema` | `prohibit_schema_on_primitives` |
| `enum_fields_valid` | `require_valid_enum_reference` |
| `composite_requires_multiple_schemas` | `require_multiple_schemas_on_composite` |
| `composite_referenced_schemas_must_be_objects` | `require_composite_references_are_objects` |
| `union_requires_multiple_schemas` | `require_multiple_schemas_on_union` |
| `collection_requires_schema` | `require_schema_on_array` |
| `object_requires_schema` | `require_schema_on_object` |
| `object_referenced_schema_has_fields` | `require_object_schema_has_fields` |
| `record_schema_cardinality` | `cardinality_record_schema_zero_or_one` |
| `index_fields_not_empty` | `require_non_empty_index_fields` |
| `index_fields_reference_valid` | `resolve_index_fields` |
| `spatial_index_on_geometry_field` | `require_spatial_index_on_geometry` |
| `index_condition_value_matches_field_type` | `match_index_condition_value_to_field_type` |
| `constraint_fields_exist` | `resolve_constraint_fields` |
| `schema_reference_exists` | `resolve_schema_references` |
| `default_matches_type` | `match_default_to_field_type` |
| `schema_reference_form_correct` | `exclusive_schema_reference_forms` |
| `schema_reference_id_required` | `require_schema_reference_id` |
| `inline_type_descriptor_valid` | `require_valid_inline_descriptor` |
| `field_name_required` | `require_field_name` |
| `schema_name_required` | `require_schema_name` |
| `field_id_must_be_uuidv7` | `require_uuidv7_field_ids` |
| `constraint_type_exclusive` | `exclusive_constraint_shapes` |
| `constraint_rule_requires_predicate` | `require_predicate_on_constraint_rule` |
| `index_condition_type_exclusive` | `exclusive_index_condition_shapes` |
| `elements_must_be_unique` | `unique_elements` |

---

## Part VI — Formal Meta-Schema

The meta-schema below uses the **canonical predicate names** in the `predicate` field of each `ConstraintRule`. The `name` field retains the legacy constraint identifier for backward compatibility. Structural content, UUIDs, and constraint placement are unchanged from the original meta-schema.

```json
{
  "version": "1.0.0",
  "name": "SchemaDefinition",
  "description": "Meta-schema defining the structure of schema definitions",
  "fields": {
    "019d7775-6565-722f-9a5a-2810f537a61c": {
      "name": "constraints",
      "type": "record",
      "schema": { "id": "019d7775-6565-7ab6-9c65-ab60632aeca8" }
    },
    "019d7775-6565-73d6-a7be-130b3c1e93c8": {
      "name": "indexes",
      "type": "record",
      "schema": { "id": "019d7775-6565-74f6-9c72-9e35d3d16b0a" }
    },
    "019d7775-6565-74ed-8a52-12027f3c577d": {
      "name": "metadata",
      "type": "record"
    },
    "019d7775-6565-7545-9e25-fc471f57bcfb": {
      "name": "description",
      "type": "string"
    },
    "019d7775-6565-7755-904d-2d0cdf0e1b86": {
      "name": "fields",
      "type": "record",
      "schema": { "id": "019d7775-6565-7f15-b0f4-27a4f40cbf5c" }
    },
    "019d7775-6565-7bdc-a9d4-776b1f163346": {
      "name": "version",
      "required": true,
      "type": "string"
    },
    "019d7775-6565-7c1f-a6f7-aeb5c4eb35e4": {
      "name": "name",
      "required": true,
      "type": "string"
    },
    "019d7775-6565-7fe8-86f6-57a8a305a314": {
      "name": "schemas",
      "type": "record",
      "schema": { "id": "019d7775-6565-7db3-9bb0-be9fc50550bd" }
    }
  },
  "constraints": {
    "019d7775-6563-7554-bfae-d6ad7774d5ac": {
      "name": "nested_schema_mode_exclusive",
      "predicate": "exclusive_nested_schema_modes"
    },
    "019d7775-6563-7f89-8368-395733efec86": {
      "name": "schema_name_required",
      "predicate": "require_schema_name"
    },
    "019d7775-6564-7565-b53c-49667d23c237": {
      "name": "global_field_id_uniqueness",
      "predicate": "unique_field_ids"
    },
    "019d7775-6564-7a5d-bb7e-d2e9e804123f": {
      "name": "schema_reference_integrity",
      "predicate": "resolve_schema_references"
    },
    "019f2c2f-49ac-7c51-82a6-df53d00ee9cd": {
      "name": "field_id_must_be_uuidv7",
      "predicate": "require_uuidv7_field_ids"
    }
  },
  "schemas": {
    "019d7775-6565-703f-95cf-e7511d33c91b": {
      "name": "ConstraintRule",
      "fields": {
        "019d7775-6568-7221-a4de-7e82d6c9f6bc": { "name": "parameters", "type": "unknown" },
        "019d7775-6568-7ad6-9e45-7fdbdef3fc7e": { "name": "predicate", "required": true, "type": "string" },
        "019d7775-6568-7d8b-a230-328fe5d352e8": {
          "name": "fields", "type": "array",
          "schema": { "id": "019d7775-6566-7a63-9e10-5d11c8eb607c" }
        }
      },
      "constraints": {
        "019d7775-6563-7028-b96f-bc6e0abefc15": {
          "name": "constraint_type_exclusive",
          "predicate": "exclusive_constraint_shapes"
        },
        "019d7775-6563-752b-bf9d-bf8936472250": {
          "name": "constraint_rule_requires_predicate",
          "predicate": "require_predicate_on_constraint_rule"
        },
        "019d7775-6564-7fc2-bbdb-0fc59e567f2b": {
          "name": "constraint_fields_exist",
          "predicate": "resolve_constraint_fields"
        }
      }
    },
    "019d7775-6565-7068-9cb9-28460e0368f0": {
      "name": "ConstraintMetadata",
      "fields": {
        "019d7775-6567-7017-9068-5bfcd1f9fef0": { "name": "name", "required": true, "type": "string" },
        "019d7775-6568-7b0d-ad28-391874b5e3de": { "name": "description", "type": "string" }
      }
    },
    "019d7775-6565-71bc-84f3-044dc089d50c": {
      "name": "SchemaReferenceArray",
      "type": "array",
      "schema": { "id": "019d7775-6565-7f2a-956b-35b40caa8ec7" }
    },
    "019d7775-6565-71ef-a08f-cdcdb116f947": {
      "name": "IndexCondition",
      "fields": {
        "019d7775-6567-7466-a873-e7866e9d031f": { "name": "field", "required": true, "type": "string" },
        "019d7775-6567-7526-9704-d19fb4eb8d8d": { "name": "value", "required": true, "type": "unknown" },
        "019d7775-6567-75ef-8e82-347da30f06fd": {
          "name": "operator", "required": true, "type": "enum",
          "schema": { "id": "019d7775-6566-7a70-8b56-e55704397fc2" }
        }
      },
      "constraints": {
        "019d7775-6563-713e-8355-df812c6bb8c9": {
          "name": "index_condition_exclusive_type",
          "predicate": "exclusive_index_condition_shapes"
        },
        "019d7775-6564-712b-8c53-9fa93809f219": {
          "name": "index_condition_value_type_match",
          "predicate": "match_index_condition_value_to_field_type"
        }
      }
    },
    "019d7775-6565-74a3-a6e0-881a0148fc59": {
      "name": "IndexConditionUnion",
      "type": "union",
      "schema": [
        { "id": "019d7775-6565-71ef-a08f-cdcdb116f947" },
        { "id": "019d7775-6565-7d6a-a531-47e7ea838bc4" }
      ]
    },
    "019d7775-6565-74f6-9c72-9e35d3d16b0a": {
      "name": "IndexDefinition",
      "fields": {
        "019d7775-6567-7390-96c6-8154ccc6d1ad": { "name": "name", "required": true, "type": "string" },
        "019d7775-6567-7568-98c8-76d64b745bc7": { "name": "description", "type": "string" },
        "019d7775-6567-76c9-869a-c4e25c154583": {
          "name": "order", "type": "enum",
          "schema": { "id": "019d7775-6566-7f2f-a009-0af144502aac" }
        },
        "019d7775-6567-787d-921c-fa28f53cedcd": {
          "name": "fields", "required": true, "type": "array",
          "schema": { "id": "019d7775-6566-7a63-9e10-5d11c8eb607c" }
        },
        "019d7775-6567-7a3d-b154-1199406b7851": { "name": "unique", "type": "boolean" },
        "019d7775-6567-7bc2-b870-6e1ae4faa558": {
          "name": "condition", "type": "union",
          "schema": [
            { "id": "019d7775-6565-71ef-a08f-cdcdb116f947" },
            { "id": "019d7775-6565-7d6a-a531-47e7ea838bc4" }
          ]
        },
        "019d7775-6567-7e59-a2f4-ffc431e24fdd": {
          "name": "type", "required": true, "type": "enum",
          "schema": { "id": "019d7775-6566-7df4-bc09-67956251c4a2" }
        }
      },
      "constraints": {
        "019d7775-6564-712b-8c53-9fa93809f219": {
          "name": "index_condition_value_type_match",
          "predicate": "match_index_condition_value_to_field_type"
        },
        "019d7775-6564-7285-a734-f7eed15d25e4": {
          "name": "index_fields_not_empty",
          "predicate": "require_non_empty_index_fields"
        },
        "019d7775-6564-7660-adc8-3f1ab037d695": {
          "name": "spatial_index_on_geometry_field",
          "predicate": "require_spatial_index_on_geometry"
        },
        "019d7775-6564-7c2d-b06d-82971c0b1fa9": {
          "name": "index_fields_exist",
          "predicate": "resolve_index_fields"
        }
      }
    },
    "019d7775-6565-794d-8aba-bdc5e3cbe97e": {
      "name": "ConstraintUnion",
      "type": "union",
      "schema": [
        { "id": "019d7775-6565-703f-95cf-e7511d33c91b" },
        { "id": "019d7775-6565-7ea4-a820-e8bcdbc690bc" }
      ]
    },
    "019d7775-6565-7ab6-9c65-ab60632aeca8": {
      "name": "Constraint",
      "type": "composite",
      "schema": [
        { "id": "019d7775-6565-7068-9cb9-28460e0368f0" },
        { "id": "019d7775-6565-794d-8aba-bdc5e3cbe97e" }
      ]
    },
    "019d7775-6565-7d6a-a531-47e7ea838bc4": {
      "name": "IndexConditionGroup",
      "fields": {
        "019d7775-6567-7af2-817f-bc5b8732c198": {
          "name": "conditions", "required": true, "type": "array",
          "schema": { "id": "019d7775-6565-74a3-a6e0-881a0148fc59" }
        },
        "019d7775-6567-7b4e-893f-ee7afb0c4be1": {
          "name": "operator", "required": true, "type": "enum",
          "schema": { "id": "019d7775-6566-7e3b-860a-c4aa4adf5d6d" }
        }
      },
      "constraints": {
        "019d7775-6563-713e-8355-df812c6bb8c9": {
          "name": "index_condition_exclusive_type",
          "predicate": "exclusive_index_condition_shapes"
        }
      }
    },
    "019d7775-6565-7db3-9bb0-be9fc50550bd": {
      "name": "NestedSchemaDefinition",
      "fields": {
        "019d7775-6566-748e-b099-50c76a5b79c2": { "name": "name", "required": true, "type": "string" },
        "019d7775-6566-74df-a8df-038cc26af034": { "name": "description", "type": "string" },
        "019d7775-6566-77a1-9b36-bbd57f927d11": {
          "name": "fields", "type": "record",
          "schema": { "id": "019d7775-6565-7f15-b0f4-27a4f40cbf5c" }
        },
        "019d7775-6567-7022-b7fb-3975ccae2b72": { "name": "concrete", "type": "boolean" },
        "019d7775-6567-748e-bcad-76068cc4739f": { "name": "metadata", "type": "record" },
        "019d7775-6567-750b-a618-5bcdc4e5d04a": {
          "name": "constraints", "type": "record",
          "schema": { "id": "019d7775-6565-7ab6-9c65-ab60632aeca8" }
        },
        "019d7775-6567-75c4-b399-eb4764617462": { "name": "default", "type": "unknown" },
        "019d7775-6567-7709-a7e3-ed75f833da15": {
          "name": "schema", "type": "union",
          "schema": [
            { "id": "019d7775-6565-7f2a-956b-35b40caa8ec7" },
            { "id": "019d7775-6565-71bc-84f3-044dc089d50c" },
            { "id": "019d7775-6566-7786-8769-c13eb5a883d9" }
          ]
        },
        "019d7775-6567-7742-90ae-a96178ae505d": {
          "name": "values", "type": "array",
          "schema": { "id": "019d7775-6566-7da1-b24a-67bd81dd2b0e" }
        },
        "019d7775-6567-7931-b2d6-fb52039c28b5": {
          "name": "type", "type": "enum",
          "schema": { "id": "019d7775-6566-765a-b142-157d1d6367b7" }
        },
        "019d7775-6567-7f25-b7e2-acc72435964f": {
          "name": "indexes", "type": "record",
          "schema": { "id": "019d7775-6565-74f6-9c72-9e35d3d16b0a" }
        }
      },
      "constraints": {
        "019d7775-6563-7554-bfae-d6ad7774d5ac": {
          "name": "nested_schema_mode_exclusive",
          "predicate": "exclusive_nested_schema_modes"
        }
      }
    },
    "019d7775-6565-7ea4-a820-e8bcdbc690bc": {
      "name": "ConstraintGroup",
      "fields": {
        "019d7775-6568-76d9-a21c-fb289c36cc70": {
          "name": "rules", "required": true, "type": "array",
          "schema": { "id": "019d7775-6565-794d-8aba-bdc5e3cbe97e" }
        },
        "019d7775-6568-7ebf-a1c3-829de95d9216": {
          "name": "operator", "required": true, "type": "enum",
          "schema": { "id": "019d7775-6566-7e3b-860a-c4aa4adf5d6d" }
        }
      },
      "constraints": {
        "019d7775-6563-7028-b96f-bc6e0abefc15": {
          "name": "constraint_type_exclusive",
          "predicate": "exclusive_constraint_shapes"
        }
      }
    },
    "019d7775-6565-7f15-b0f4-27a4f40cbf5c": {
      "name": "FieldDefinition",
      "fields": {
        "019d7775-6566-722b-8132-d5d8c4c9b2b6": { "name": "required", "type": "boolean" },
        "019d7775-6566-727e-b4ff-4e6e8b800808": {
          "name": "type", "required": true, "type": "enum",
          "schema": { "id": "019d7775-6566-765a-b142-157d1d6367b7" }
        },
        "019d7775-6566-7367-9664-adb25994bf41": { "name": "deprecated", "type": "boolean" },
        "019d7775-6566-79e9-a60b-1c15e2154580": {
          "name": "schema", "type": "union",
          "schema": [
            { "id": "019d7775-6565-7f2a-956b-35b40caa8ec7" },
            { "id": "019d7775-6565-71bc-84f3-044dc089d50c" },
            { "id": "019d7775-6566-7786-8769-c13eb5a883d9" }
          ]
        },
        "019d7775-6566-7a4c-877d-262c18adb028": { "name": "name", "required": true, "type": "string" },
        "019d7775-6566-7b93-aa4c-b1e3869512d8": { "name": "description", "type": "string" },
        "019d7775-6566-7ed5-9fb3-33a67b90dbbe": { "name": "default", "type": "unknown" },
        "019d7775-6566-7fc8-82c6-735838cdfe21": { "name": "unique", "type": "boolean" },
        "019fae27-27cc-7195-80dc-93e888667bc1": { "name": "nullable", "type": "boolean" },
        "01a018d0-359d-7ec4-8ea7-b6f2bde58817": { "name": "metadata", "type": "record" }
      },
      "constraints": {
        "019d7775-6563-7080-ae67-bad5cd864f07": {
          "name": "objects_require_schema",
          "predicate": "require_schema_on_object"
        },
        "019d7775-6563-73ce-aef1-86943b54a1ca": {
          "name": "composites_require_multiple_schemas",
          "predicate": "require_multiple_schemas_on_composite"
        },
        "019d7775-6563-74fe-a5ae-4eef62a128d9": {
          "name": "arrays_require_schema",
          "predicate": "require_schema_on_array"
        },
        "019d7775-6563-7605-8bfb-c27365b73581": {
          "name": "enum_fields_valid",
          "predicate": "require_valid_enum_reference"
        },
        "019d7775-6563-7c55-a6f3-ac8f087d89d1": {
          "name": "primitives_no_schema",
          "predicate": "prohibit_schema_on_primitives"
        },
        "019d7775-6563-7e83-92c4-0258a8fc0d3a": {
          "name": "unions_require_multiple_schemas",
          "predicate": "require_multiple_schemas_on_union"
        },
        "019d7775-6564-719d-9948-67dd885e7632": {
          "name": "object_referenced_schema_has_fields",
          "predicate": "require_object_schema_has_fields"
        },
        "019d7775-6564-75bc-abf5-6ddd81b7d2d4": {
          "name": "schema_reference_form_correct",
          "predicate": "exclusive_schema_reference_forms"
        },
        "019d7775-6564-75ce-a807-02396e0b8394": {
          "name": "composite_referenced_schemas_must_be_objects",
          "predicate": "require_composite_references_are_objects"
        },
        "019d7775-6564-7768-8995-72c282cfe69f": {
          "name": "inline_type_descriptor_valid",
          "predicate": "require_valid_inline_descriptor"
        },
        "019d7775-6564-77ca-94bc-30a07da76c3d": {
          "name": "records_allow_optional_schema",
          "predicate": "cardinality_record_schema_zero_or_one"
        },
        "019d7775-6564-7c60-9f9f-aeeabe05c1b5": {
          "name": "default_value_type_match",
          "predicate": "match_default_to_field_type"
        }
      }
    },
    "019d7775-6565-7f2a-956b-35b40caa8ec7": {
      "name": "SchemaReference",
      "fields": {
        "019d7775-6568-762c-932e-89b85f08a951": { "name": "id", "required": true, "type": "string" },
        "019d7775-6568-77eb-bd9d-d874a2354fd5": {
          "name": "indexes", "type": "record",
          "schema": { "id": "019d7775-6565-74f6-9c72-9e35d3d16b0a" }
        },
        "019d7775-6568-7ed9-99b3-90cca439ee2e": {
          "name": "constraints", "type": "record",
          "schema": { "id": "019d7775-6565-7ab6-9c65-ab60632aeca8" }
        }
      },
      "constraints": {
        "019d7775-6564-79f2-9d64-d6b8c2696deb": {
          "name": "schema_reference_id_required",
          "predicate": "require_schema_reference_id"
        }
      }
    },
    "019d7775-6566-765a-b142-157d1d6367b7": {
      "name": "FieldType",
      "type": "string",
      "values": [
        "unknown", "string", "number", "integer", "decimal",
        "boolean", "array", "enum", "object", "record",
        "union", "composite", "geometry", "bytes"
      ]
    },
    "019d7775-6566-7786-8769-c13eb5a883d9": {
      "name": "InlineTypeDescriptor",
      "fields": {
        "019d7775-6568-713f-867f-93dde123ccfd": {
          "name": "type", "required": true, "type": "enum",
          "schema": { "id": "019d7775-6566-7e05-ab1b-6f768f459927" }
        },
        "019d7775-6568-7ae5-95b7-56c97722c732": {
          "name": "values", "type": "array",
          "schema": { "id": "019d7775-6566-7da1-b24a-67bd81dd2b0e" }
        }
      }
    },
    "019d7775-6566-7a63-9e10-5d11c8eb607c": { "name": "String", "type": "string" },
    "019d7775-6566-7a70-8b56-e55704397fc2": {
      "name": "ComparisonOperator", "type": "string",
      "values": [
        "eq", "neq", "lt", "lte", "gt", "gte",
        "in", "nin", "contains", "ncontains",
        "exists", "nexists"
      ]
    },
    "019d7775-6566-7da1-b24a-67bd81dd2b0e": { "name": "Unknown", "type": "unknown" },
    "019d7775-6566-7df4-bc09-67956251c4a2": {
      "name": "IndexType", "type": "string",
      "values": ["normal", "unique", "primary", "spatial", "fulltext"]
    },
    "019d7775-6566-7e05-ab1b-6f768f459927": {
      "name": "InlineTypeKind", "type": "string",
      "values": ["string", "number", "integer", "decimal", "boolean", "bytes", "unknown", "record"]
    },
    "019d7775-6566-7e3b-860a-c4aa4adf5d6d": {
      "name": "LogicalOperatorEnum", "type": "string",
      "values": ["and", "or", "not", "nor", "xor", "nand", "xnor"]
    },
    "019d7775-6566-7f2f-a009-0af144502aac": {
      "name": "IndexOrder", "type": "string",
      "values": ["asc", "desc"]
    }
  }
}
```
