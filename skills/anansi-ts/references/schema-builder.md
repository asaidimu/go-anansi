# Schema builder (`s`)

The builder is a chainable way to produce a plain `SchemaDefinition` — the same
JSON-shaped object the rest of Anansi consumes. It generates UUIDv7 IDs,
collects nested schemas transitively, and carries phantom types so TypeScript
can recover the document shape.

```ts
import {
  s,
  SchemaBuilder,
  type Document,
  type DocumentModel,
  type InferType,
} from "@asaidimu/anansi";
```

## One class, two roles

Every factory returns a `SchemaBuilder`. The same builder can be used as a
**field declaration** inside `.fields({...})` or lifted into a **named type**
with `.named("Name")` and emitted into `schema.schemas`. `s.define()` returns a
`TopLevelSchemaBuilder` (a subclass) that emits a `SchemaDefinition`.

A builder has one of two mutually exclusive modes:

| Mode | Entered by | Emits |
| --- | --- | --- |
| Schema | `s.object()`, `.fields()`, `.field()` | `type: "object"` + a ref to a nested schema with `fields` |
| Type | scalar factories, `.scalar()`, `.values()`, `.array()`, `.record()`, `.union()`, `.composite()` | a field type + inline descriptor or refs |

Calling a method from the other mode throws immediately (`Rule 2`). `s.string().fields({...})` and `s.object().fields({...}).array(s.string())` are both errors.

## Factory surface

| Call | Field type | Value type | Notes |
| --- | --- | --- | --- |
| `s.string()` / `s.number()` / `s.integer()` / `s.decimal()` / `s.boolean()` / `s.bytes()` / `s.geometry()` / `s.unknown()` | same name | scalar | `decimal` → `number | string` |
| `s.enum(vals, base?)` | `enum` | literal union | inline `{ type, values }`; `base` defaults to `"string"` |
| `s.enumRef(namedEnum)` | `enum` | literal union | references a named enum produced by `s.enum(...).named(...)` |
| `s.array(source)` | `array` | `Elem[]` | exactly one element source |
| `s.record(source?)` | `record` | `Record<string, Elem>` | no arg → untyped record |
| `s.object()` | — | object | starts an empty schema-mode builder; add `.fields(...)` |
| `s.union([a, b, ...])` | `union` | union of variants | ≥2 variants; each becomes a `{ id }` ref |
| `s.composite([a, b, ...])` | `composite` | intersection | ≥2 variants; all should be object-like |
| `s.define(name, desc?)` | — | `TopLevelSchemaBuilder` | root schema builder |

`source` may be any builder or a raw `{ id }` reference. Passing the builder
(rather than calling `.ref()`) registers the dependency and preserves inference.

### Naming and references

- `.named("X")` is the lift: it makes the builder appear as a
  `NestedSchemaDefinition` in `schema.schemas`, and causes it to be referenced
  instead of inlined when it is used as an array element, record value, or
  union/composite variant.
- Structural kinds (`array`, `union`, `composite`) and typed records are
  **auto-named** on first reference, so `s.array(s.array(s.string()))` is legal:
  the inner array becomes a nested schema named `anon-array-<id8>`.
- `.ref()` returns just `{ id }`; it does not attach the nested schema.
- `.concrete(true)` sets `NestedSchemaDefinition.concrete`.
- `TopLevelSchemaBuilder.version(v)` sets the schema version.

## Chainable field modifiers

```ts
s.string()
  .required()      // required: true → key present in the inferred type
  .optional()      // required: false → optional key
  .nullable()      // nullable: true → value may be null
  .default(v)      // default: v (null also implies nullable)
  .description(t)  // human-readable description
  .deprecated()    // deprecated: true
  .unique()        // unique: true
  .metadata(obj);  // arbitrary metadata
```

These return a **clone** sharing the builder's `id`; the source builder is not
mutated. That makes `fields({ home: addr.required(), work: addr })` safe.
`required()`/`nullable()`/`default(null)` change the inferred type; the rest
only change the emitted `FieldDefinition`.

## Named objects and transitive dependencies

```ts
const address = s.object().named("address").fields({
  street: s.string().required(),
  city: s.string().default("Nairobi"),
});

const schema = s.define("User").fields({
  home: address,               // object field → { id: address.id }
  previous: s.array(address),  // element ref; nested schema still collected
  tags: s.array(s.string()),   // scalar element stays inline
}).build();

// schema.schemas[address.id] === { name: "address", fields: {...} }
await SchemaValidator.validate(schema); // []
```

