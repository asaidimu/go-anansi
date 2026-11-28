# Validation

The TS package has three validation entry points, all exported from the package
root:

| Class | Validates | Typical call |
| --- | --- | --- |
| `DocumentValidator` | A document against a `SchemaDefinition` | `await validator.validate(doc)` |
| `SchemaValidator` | A schema against Anansi's meta-schema | `await SchemaValidator.validate(schema)` |
| `StandardDocumentValidator` | Same as `DocumentValidator`, behind Standard Schema V1 | `await wrapper["~standard"].validate(doc)` |

Building a validator is synchronous; traversing a document is **async** because
custom predicates may be async. Always `await`.

## DocumentValidator

```ts
import { DocumentValidator, type PredicateMap } from "@asaidimu/anansi";

const predicates: PredicateMap = {}; // hoist; identity matters if caching
const validator = DocumentValidator.create(schema, predicates);
const issues = await validator.validate(document);
if (issues.length > 0) {
  throw new Error(issues.map((i) => `${i.path}: ${i.message}`).join("\n"));
}
```

`create(schema, fmap, config?)` compiles the schema into a validation DAG once.
`fmap` is required — pass `{}` when the schema has no custom constraints. Use
`create`; the constructor is protected. Construction throws for structural
problems (for example, a dangling object reference or a graph cycle); it does
not validate the schema's conformance — use `SchemaValidator` for that.

Three traversal modes are exposed as methods:

| Method | Mode | Missing required | Unexpected fields |
| --- | --- | --- | --- |
| `validate(doc)` | `strict` | reported | reported |
| `validatePartial(doc)` | `partialStrict` | suppressed | reported |
| `validateLoose(doc)` | `loose` | suppressed | suppressed |

All three still check types and constraints on fields that are present. Use
`validatePartial` for PATCH payloads and `validateLoose` for drafts. Suppression
is by issue **code**: only `REQUIRED_FIELD_MISSING` (partial/loose) and
`UNEXPECTED_FIELD` (loose) are filtered; other issues, including custom
predicate issues, still appear.

`ValidationConfig` is `{ maxDepth: number; mode: ValidationMode }`, defaulting
to `{ maxDepth: 20, mode: "strict" }`. Both fields are required in the type, so
a partial override spreads the defaults. Choose strictness with the method:
`config.mode` is currently **ignored** by the public methods, which hardcode
their own mode. Use config only for `maxDepth`:

```ts
import { DocumentValidator, defaultValidationConfig } from "@asaidimu/anansi";

const deep = DocumentValidator.create(schema, {}, {
  ...defaultValidationConfig(),
  maxDepth: 50,
});
```

The config object is retained by reference, so mutating `config.maxDepth` later
affects subsequent validations.

## Issues

`validate*` resolves to `Issue[]`; an empty array means valid. An issue looks
like `{ code, message, path? }` (the `Issue` type from `@asaidimu/utils-error`
also allows `severity`, `index`, `description`, and `cause`). `path` is a dotted
string such as `"author.name"`.

Paths are dot-separated and use brackets for collections: `address.zip`,
`participants[0].typeId`, `tags[1]`.

Codes you will commonly see:

- `REQUIRED_FIELD_MISSING` — required field absent at `path`.
- `UNEXPECTED_FIELD` — key not declared by the schema.
- `TYPE_MISMATCH` — value does not match the declared field type.
- `ENUM_VIOLATION`, `UNION_MISMATCH`, `MAX_DEPTH_EXCEEDED`.
- `MISSING_PREDICATE` — a constraint names a predicate not in your map.
- `CONSTRAINT_INCOMPLETE`, `CONSTRAINT_PARTIAL_UPDATE`,
  `CONSTRAINT_GROUP_VIOLATION` — cross-field constraint problems.

Document-validation issues normally have no `severity`. Issues from
`SchemaValidator` carry `severity: "error"`.

Custom predicates choose the `code` on the issues they return. Because issues
are plain data, you can log, filter, or translate them without catching errors.

## Predicates

A predicate is a named function in a `PredicateMap`:

```ts
import type { Issue, PredicateMap } from "@asaidimu/anansi";

const taken = new Set(["taken@example.com"]);

const predicates: PredicateMap = {
  email_available: ({ data, keys }) => {
    const value = (data as Record<string, unknown>)?.[keys[0]!];
    if (typeof value === "string" && taken.has(value)) {
      const issue: Issue = {
        code: "EMAIL_TAKEN",
        message: "email is already registered",
        path: keys[0]!,
      };
      return [issue];
    }
    return [];
  },
};
```

