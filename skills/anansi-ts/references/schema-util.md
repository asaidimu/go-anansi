# SchemaUtil

`SchemaUtil` is a schema-bound helper for document preparation. One object gives
you defaults, scaffolding, projections, required-path discovery, and a memoized
validator.

```ts
import { SchemaUtil, AnansiCodes, isAnansiError } from "@asaidimu/anansi";

const util = new SchemaUtil(schema);           // SchemaDefinition | JSON string | record
const utilFromText = new SchemaUtil(jsonText); // parseSchema handles JSON text
```

Construction parses the schema (`parseSchema`) and throws a registered
`SystemError` with `SCH-001` (`SCHEMA_NAME_MISSING`) when the input is malformed
or has no name; the original parse error is attached as `cause`.

## Methods

| Method | Result |
| --- | --- |
| `util.hydrate(input?)` | Copy of `input` with missing values filled from defaults; recurses into nested objects |
| `SchemaUtil.hydrate(schema, input?)` | Same, without constructing an instance; `schema` may be JSON text |
| `util.defaults()` | `hydrate({})` — only fields that have defaults |
| `util.empty()` | One key per field with type-zero values, defaults winning |
| `util.pick(doc, keys)` | Top-level subset of a document; missing keys omitted |
| `util.required()` | Dotted paths of all `required: true` fields, including nested object fields |
| `util.validator(predicates?, config?)` | Cached `DocumentValidator` |
| `util.validate(doc, predicates?, config?)` | `Promise<Issue[]>` — full strict validation |
| `util.standardValidator(predicates?, config?)` | Standard Schema V1 wrapper |
| `util.pickShape(meta, keys)` / `util.omitShape(meta, keys)` | New `SchemaUtil` over a projected schema |

The schema is exposed as `util.schema` if you need the raw definition.

## hydrate: what actually happens

Only `undefined` (absent) keys are filled. The resolution order for a field is
**field default → nested schema default → nothing**.

```ts
const util = new SchemaUtil({
  name: "article", version: "1.0.0",
  fields: {
    title: { name: "title", type: "string", required: true, default: "untitled" },
    subtitle: { name: "subtitle", type: "string", default: "sub" },
    tags: { name: "tags", type: "array", default: ["x"] },
    author: { name: "author", type: "object", schema: { id: "author" } },
  },
  schemas: {
    author: {
      name: "author",
      fields: {
        name: { name: "name", type: "string", default: "anon" },
        age: { name: "age", type: "integer" },
      },
    },
  },
});

util.hydrate({});                       // { title: "untitled", subtitle: "sub", tags: ["x"] }
util.hydrate({ subtitle: null });       // subtitle stays null (despite the default)
util.hydrate({ author: { age: 30 } });  // { author: { name: "anon", age: 30 } }
util.hydrate(null);                     // same as defaults()
```

Details worth remembering:

- A missing object key is not created just because its nested schema has
  defaults: `hydrate({})` omits `author` above. Supply `author: {}` to get its
  nested defaults.
- Explicit `null` is preserved, even where a default exists. Hydrating does not
  make a document valid — validate afterwards.
- Falsy defaults (`0`, `false`, `""`) are applied normally.
- Extras are passed through; non-object inputs behave like `{}`.
- The input is never mutated; nested objects and structured-cloned defaults are
  fresh copies.
- Recursion follows named object references, plus object-like array elements
  and record values: `util.hydrate({ tags: [{}] })` applies element defaults when
  the array field points at an object-like nested schema.
- Field map keys may be UUIDs; hydration always uses `FieldDefinition.name`.

## empty vs defaults

`defaults()` returns only fields that declare defaults. `empty()` returns every
field with a type-appropriate zero value, then lets declared defaults win:

| Type | Zero value |
| --- | --- |
| `string` | `""` |
| `number` / `integer` / `decimal` | `0` |
| `boolean` | `false` |
| `bytes` | `new Uint8Array(0)` |
| `array` | `[]` |
| `record` | `{}` |
| `enum` | nested default, else first value, else `null` |
| `object` | nested defaults / nested zero fields |
| `union` / `composite` | first variant's fallback, else `null` |
| `geometry` / `unknown` | `null` |

Use `empty()` for scaffolding a writable form; use `defaults()` for "what the
schema supplies when the key is missing".

## pick, required, and shape projections

```ts
util.pick({ title: "T", views: 1, extra: true }, ["title", "missing"]);
// { title: "T" } — document keys, not schema fields

util.required(); // ["title", "author", "author.name"] — dotted, recursive

const slim = util.pickShape({ name: "slim" }, ["title"]);
slim.hydrate({}); // { title: "untitled" } — a SchemaUtil over the narrowed schema
```

`required()` descends through object references, but not through array elements
or record values. `pickShape`/`omitShape` delegate to `pickSchema`/`omitSchema`
and therefore inherit their atomicity rules for indexes and constraints.

## Validators

```ts
const util = new SchemaUtil(schema);

const issues = await util.validate(doc); // strict; Issue[]; [] means valid
const validator = util.validator();       // compiled, memoized DocumentValidator
const same = util.validator();            // same object as `validator`
const custom = util.validator(myPredicates, { maxDepth: 40 }); // different instance

const standard = util.standardValidator();
const result = await standard["~standard"].validate(doc);
// { value: doc } when valid, { issues: [{ message, path: string[] }] } otherwise
```

Memoization compares the predicate map and config **by reference**. Inline object
literals on every call defeat the cache; hoist them to constants. A failed build
throws `SCH-006` (`VALIDATOR_BUILD_FAILED`) with the underlying error in `cause`
— a dangling object reference is the usual reason.

`standardValidator()` wraps `validator()` in a `StandardDocumentValidator`;
it is synchronous to construct but its `~standard.validate` is async. See
`validation.md` for modes, predicates, and issue details.

## Error handling

```ts
try {
  new SchemaUtil(badSchema);
} catch (e) {
  if (isAnansiError(e) && e.code === AnansiCodes.SCH.SCHEMA_NAME_MISSING) {
    // bad or unnamed schema (SCH-001)
  }
}
```

All Anansi errors are registered `SystemError`s — never bare `Error`s. The
relevant groups here are `SCH-001` (schema parse/name) and `SCH-006` (validator
construction). See `packages/anansi/test/schema/util.test.ts` for executable
examples of every behavior above.