`build()` flattens the transitive closure into `schema.schemas` keyed by UUID;
field IDs in `schema.fields` are UUIDs too. Callers use
`FieldDefinition.name` (`"home"`, `"previous"`), never the UUIDs. Dependencies
of nested schemas — including nested object fields and enum refs — are carried
over transitively.

Named enums work the same way:

```ts
const status = s.enum(["draft", "live"]).named("status");
const schema = s.define("Post").fields({
  inline: s.enum(["a", "b"]), // { type: "enum", schema: { type: "string", values: [...] } }
  state: s.enumRef(status),   // { type: "enum", schema: { id: status.id } }
  history: s.array(status),   // reuses the same nested schema
}).build();
```

Schema-level rules can be attached to either a top-level or nested builder:

```ts
const schema = s.define("Indexed")
  .fields({ id: s.string().required() })
  .constraint("c_id", { predicate: "not_empty", fields: ["id"] })
  .index("i_id", { type: "normal", fields: ["id"] })
  .build();
```

Constraint/index field entries are field **names** (or dotted name paths), not
the UUID keys of `schema.fields`.

## Type inference

```ts
const builder = s.define("typed").fields({
  id: s.string().required(),
  age: s.integer().nullable(),
  tags: s.array(s.string()),
  address: s.object().named("address").fields({ city: s.string().required() }),
});

type Doc = InferType<typeof builder>;
const ok: Doc = { id: "x", age: null, tags: ["a"], address: { city: "Nairobi" } };
// @ts-expect-error id and address.city are required
const bad: Doc = { age: 1, address: {} };
```

- Use `InferType` **before** `.build()`, or on a `BuiltSchema` made with
  `satisfies` (not `:`). Plain `.build()` widens to `SchemaDefinition`.
- `InferType` also works on a `SchemaBuilder` used as a field (returns its
  value type, with `null` when nullable).
- `s.pick` / `s.omit` / `s.compose` keep the phantom type.
- `InferDocumentType` remains as a deprecated alias for `InferType`.

## Persisted document shape

`InferType` covers only user-defined fields. Persisted documents produced by
the Go layer also carry system fields, typed separately:

```ts
type User = InferType<typeof builder>;

type UserDocument = Document<User>;
// User & {
//   _id_: string;
//   _metadata_: {
//     version: number; created: string; updated: string;
//     checksum: string; signature?: string;
//   };
// }

type TenantDocument = Document<User, { tenant: string }>; // extra metadata key
const systemOnly: DocumentModel<{ tenant: string }> = {
  _id_: "...",
  _metadata_: { version: 1, created: "...", updated: "...", checksum: "...", tenant: "acme" },
};
```

`Document<T, Metadata>` is exactly `T & DocumentModel<Metadata>`.
`DocumentModel<Metadata>` is the standalone system-field block; its metadata
generic adds provider-defined keys on top of the reserved ones.

Builder-generated schemas do not declare `_id_` / `_metadata_`. Strict
`DocumentValidator.validate()` on a full persisted document therefore reports
those keys as `UNEXPECTED_FIELD`; validate the user-data object, declare the
fields explicitly, or use loose validation.

## Shape operations on built schemas

```ts
const slim = s.pick(base, { name: "UserSlim" }, ["id", "email"]);
const rest = s.omit(base, { name: "UserRest" }, ["email"]);
const joined = s.compose({ name: "Envelope" }, slim, auditFields);
```

- Names in `pick`/`omit` are `FieldDefinition.name` values; unknown names throw.
- Only nested schemas reachable from surviving fields are carried over.
- Indexes and constraints are atomic: a multi-field rule is kept only if all
  its fields survive; a partial match throws.
- `compose` refuses duplicate field names and duplicate field/nested/index/
  constraint IDs. `meta` is `ShapeMeta` / `ComposeMeta`:
  `{ name, version?, description?, metadata? }`.

Document equivalents are `util.pick(doc, keys)` and
`util.pickShape(meta, keys)` / `util.omitShape(meta, keys)` — see `schema-util.md`.

## Definition-time errors

These throw while building, not while validating:

- `s.union([one])` / `s.composite([one])` → requires ≥2 variants (`Rule 5/6`).
- Calling a type method on a schema-mode builder (or vice versa) → `Rule 2`.
- `.build()` on an unset-mode builder (constructed directly rather than via
  a factory) → error.
- `pick`/`omit` with an unknown field name, or `compose` with overlaps → error.

After `build()`, confirm conformance with `await SchemaValidator.validate(schema)`
(empty array = valid). Executable examples are in
`packages/anansi/test/schema/builder.test.ts`.