The `params` object passed to a predicate contains:

- `root` — the original top-level document, unchanged through recursion.
- `data` — data at the current scope (root for global constraints, sub-document
  for recursive ones).
- `keys` — the constraint's `fields` list as declared (for a nested/recursive
  constraint, remember the base path when interpreting them).
- `parameters` — arbitrary parameters declared on the constraint.

Predicate functions may return `Issue[]` or `Promise<Issue[]>`. `keys` is the
constraint's `fields` list verbatim, and `parameters` carries the constraint's
parameters. Register every predicate name your schema references: a missing
name becomes a `MISSING_PREDICATE` issue during validation, not a build error.
A schema field can point at a predicate by name:

```ts
const schema = {
  name: "signup", version: "1.0.0",
  fields: { email: { name: "email", type: "string", required: true } },
  constraints: {
    c_email_available: {
      name: "email_available",
      predicate: "email_available",
      fields: ["email"],
    },
  },
} as const;
```

A constraint runs only when all of its `fields` are present. If none are present
it is skipped in partial/loose mode and reports `CONSTRAINT_INCOMPLETE` in
strict mode; if only some are present, partial mode reports
`CONSTRAINT_PARTIAL_UPDATE`. Declare coupled-field rules on the schema (or
nested schema) that owns those fields rather than on an unrelated root.

`metaSchemaPredicateMap` is the package's built-in predicate map for Anansi's
meta-schema rules; it is not a general-purpose app predicate library. Use `{}`
for ordinary schemas with no custom constraints. Merge it with your own map only
when a schema uses both meta-schema and project-specific predicate names:

```ts
import { metaSchemaPredicateMap } from "@asaidimu/anansi";

const predicates = { ...metaSchemaPredicateMap, ...myPredicates };
```

## SchemaValidator

```ts
import { SchemaValidator } from "@asaidimu/anansi";

const issues = await SchemaValidator.validate(schema); // [] = conformant
```

This checks the schema definition itself against the meta-schema (field names,
types, enum values, union/composite arity, and so on). Pass an already-parsed
object, not JSON text — `SchemaValidator` does not parse strings, offers no
config, and validates strictly (unknown schema keys surface as
`UNEXPECTED_FIELD`). Issues carry `severity: "error"`. It is a good assertion to
add after `builder.build()` in tests and before handing a JSON schema to the
codec.

## Standard Schema V1 interop

```ts
import {
  StandardDocumentValidator,
  SchemaUtil,
} from "@asaidimu/anansi";

const fromUtil = new SchemaUtil(schema).standardValidator();
const direct = StandardDocumentValidator.create<MyDoc>(schema, predicates); // MyDoc = your document type

const result = await fromUtil["~standard"].validate(doc);
if ("value" in result) {
  // result.value is the accepted document
} else {
  // result.issues: { message: string; path: string[] }[]
}
```

The wrapper delegates to `validate()` (strict mode only; no partial/loose
variant). Its issue format is the Standard Schema shape — `message` plus a
`path` **array** split on dots; bracketed segments like `tags[0]` stay one
segment. `code`, `severity`, `index`, and `cause` are dropped. If you need codes,
call `DocumentValidator.validate` directly.

## Practical checklist

- Compile the validator once and reuse it; graph construction is the expensive
  part. `SchemaUtil.validator()` memoizes by predicate-map/config identity, so
  hoist those objects.
- Validate input before encoding and decoded output before trusting it; the
  same semantics run on both sides of the wire.
- Validate schemas separately with `SchemaValidator`; a validator that builds
  successfully is not proof that the schema is conformant.
- Documents are keyed by `FieldDefinition.name`, not by the UUID keys in
  `schema.fields`.
- There is no coercion: `"42"` is not a number, `1` fails a `decimal` field, and
  a field is nullable unless it explicitly sets `nullable: false`. `set` fields
  are effectively unchecked by the TS validator.
- `bytes` fields are `Uint8Array` (or number arrays) to this validator, while
  the codec document model uses base64 strings — validate the representation
  you actually hold.
- Shape operations (`s.pick`/`s.omit`, `util.pickShape`/`omitShape`) treat
  indexes and constraints atomically: dropping only some of a rule's fields
  throws rather than silently weakening the rule.
- Use `DocumentValidator.create(schema, fmap)` and
  `StandardDocumentValidator.create(schema, fmap?)` — neither constructor is the
  public entry point.

Executable examples live in `packages/anansi/test/validation/validation.test.ts`
and `packages/anansi/test/schema/util.test.ts`.
