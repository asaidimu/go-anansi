---
name: anansi-ts
description: Author and validate Anansi schemas in TypeScript with `@asaidimu/anansi` (the `packages/anansi` package in the go-anansi repo). Use this skill whenever the user mentions the `s` schema builder, `SchemaBuilder`, `s.define`/`s.object().named()`/`InferType`/`Document`/`DocumentModel`, `SchemaUtil` (`hydrate`, `defaults`, `empty`, `pick`, `required`, `pickShape`), `DocumentValidator` (`validate`, `validatePartial`, `validateLoose`), `SchemaValidator`, `metaSchemaPredicateMap`, `StandardDocumentValidator`, `satisfies`/type inference for Anansi schemas, or asks to define/prepare/validate documents on the TS side. Do not use for Go anansi application development (use the `anansi` skill) or for wire codec/transform work — this skill covers schema authoring and validation only.
---

# TypeScript Anansi: schema builder, SchemaUtil, validators

This skill covers the TypeScript half of Anansi: **define a schema in TS, shape
documents from it, and validate them**. The Go framework skill (`anansi`) is a
different skill — reach for it when the work is in Go code, codegen, migrations,
or collections. The packet codec and transforms are a separate concern; see
`packages/anansi/README.md` if bytes need to move.

Install (or import from `packages/anansi/src` when working inside the repo):

```sh
bun add @asaidimu/anansi
```

All examples use package-root imports:

```ts
import {
  s,
  SchemaBuilder,
  SchemaUtil,
  DocumentValidator,
  SchemaValidator,
  StandardDocumentValidator,
  metaSchemaPredicateMap,
  type Document,
  type DocumentModel,
  type InferType,
  type Issue,
  type PredicateMap,
  type ValidationConfig,
} from "@asaidimu/anansi";
```

## Pick the right tool

| Task | Tool |
| --- | --- |
| Declare a schema in TS and get a document type | `s.define(...).fields(...).build()` + `InferType<typeof builder>` |
| Type a persisted document / its system fields | `Document<User>` / `DocumentModel<ExtraMeta>` |
| Fill in missing values from `default`s | `SchemaUtil.hydrate` / `util.hydrate` |
| Scaffold a doc of type-zero values | `util.empty()`; defaults-only doc → `util.defaults()` |
| Subset a document / list required paths | `util.pick(doc, keys)` / `util.required()` |
| Validate a full document | `util.validate(doc)` (convenience) or a reused `DocumentValidator` |
| Validate a PATCH / draft | `DocumentValidator.validatePartial` / `.validateLoose` |
| Check the schema itself against the meta-schema | `SchemaValidator.validate(schema)` |
| Plug into a Standard Schema V1 consumer | `util.standardValidator()` or `StandardDocumentValidator.create` |
| Narrow / widen / merge schemas | `s.pick`, `s.omit`, `s.compose` (schemas), `util.pickShape`, `util.omitShape` |

## Working end-to-end example

```ts
import {
  s,
  SchemaUtil,
  DocumentValidator,
  SchemaValidator,
  type Document,
  type InferType,
  type Issue,
} from "@asaidimu/anansi";

// One SchemaBuilder class: name a builder to lift it into schema.schemas.
const address = s.object().named("address").fields({
  street: s.string().required(),
  city: s.string().default("Nairobi"),
});

const userBuilder = s.define("User", "An application user")
  .version("1.0.0")
  .fields({
    id: s.string().required(),
    email: s.string().required(),
    address,                       // object field → { id: address.id }
    tags: s.array(s.string()).default([]),
  });

// Recover the document type from the builder, before .build().
type User = InferType<typeof userBuilder>;
//   { id: string; email: string; address?: {...}; tags?: string[] }

// Persisted documents add the system fields injected by the Go layer.
type UserDocument = Document<User>; // User & { _id_; _metadata_ }
type TenantDocument = Document<User, { tenant: string }>;

const userSchema = userBuilder.build();
const util = new SchemaUtil(userSchema);

const draft = util.hydrate({
  id: "u1",
  email: "a@example.com",
  address: { street: "Main St" }, // object must exist to receive nested defaults
}); // → address.city = "Nairobi", tags = []
const issues: Issue[] = await util.validate(draft);              // [] when valid

// Compile once, reuse across requests.
const validator = DocumentValidator.create(userSchema, {});
const patchIssues = await validator.validatePartial({ tags: ["vip"] }); // no missing-field errors

const schemaIssues = await SchemaValidator.validate(userSchema); // meta-schema conformance
```

## Rules that save debugging time

- **Types come from the builder, not the built schema.** `.build()` returns the
  widened `SchemaDefinition`; use `InferType<typeof builder>` (or
  `InferType<typeof schema>` when the container used `satisfies`, not `:`).
  `Document<User>` wraps that result with the persisted `_id_` / `_metadata_`
  system fields; `DocumentModel<ExtraMeta>` is just those system fields.
- **Builder schemas do not declare system fields.** Validating a persisted
  document against a builder-generated schema in strict mode reports `_id_` and
  `_metadata_` as `UNEXPECTED_FIELD`. Validate the user fields, declare those
  fields explicitly, or use loose validation.
- **Name builders, then pass the builder itself.** `addr`, `s.array(addr)`,
  `s.union([a, b])` collect dependencies; `addr.ref()` alone is just a reference
  and will not add `addr` to `schemas`. Every factory returns the same
  `SchemaBuilder` class; `.named("X")` is the lift into a named nested schema.
- **Schema mode and Type mode are exclusive** (`Rule 2`). `s.object()` starts a
  schema-mode builder; populate it with `.fields(...)`. Structural sources in
  element/variant positions are auto-named instead of being inlined.
- **Validate asynchronously.** All `validate*` methods return `Promise<Issue[]>`
  because custom predicates may be async. An empty array means valid. Choose
  strictness with `validate` / `validatePartial` / `validateLoose` — the `mode`
  field in `ValidationConfig` is currently ignored by those methods.
- **Hydrate does not validate.** It only fills `undefined` keys. Explicit `null`
  survives even when a default exists, and extra keys pass through — so validate
  afterwards if those matter.
- **`util.pick` picks document keys; `s.pick` / `util.pickShape` pick schema
  fields.** They are unrelated operations despite the name.
- **Memoization is by argument identity.** `util.validator()` reuses one compiled
  instance only when the same predicate-map object and config object are passed.
- **Errors are registered `SystemError`s.** Invalid schema text / missing name →
  `SCH-001`; failure to build the validation graph (e.g. dangling ref) →
  `SCH-006` with `cause`. Check with `isAnansiError(e)` / `AnansiCodes.SCH.*`.

## References — read only what you need

- `references/schema-builder.md` — the `s` factory surface, field modifiers, nested
  dependencies, `InferType`, and `s.pick` / `s.omit` / `s.compose`.
- `references/schema-util.md` — every `SchemaUtil` method, hydrate/empty semantics,
  validator memoization, and error codes.
- `references/validation.md` — validation modes, issue shape/codes, predicate maps,
  `SchemaValidator`, and Standard Schema V1 wrapping.

## Verify before claiming an example works

Inside this repo, the API can be checked directly:

```sh
cd packages/anansi
bun test                 # includes schema/builder, schema/util, validation suites
bunx tsc --noEmit        # type-level assertions in test/schema/builder.test.ts
```

When writing app code, prefer `await SchemaValidator.validate(schema)` after
`build()` and `await validator.validate(doc)` before encoding. A schema that
compiles is not automatically a schema that validates.
