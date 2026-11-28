/**
 * @module schema-builder
 *
 * A single, unified, chainable builder for Anansi `SchemaDefinition`s.
 *
 * ## Design principles
 *
 * 1. **One class, two roles.** `SchemaBuilder` is simultaneously a *field
 *    declaration* (used inside `.fields({...})`) and a *named type definition*
 *    (emitted into `schema.schemas`). The difference is entirely a matter of
 *    which emit method the parent calls: `_compile(key)` for fields, `_build()`
 *    for schemas. Nothing else distinguishes them.
 *
 * 2. **Naming is the lift.** `.named("X")` turns a builder into a reusable,
 *    named `NestedSchemaDefinition`. Structural kinds (`array`, `union`,
 *    `composite`, `record`, `object`) are *auto-named on first reference* when
 *    unnamed, because Rule 20 forbids inlining them. Scalars are inlined
 *    unless named. `.named()` on a scalar produces a ref-able schema entry
 *    without changing how the builder behaves when used directly as a field
 *    (a field always adopts its builder's shape, not its name).
 *
 * 3. **Two mutually exclusive modes (Rule 2).** A builder is either in
 *    *Schema mode* (`fields`, `constraints`, `indexes`, `metadata`) or *Type
 *    mode* (`type`, `schema`, `values`), never both. Every structural method
 *    asserts that the builder is not already in the other mode.
 *
 * 4. **Field modifiers are pure.** `.required()`, `.optional()`,
 *    `.nullable()`, `.default()`, `.unique()`, `.deprecated()`,
 *    `.description()`, `.metadata()` each return a clone that shares the
 *    builder's `id` but carries a distinct field view. This prevents the
 *    footgun of `fields({ home: addr.required(), work: addr })` silently
 *    making both fields required. Structural methods (`.fields()`,
 *    `.scalar()`, `.named()`, `.array()`, …) mutate `this` and return it.
 *
 * 5. **Definition-time errors match `SchemaValidator` diagnostics.** Mode
 *    conflicts, union/composite arity, inline-structural uses, and
 *    object-mode mismatches all throw while building — long before
 *    `SchemaValidator.validate()` would have caught the same issue.
 *
 *
 * ## Emit model
 *
 * - `_compile(key)` produces a `FieldDefinition` for the parent's `fields`
 *   map and returns the set of nested builders that must appear in `schemas`.
 * - `_build()` produces a `NestedSchemaDefinition` for the parent's `schemas`
 *   map.
 * - `_collectNested(set)` walks a builder and everything it depends on,
 *   populating the parent's `schemas` closure.
 *
 * Field modifiers affect `_compile` only. Structural state (`fields`,
 * `_type`, `_schema`, `_values`) affects both `_compile` and `_build`.
 */

import type {
  Constraint,
  ConstraintGroup,
  ConstraintRule,
  FieldDefinition,
  FieldType,
  InlineTypeDescriptor,
  InlineTypeKind,
  IndexDefinition,
  NestedSchemaDefinition,
  SchemaDefinition,
  SchemaReference,
  SchemaReferenceArray,
} from "./generated.ts";
import { v7 as uuid } from "uuid";
import { composeSchemas, omitSchema, pickSchema } from "./composer.ts";
import type { ComposeMeta, ShapeMeta } from "./composer.ts";

// ============================================================================
// Phantom-type inference
// ============================================================================

/** Raw value type carried by a builder (before nullability is applied). */
export type InferFieldValue<F> =
  F extends SchemaBuilder<infer V, any, any> ? V : never;

/** Value type of a field, honoring its nullable flag. */
export type InferFieldDocValue<F> =
  F extends SchemaBuilder<infer V, any, infer N>
    ? N extends true
      ? V | null
      : V
    : never;

type AnySchemaBuilder = SchemaBuilder<any, any, any>;

/** Object type produced by a `.fields({...})` spec, honoring `required`. */
export type BuildDoc<Fs extends Record<string, AnySchemaBuilder>> = {
  [K in keyof Fs as Fs[K] extends SchemaBuilder<any, true, any>
    ? K
    : never]: InferFieldDocValue<Fs[K]>;
} & {
  [K in keyof Fs as Fs[K] extends SchemaBuilder<any, true, any>
    ? never
    : K]?: InferFieldDocValue<Fs[K]>;
};

/** Compiled schema plus its phantom document type. */
export type BuiltSchema<
  T extends Record<string, unknown> = Record<string, unknown>,
> = SchemaDefinition & { readonly _inferred?: T };

/** Extract the user-defined document type from any point in the builder chain. */
export type InferType<B> =
  B extends BuiltSchema<infer T>
    ? T
    : B extends TopLevelSchemaBuilder<infer T>
      ? T
      : B extends SchemaBuilder<infer V, any, infer N>
        ? N extends true
          ? V | null
          : V
        : never;

/** @deprecated Use `InferType`; it names the result, not the input. */
export type InferDocumentType<B> = InferType<B>;

/** Union → intersection helper for `s.composite`. */
type UnionToIntersection<U> = (
  U extends unknown ? (k: U) => void : never
) extends (k: infer I) => void
  ? I
  : never;

/** Element / value type extracted from a source builder. */
type InlineValue<S> =
  S extends SchemaBuilder<infer T, any, infer N>
    ? N extends true
      ? T | null
      : T
    : unknown;

/** Tuple of value types for a union/composite variant list. */
type TupleValues<Vs extends readonly NamedSource[]> = {
  [K in keyof Vs]: InlineValue<Vs[K]>;
};

/** `Pick` with a guard so `InferType` returning `unknown` doesn't blow up. */
type PickDoc<T, K extends string> = [T] extends [never]
  ? Record<string, unknown>
  : T extends Record<string, unknown>
    ? Pick<T, Extract<K, keyof T>>
    : Record<string, unknown>;

type OmitDoc<T, K extends string> = [T] extends [never]
  ? Record<string, unknown>
  : T extends Record<string, unknown>
    ? Omit<T, Extract<K, keyof T>>
    : Record<string, unknown>;

type AsRecord<T> =
  T extends Record<string, unknown> ? T : Record<string, unknown>;

type ComposeDocs<Ss extends readonly BuiltSchema<any>[]> = AsRecord<
  UnionToIntersection<InferType<Ss[number]>>
>;

// ============================================================================
// Source unions and primitive mapping
// ============================================================================

/** Base scalar kinds usable as an enum's value type. */
export type ScalarKind = "string" | "number" | "integer" | "decimal";

/** Anything that can be named and referenced (`{ id }`). */
type NamedSource = AnySchemaBuilder | SchemaReference;

/** Anything usable in an inline position (array element, record value). */
type InlineSource = NamedSource | InlineTypeDescriptor;

/** Kinds that may legally appear as `InlineTypeDescriptor.type` (Rule 20). */
const INLINE_KINDS: ReadonlySet<FieldType> = new Set([
  "string",
  "number",
  "integer",
  "decimal",
  "boolean",
  "bytes",
  "unknown",
  "record",
]);

/** Map a scalar kind to its runtime value type. */
type PrimitiveOf<T extends string> = T extends "string"
  ? string
  : T extends "number"
    ? number
    : T extends "integer"
      ? number
      : T extends "decimal"
        ? number | string
        : T extends "boolean"
          ? boolean
          : T extends "bytes"
            ? Uint8Array
            : T extends "geometry"
              ? number[][]
              : T extends "unknown"
                ? unknown
                : never;

// ============================================================================
// Reference-resolution helpers (Rule 20)
// ============================================================================

/**
 * Decide whether a source must be referenced (`{ id }`) or inlined
 * (`InlineTypeDescriptor`).
 *
 * Rules:
 *  - Named builders are always referenced (the caller chose to name them).
 *  - Schema-mode builders are always referenced (Rule 8: object fields need
 *    a schema with fields, which cannot be inlined).
 *  - Structural kinds (`array`, `union`, `composite`) are always referenced
 *    (Rule 20: never inline structural kinds).
 *  - Typed records are referenced (an `InlineTypeDescriptor` cannot carry a
 *    `schema`; only the untyped `{ type: "record" }` fits Rule 9's inline
 *    form).
 *  - Enum refs are referenced; inline enums are inlined.
 *  - All other scalars inline.
 */
function isRef(value: unknown): value is SchemaReference {
  return typeof value === "object" && value !== null && "id" in value;
}

function mustRef(b: AnySchemaBuilder): boolean {
  if (b.name !== undefined) return true;
  if (b._mode === "schema") return true;
  // `s.enumRef()` already holds a reference; an inline enum (`_values` set)
  // does not need one.
  if (b._type === "enum" && b._values === undefined && isRef(b._schema)) {
    return true;
  }
  switch (b._type) {
    case "array":
    case "union":
    case "composite":
      return true;
    case "record":
      return b._schema !== undefined;
    default:
      return false;
  }
}

/**
 * Project a source into a shape usable inside a `FieldDefinition.schema`
 * slot when inlining, or into a `SchemaReference` when referencing.
 *
 * Every dependency the source carries is added to `deps`, and the source
 * itself is added when it must be referenced. This is the only place where
 * unnamed structural builders are given an auto-generated name.
 */
function toInline(
  src: InlineSource,
  deps: Set<AnySchemaBuilder>,
): SchemaReference | InlineTypeDescriptor {
  if (!(src instanceof SchemaBuilder)) return src;
  src._collectRefs(deps);
  // Enum refs carry their target already; reusing it avoids emitting a bogus
  // nested `{ type: "enum", schema: { id } }` wrapper.
  if (src._type === "enum" && src._values === undefined && isRef(src._schema)) {
    return src._schema;
  }
  if (mustRef(src)) {
    src._ensureNamed();
    deps.add(src);
    return src.ref();
  }
  return src._asInlineDescriptor();
}

/**
 * Project a source into a strict `SchemaReference`. Used by `union`,
 * `composite`, and any other call site that only accepts named variants.
 */
function toRef(src: NamedSource, deps: Set<AnySchemaBuilder>): SchemaReference {
  if (!(src instanceof SchemaBuilder)) return src;
  src._collectRefs(deps);
  if (src._type === "enum" && src._values === undefined && isRef(src._schema)) {
    return src._schema;
  }
  src._ensureNamed();
  deps.add(src);
  return src.ref();
}

// ============================================================================
// SchemaBuilder
// ============================================================================

/**
 * The single builder class. Simultaneously a *field declaration* and a
 * *named type definition*, distinguished only by how a parent uses it.
 *
 * @typeParam T - value type the builder represents
 * @typeParam R - `true` when used as a required field
 * @typeParam N - `true` when the value may be `null`
 */
export class SchemaBuilder<
  T = unknown,
  R extends boolean = false,
  N extends boolean = false,
> {
  // -------------------- phantom types --------------------
  declare readonly _value: T;
  declare readonly _required: R;
  declare readonly _nullable: N;

  // -------------------- identity --------------------
  /** Stable UUIDv7. Clones preserve this id so refs stay coherent. */
  readonly id: string = uuid();
  /** When set, the builder is emitted into the parent's `schemas` map. */
  name?: string;

  // -------------------- structural state --------------------
  /** @internal - Read by the module-level `mustRef`/`toInline` helpers. */
  _mode: "unset" | "schema" | "type" = "unset";
  /** @internal - Read by the module-level `mustRef`/`toInline` helpers. */
  _type?: FieldType;
  /** @internal - Read by the module-level `mustRef`/`toInline` helpers. */
  _schema?: SchemaReference | SchemaReferenceArray | InlineTypeDescriptor;
  /** @internal - Read by the module-level `mustRef`/`toInline` helpers. */
  _values?: unknown[];
  /** Base scalar type of an inline enum (e.g. `"string"` for `s.enum([...])`). */
  private _baseType?: ScalarKind;
  private _fields = new Map<string, AnySchemaBuilder>();
  private _constraints = new Map<string, Constraint>();
  private _indexes = new Map<string, IndexDefinition>();
  private _deps = new Set<AnySchemaBuilder>();

  // -------------------- field-usage state (cloned per modifier) --------------------
  private _flagRequired = false;
  private _flagNullable = false;
  private _flagUnique = false;
  private _flagDeprecated = false;
  private _default?: unknown;
  private _description?: string;
  private _metadata?: unknown;

  constructor(init: { mode?: "unset" | "schema" | "type"; type?: FieldType } = {}) {
    this._mode = init.mode ?? "unset";
    this._type = init.type;
  }

  // ==========================================================================
  // Internal accessors (used by the helpers above and by the parent's build)
  // ==========================================================================

  /** @internal - Type-mode kind (or `"object"` in Schema mode). */
  private _effectiveType(): FieldType {
    if (this._mode === "schema") return "object";
    if (this._mode === "type" && this._type) return this._type;
    throw new Error(
      `SchemaBuilder "${this.name ?? this.id}": no mode set. ` +
        `Call .fields(), .scalar(), .array(), .record(), .union(), .composite(), or .enum() first.`,
    );
  }

  /** @internal - Auto-name an unnamed builder so it can be referenced. */
  _ensureNamed(): string {
    if (!this.name) {
      this.name = `anon-${this._effectiveType()}-${this.id.slice(0, 8)}`;
    }
    return this.name;
  }

  /** @internal - Does this builder require a `{ id }` reference? */
  get _mustRef(): boolean {
    return mustRef(this);
  }

  /** @internal - Project self into a Form 3 descriptor (only when inline-able). */
  _asInlineDescriptor(): InlineTypeDescriptor {
    if (this._type === "enum" && this._values) {
      return {
        type: (this._baseType ?? "string") as InlineTypeKind,
        values: this._values,
      };
    }
    if (this._type === "record" && this._schema === undefined) {
      return { type: "record" };
    }
    if (this._type && INLINE_KINDS.has(this._type)) {
      return { type: this._type as InlineTypeKind };
    }
    throw new Error(
      `SchemaBuilder: kind "${this._type ?? this._mode}" cannot be inlined. ` +
        `Structural kinds must be named (.named("X")) before use as an element, ` +
        `value, or variant.`,
    );
  }

  /** @internal - Short-hand ref used by every consumer. */
  ref(): SchemaReference {
    return { id: this.id };
  }

  // ==========================================================================
  // Mode transitions
  // ==========================================================================

  private _enterTypeMode(type: FieldType, baseType?: ScalarKind): void {
    if (this._mode !== "unset") {
      throw new Error(
        `Rule 2: SchemaBuilder "${this.name ?? this.id}" is already in ${this._mode} mode; ` +
          `cannot transition to Type mode (${type}).`,
      );
    }
    this._mode = "type";
    this._type = type;
    if (baseType) this._baseType = baseType;
  }

  private _enterSchemaMode(): void {
    if (this._mode !== "unset" && this._mode !== "schema") {
      throw new Error(
        `Rule 2: SchemaBuilder "${this.name ?? this.id}" is already in ${this._mode} mode; ` +
          `cannot transition to Schema mode.`,
      );
    }
    this._mode = "schema";
  }

  // ==========================================================================
  // Naming (the lift)
  // ==========================================================================

  /**
   * Give this builder a name. Naming is what turns a builder into a reusable
   * `NestedSchemaDefinition` in the parent's `schemas` map. It is also what
   * causes a scalar to be referenced rather than inlined when used as an
   * element / variant / value.
   */
  named(name: string): this {
    this.name = name;
    return this;
  }

  // ==========================================================================
  // Schema mode (Rule 2: exclusive with Type mode)
  // ==========================================================================

  /**
   * Populate the object shape. Adding fields is idempotent and additive:
   * calling `.fields()` twice merges the two specs. Throws if this builder
   * is in Type mode.
   */
  fields<Fs extends Record<string, AnySchemaBuilder>>(
    spec: Fs,
  ): SchemaBuilder<BuildDoc<Fs>, R, N> {
    this._enterSchemaMode();
    for (const [key, builder] of Object.entries(spec)) {
      this._fields.set(key, builder);
    }
    return this as unknown as SchemaBuilder<BuildDoc<Fs>, R, N>;
  }

  /** Attach a single field. Useful for conditional construction. */
  field<K extends string, F extends AnySchemaBuilder>(
    key: K,
    builder: F,
  ): SchemaBuilder<T & BuildDoc<Record<K, F>>, R, N> {
    this._enterSchemaMode();
    this._fields.set(key, builder);
    return this as unknown as SchemaBuilder<T & BuildDoc<Record<K, F>>, R, N>;
  }

  /** Add a schema-scoped constraint (Rule 22). */
  constraint(name: string, rule: ConstraintRule | ConstraintGroup): this {
    this._enterSchemaMode();
    this._constraints.set(name, { name, ...rule } as Constraint);
    return this;
  }

  /** Add a schema-scoped index (Rule 11). */
  index(name: string, def: Omit<IndexDefinition, "name">): this {
    this._enterSchemaMode();
    this._indexes.set(name, { name, ...def });
    return this;
  }

  /** Mark a nested schema as concrete (`NestedSchemaDefinition.concrete`). */
  concrete(v = true): this {
    // Stored as metadata because NestedSchemaDefinition.concrete is exposed
    // on the emitted schema; we keep it as a private flag instead of a public
    // property to avoid confusing it with the `metadata` field.
    this._concrete = v;
    return this;
  }
  private _concrete?: boolean;

  // ==========================================================================
  // Type mode (Rule 2: exclusive with Schema mode)
  // ==========================================================================

  /**
   * Set the builder to a scalar or untyped structural kind. `"object"` is
   * rejected because Rule 2 forbids it in Type mode; use `.fields()`.
   */
  scalar<
    S extends Exclude<
      FieldType,
      "object" | "enum" | "array" | "union" | "composite" | "record"
    >,
  >(
    type: S,
  ): SchemaBuilder<PrimitiveOf<S>, R, N> {
    this._enterTypeMode(type);
    return this as unknown as SchemaBuilder<PrimitiveOf<S>, R, N>;
  }

  /**
   * Inline enum (Rule 4 + Rule 20 Form 3). Values live on the builder and are
   * emitted both as `{ type: "enum", schema: { type: base, values } }` when
   * used as a field and as `{ type: base, values }` when used as a named
   * `NestedSchemaDefinition`.
   */
  values<V extends string | number>(
    vals: readonly V[],
    base: ScalarKind = "string",
  ): SchemaBuilder<V, R, N> {
    this._enterTypeMode("enum", base);
    this._values = vals.slice();
    this._schema = { type: base as InlineTypeKind, values: vals.slice() };
    return this as unknown as SchemaBuilder<V, R, N>;
  }

  /**
   * Array whose element type is `src`. If `src` is an unnamed scalar it is
   * inlined (`{ type: "string" }`); if it is structural or named it is
   * auto-referenced (`{ id }`). Rule 7: exactly one element source.
   */
  array<E extends InlineSource>(
    src: E,
  ): SchemaBuilder<InlineValue<E>[], R, N> {
    this._enterTypeMode("array");
    this._schema = toInline(src, this._deps);
    return this as unknown as SchemaBuilder<InlineValue<E>[], R, N>;
  }

  /**
   * Record (Rule 9: zero or one value source). With no argument the record
   * is untyped: `{ type: "record" }` and value type `Record<string, unknown>`.
   * With a source, the value type is inlined or referenced via `toInline`.
   */
  record(): SchemaBuilder<Record<string, unknown>, R, N>;
  record<E extends InlineSource>(
    src: E,
  ): SchemaBuilder<Record<string, InlineValue<E>>, R, N>;
  record<E extends InlineSource | undefined = undefined>(
    src?: E,
  ): SchemaBuilder<
    E extends undefined ? Record<string, unknown> : Record<string, InlineValue<E>>,
    R,
    N
  > {
    this._enterTypeMode("record");
    if (src !== undefined) this._schema = toInline(src, this._deps);
    return this as unknown as SchemaBuilder<
      E extends undefined
        ? Record<string, unknown>
        : Record<string, InlineValue<E>>,
      R,
      N
    >;
  }

  /**
   * Union (Rule 6: ≥2 named variants). Variants are forced to refs — a
   * scalar in a union must be named before it can participate, because the
   * meta-schema only accepts Form 2 (`SchemaReferenceArray`) for unions.
   */
  union<Vs extends readonly NamedSource[]>(
    variants: Vs,
  ): SchemaBuilder<TupleValues<Vs>[number], R, N> {
    if (variants.length < 2) {
      throw new Error("Rule 6: union requires ≥2 variants.");
    }
    this._enterTypeMode("union");
    this._schema = variants.map((v) => toRef(v, this._deps));
    return this as unknown as SchemaBuilder<TupleValues<Vs>[number], R, N>;
  }

  /**
   * Composite (Rule 5: ≥2 named variants, all object-like). Intersection
   * semantics: data must match every variant.
   */
  composite<Vs extends readonly NamedSource[]>(
    variants: Vs,
  ): SchemaBuilder<UnionToIntersection<TupleValues<Vs>[number]>, R, N> {
    if (variants.length < 2) {
      throw new Error("Rule 5: composite requires ≥2 variants.");
    }
    this._enterTypeMode("composite");
    this._schema = variants.map((v) => toRef(v, this._deps));
    return this as unknown as SchemaBuilder<
      UnionToIntersection<TupleValues<Vs>[number]>,
      R,
      N
    >;
  }

  // ==========================================================================
  // Field modifiers (Rule: return clones, never mutate `this`)
  // ==========================================================================

  /**
   * Mark the field required (Rule: `FieldDefinition.required = true`).
   * Returns a clone sharing `id`; the original builder is untouched.
   */
  required(v = true): SchemaBuilder<T, true, N> {
    const c = this._clone();
    c._flagRequired = v;
    return c as unknown as SchemaBuilder<T, true, N>;
  }

  /** Mark the field optional (the default). Returns a clone. */
  optional(): SchemaBuilder<T, false, N> {
    const c = this._clone();
    c._flagRequired = false;
    return c as unknown as SchemaBuilder<T, false, N>;
  }

  /**
   * Mark the field nullable (Rule: `FieldDefinition.nullable = true`).
   * `T` gains `null` in the inferred document type. Returns a clone.
   */
  nullable(v = true): SchemaBuilder<T, R, true> {
    const c = this._clone();
    c._flagNullable = v;
    return c as unknown as SchemaBuilder<T, R, true>;
  }

  /**
   * Attach a default value (Rule 15). `null` implies nullable. Primitives are
   * checked at definition time; structural defaults are checked by
   * `SchemaValidator.validate()` after `.build()`. Returns a clone.
   */
  default(v: null): SchemaBuilder<T, R, true>;
  default(v: T): SchemaBuilder<T, R, N>;
  default(v: T | null): SchemaBuilder<T, R, boolean> {
    const c = this._clone();
    if (v === null) {
      c._flagNullable = true;
      c._default = null;
    } else {
      // Primitive sanity check at definition time (Rule 15).
      if (this._mode === "type" && this._type && INLINE_KINDS.has(this._type)) {
        if (!matchesPrimitive(v, this._type)) {
          throw new Error(
            `Rule 15: default value does not match type "${this._type}".`,
          );
        }
      }
      c._default = v;
    }
    return c as unknown as SchemaBuilder<T, R, boolean>;
  }

  /** Mark the field unique (Rule 24; enforced at validation time). */
  unique(v = true): this {
    const c = this._clone();
    c._flagUnique = v;
    return c as unknown as this;
  }

  /** Mark the field deprecated. */
  deprecated(v = true): this {
    const c = this._clone();
    c._flagDeprecated = v;
    return c as unknown as this;
  }

  /** Human-readable description (emitted on both field and nested schema). */
  description(text: string): this {
    const c = this._clone();
    c._description = text;
    return c as unknown as this;
  }

  /** Arbitrary metadata (emitted on both field and nested schema). */
  metadata(value: unknown): this {
    const c = this._clone();
    c._metadata = value;
    return c as unknown as this;
  }

  // ==========================================================================
  // Emit: FieldDefinition (used by the parent's `fields` map)
  // ==========================================================================

  /**
   * @internal - Emit this builder as a `FieldDefinition` under `key` and
   * return the set of nested builders that must appear in `schemas`.
   *
   * Shape decisions:
   *  - Schema mode → `{ type: "object", schema: { id: self } }` (Rule 8).
   *  - Type mode   → `{ type: <kind>, schema: <inline form 3 or refs> }`.
   *    Inline enums are emitted as `{ type: "enum", schema: { type: base, values } }`.
   *  - Untyped record → `{ type: "record" }` with no `schema`.
   */
  _compile(key: string): {
    def: FieldDefinition;
    deps: Set<AnySchemaBuilder>;
  } {
    const def: FieldDefinition = {
      name: key,
      type: this._effectiveType(),
    };

    if (this._mode === "schema") {
      // Rule 8: object fields must reference a schema with `fields`.
      this._ensureNamed();
      def.schema = this.ref();
    } else if (this._schema !== undefined) {
      // Type mode: inline self's schema (Form 3, or refs for array/record/
      // union/composite). Named type-mode builders still inline here — the
      // `name` only matters for ref-use in element/variant positions.
      def.schema = this._schema;
    }

    if (this._flagRequired) def.required = true;
    if (this._flagNullable) def.nullable = true;
    if (this._flagUnique) def.unique = true;
    if (this._flagDeprecated) def.deprecated = true;
    if (this._default !== undefined) def.default = this._default;
    if (this._description !== undefined) def.description = this._description;
    if (this._metadata !== undefined) def.metadata = this._metadata;

    const deps = new Set<AnySchemaBuilder>();
    this._collectRefs(deps);
    // A named builder is always emitted into `schemas`, even if this field
    // inlined its shape — the name is a promise that a `NestedSchemaDefinition`
    // exists for external references.
    if (this.name || this._mode === "schema") deps.add(this);
    return { def, deps };
  }

  // ==========================================================================
  // Emit: NestedSchemaDefinition (used by the parent's `schemas` map)
  // ==========================================================================

  /** @internal - Emit this builder as a `NestedSchemaDefinition`. */
  _build(): NestedSchemaDefinition {
    if (this._mode === "unset") {
      throw new Error(
        `SchemaBuilder "${this.name ?? this.id}": cannot build an unset-mode builder. ` +
          `Call .fields() or a type-mode method first.`,
      );
    }
    this._ensureNamed();

    const out: NestedSchemaDefinition = { name: this.name! };
    if (this._description !== undefined) out.description = this._description;
    if (this._metadata !== undefined) out.metadata = this._metadata;
    if (this._default !== undefined) out.default = this._default;
    if (this._concrete !== undefined) out.concrete = this._concrete;

    if (this._mode === "schema") {
      if (this._fields.size > 0) {
        const fields: Record<string, FieldDefinition> = {};
        for (const [key, builder] of this._fields) {
          fields[uuid()] = builder._compile(key).def;
        }
        out.fields = fields;
      } else {
        // Rule 14's example permits `fields: {}` for object-mode schemas.
        out.fields = {};
      }
      if (this._constraints.size > 0) {
        const constraints: Record<string, Constraint> = {};
        for (const [name, rule] of this._constraints) {
          constraints[uuid()] = rule;
        }
        out.constraints = constraints;
      }
      if (this._indexes.size > 0) {
        const indexes: Record<string, IndexDefinition> = {};
        for (const [name, def] of this._indexes) {
          indexes[uuid()] = def;
        }
        out.indexes = indexes;
      }
      return out;
    }

    // Type mode.
    if (this._type === "enum" && this._values) {
      // Inline enum as a named nested schema:
      //   { name: "Status", type: "string", values: ["a", "b"] }
      out.type = this._baseType ?? "string";
      out.values = this._values;
      return out;
    }
    if (this._type) out.type = this._type;
    if (this._schema !== undefined) out.schema = this._schema;
    return out;
  }

  // ==========================================================================
  // Dependency closure
  // ==========================================================================

  /**
   * @internal - Add self and everything self depends on to `set`, deduping by
   * identity. Called by the parent's `build()` for every returned dep.
   */
  _collectNested(set: Set<AnySchemaBuilder>): void {
    if (set.has(this)) return;
    set.add(this);
    this._collectRefs(set);
  }

  /**
   * @internal - Add every schema-worthy builder reachable from this one,
   * *without* adding this builder itself. Field modifiers share the parent's
   * identity, so adding the current builder here would emit scalar fields as
   * nested schemas. Traverses both direct `_deps` and nested `.fields()`.
   */
  _collectRefs(set: Set<AnySchemaBuilder>): void {
    for (const dep of this._deps) dep._collectNested(set);
    for (const child of this._fields.values()) {
      if (child.name !== undefined || child._mode === "schema") {
        child._collectNested(set);
      }
      child._collectRefs(set);
    }
  }

  // ==========================================================================
  // Cloning (used only by field modifiers)
  // ==========================================================================

  /**
   * @internal - Deep-ish clone sharing `id`, structural state, and dependency
   * set by reference, but duplicating the field-usage flags. Used so that
   * `builder.required()` and `builder` can coexist without mutating each
   * other.
   */
  private _clone(): SchemaBuilder<T, R, N> {
    const c = new SchemaBuilder<T, R, N>();
    (c as any).id = this.id;
    c.name = this.name;
    (c as any)._mode = this._mode;
    (c as any)._type = this._type;
    (c as any)._schema = this._schema;
    (c as any)._values = this._values;
    (c as any)._baseType = this._baseType;
    (c as any)._fields = new Map(this._fields);
    (c as any)._constraints = new Map(this._constraints);
    (c as any)._indexes = new Map(this._indexes);
    (c as any)._deps = new Set(this._deps);
    (c as any)._flagRequired = this._flagRequired;
    (c as any)._flagNullable = this._flagNullable;
    (c as any)._flagUnique = this._flagUnique;
    (c as any)._flagDeprecated = this._flagDeprecated;
    (c as any)._default = this._default;
    (c as any)._description = this._description;
    (c as any)._metadata = this._metadata;
    (c as any)._concrete = this._concrete;
    return c;
  }
}

// ============================================================================
// TopLevelSchemaBuilder
// ============================================================================

/**
 * The top-level builder returned by `s.define()`. Emits `SchemaDefinition`
 * instead of `NestedSchemaDefinition` and carries a schema `version`.
 */
export class TopLevelSchemaBuilder<
  T extends Record<string, unknown> = Record<string, unknown>,
> extends SchemaBuilder<T> {
  private _version = "1.0.0";

  constructor(name: string, description?: string) {
    super({ mode: "schema" });
    this.name = name;
    if (description !== undefined) this._setDescription(description);
  }

  /** @internal - Set description without returning a clone. */
  private _setDescription(text: string): void {
    (this as any)._description = text;
  }

  version(v: string): this {
    this._version = v;
    return this;
  }

  fields<Fs extends Record<string, AnySchemaBuilder>>(
    spec: Fs,
  ): TopLevelSchemaBuilder<BuildDoc<Fs>> {
    super.fields(spec);
    return this as unknown as TopLevelSchemaBuilder<BuildDoc<Fs>>;
  }

  field<K extends string, F extends AnySchemaBuilder>(
    key: K,
    builder: F,
  ): TopLevelSchemaBuilder<T & BuildDoc<Record<K, F>>> {
    super.field(key, builder);
    return this as unknown as TopLevelSchemaBuilder<T & BuildDoc<Record<K, F>>>;
  }

  /**
   * Flatten this builder and its transitive nested schemas into a
   * `SchemaDefinition`. Field ids and nested schema keys are fresh UUIDs.
   */
  build(): BuiltSchema<T> {
    const fields: Record<string, FieldDefinition> = {};
    const nested = new Set<AnySchemaBuilder>();

    // Local access to the parent's private field map.
    for (const [key, builder] of (this as any)._fields as Map<string, AnySchemaBuilder>) {
      const { def, deps } = builder._compile(key);
      fields[uuid()] = def;
      for (const dep of deps) dep._collectNested(nested);
    }

    const schemas: Record<string, NestedSchemaDefinition> = {};
    for (const n of nested) {
      if (n === this) continue; // Top level is not a nested schema.
      schemas[n.id] = n._build();
    }

    const constraints: Record<string, Constraint> = {};
    for (const [name, rule] of ((this as any)._constraints as Map<string, Constraint>)) {
      constraints[uuid()] = rule;
    }
    const indexes: Record<string, IndexDefinition> = {};
    for (const [name, def] of ((this as any)._indexes as Map<string, IndexDefinition>)) {
      indexes[uuid()] = def;
    }

    const out: BuiltSchema<T> = {
      name: this.name!,
      version: this._version,
      ...((this as any)._description !== undefined && {
        description: (this as any)._description,
      }),
      fields,
      ...(Object.keys(constraints).length > 0 && { constraints }),
      ...(Object.keys(indexes).length > 0 && { indexes }),
      ...(Object.keys(schemas).length > 0 && { schemas }),
    };
    return out;
  }
}

// ============================================================================
// Primitive value matching (Rule 15, definition-time for scalars only)
// ============================================================================

function matchesPrimitive(value: unknown, type: FieldType): boolean {
  switch (type) {
    case "string":
      return typeof value === "string";
    case "number":
      return typeof value === "number" && !Number.isNaN(value);
    case "integer":
      return typeof value === "number" && Number.isInteger(value);
    case "decimal":
      return typeof value === "number" || typeof value === "string";
    case "boolean":
      return typeof value === "boolean";
    case "bytes":
      return value instanceof Uint8Array || Array.isArray(value);
    case "geometry":
      return (
        Array.isArray(value) &&
        value.every((row) => Array.isArray(row) && row.every((n) => typeof n === "number"))
      );
    case "unknown":
      return true;
    case "record":
      return value !== null && typeof value === "object" && !Array.isArray(value);
    default:
      // Structural / enum defaults cannot be checked without the schema
      // graph; defer to SchemaValidator.validate().
      return true;
  }
}

// ============================================================================
// Factory
// ============================================================================

/** Overloaded `s.record` helper (an object literal cannot hold signatures). */
function recordBuilder(): SchemaBuilder<Record<string, unknown>>;
function recordBuilder<E extends InlineSource>(
  src: E,
): SchemaBuilder<Record<string, InlineValue<E>>>;
function recordBuilder(src?: InlineSource): SchemaBuilder<any> {
  const b = new SchemaBuilder<any>();
  return src === undefined ? b.record() : b.record(src);
}

/**
 * The `s` factory. Every method returns a `SchemaBuilder` — the same class
 * regardless of whether the result will be used as a field, a named nested
 * schema, or an element/variant source.
 */
export const s = {
  // ----------------------------------------------------------------------
  // Scalars — start in Type mode, inline-able, namable via .named("X")
  // ----------------------------------------------------------------------

  string: (): SchemaBuilder<string> =>
    new SchemaBuilder<string>({ mode: "type", type: "string" }),

  number: (): SchemaBuilder<number> =>
    new SchemaBuilder<number>({ mode: "type", type: "number" }),

  integer: (): SchemaBuilder<number> =>
    new SchemaBuilder<number>({ mode: "type", type: "integer" }),

  decimal: (): SchemaBuilder<number | string> =>
    new SchemaBuilder<number | string>({ mode: "type", type: "decimal" }),

  boolean: (): SchemaBuilder<boolean> =>
    new SchemaBuilder<boolean>({ mode: "type", type: "boolean" }),

  bytes: (): SchemaBuilder<Uint8Array> =>
    new SchemaBuilder<Uint8Array>({ mode: "type", type: "bytes" }),

  geometry: (): SchemaBuilder<number[][]> =>
    new SchemaBuilder<number[][]>({ mode: "type", type: "geometry" }),

  unknown: (): SchemaBuilder<unknown> =>
    new SchemaBuilder<unknown>({ mode: "type", type: "unknown" }),

  // ----------------------------------------------------------------------
  // Enums — inline by default; nameable for reuse in arrays/unions
  // ----------------------------------------------------------------------

  /**
   * Inline enum (Rule 4). `vals` are the literal values; `base` is the
   * scalar type of the underlying values (default `"string"`). Used as a
   * field this emits `{ type: "enum", schema: { type: base, values: vals } }`
   * (Rule 20 Form 3). Named, it can be referenced from array/union.
   */
  enum: <V extends string | number>(
    vals: readonly V[],
    base: ScalarKind = "string",
  ): SchemaBuilder<V> =>
    new SchemaBuilder<V>().values(vals, base),

  /**
   * Enum field referencing a named enum-values builder. Emits
   * `{ type: "enum", schema: { id: <target> } }` as a field. Useful when
   * you want the same enum definition shared between several fields.
   */
  enumRef: <V extends string | number>(
    target: SchemaBuilder<V>,
  ): SchemaBuilder<V> => {
    if (!target.name) target._ensureNamed();
    const b = new SchemaBuilder<V>();
    (b as any)._enterTypeMode("enum");
    (b as any)._schema = { id: target.id };
    (b as any)._deps.add(target);
    return b;
  },

  // ----------------------------------------------------------------------
  // Structural — the four container kinds
  // ----------------------------------------------------------------------

  /**
   * Array (Rule 7: exactly one element source). If the source is an unnamed
   * scalar it is inlined; if it is a named or structural builder it is
   * referenced. `s.array(s.string())` → `{ type: "array", schema: { type: "string" } }`;
   * `s.array(s.array(s.string()))` → auto-lifts the inner array.
   */
  array: <E extends InlineSource>(
    src: E,
  ): SchemaBuilder<InlineValue<E>[]> =>
    new SchemaBuilder<InlineValue<E>[]>().array(src),

  /**
   * Record (Rule 9: zero or one value source). With no argument the record
   * is untyped: `{ type: "record" }`, value type `Record<string, unknown>`.
   */
  record: recordBuilder,

  /**
   * Union (Rule 6: ≥2 named variants). Each variant is converted to a
   * `{ id }` ref; unnamed structurals are auto-named.
   */
  union: <Vs extends readonly NamedSource[]>(
    variants: Vs,
  ): SchemaBuilder<TupleValues<Vs>[number]> =>
    new SchemaBuilder<TupleValues<Vs>[number]>().union(variants),

  /**
   * Composite (Rule 5: ≥2 named variants, all object-like). Intersection
   * semantics.
   */
  composite: <Vs extends readonly NamedSource[]>(
    variants: Vs,
  ): SchemaBuilder<UnionToIntersection<TupleValues<Vs>[number]>> =>
    new SchemaBuilder<UnionToIntersection<TupleValues<Vs>[number]>>().composite(
      variants,
    ),

  // ----------------------------------------------------------------------
  // Object (Schema mode, Rule 2)
  // ----------------------------------------------------------------------

  /**
   * Start a Schema-mode builder. `s.object()` alone is an empty object —
   * populate it with `.fields({...})`. Once populated, using the builder as
   * a field emits `{ type: "object", schema: { id: <self> } }` (Rule 8).
   *
   * Because fields are added via `.fields()`, no `s.object(builder)` form
   * exists — pass the builder directly where a field is expected.
   */
  object: (): SchemaBuilder<Record<string, unknown>> =>
    new SchemaBuilder<Record<string, unknown>>({ mode: "schema" }),

  // ----------------------------------------------------------------------
  // Top level
  // ----------------------------------------------------------------------

  define: (name: string, description?: string): TopLevelSchemaBuilder =>
    new TopLevelSchemaBuilder(name, description),

  // ----------------------------------------------------------------------
  // Shape operations (operate on BuiltSchema, not builders)
  // ----------------------------------------------------------------------

  /** Produce a schema containing only the named top-level fields. */
  pick<B extends BuiltSchema<any>, const K extends string>(
    original: B,
    meta: ShapeMeta,
    fields: readonly K[],
  ): BuiltSchema<PickDoc<InferType<B>, K>> {
    return pickSchema(original, meta, fields) as BuiltSchema<
      PickDoc<InferType<B>, K>
    >;
  },

  /** Complement of `s.pick`. */
  omit<B extends BuiltSchema<any>, const K extends string>(
    original: B,
    meta: ShapeMeta,
    fields: readonly K[],
  ): BuiltSchema<OmitDoc<InferType<B>, K>> {
    return omitSchema(original, meta, fields) as BuiltSchema<
      OmitDoc<InferType<B>, K>
    >;
  },

  /** Merge schemas whose field sets are disjoint. */
  compose<const Ss extends readonly BuiltSchema<any>[]>(
    meta: ComposeMeta,
    ...sources: Ss
  ): BuiltSchema<ComposeDocs<Ss>> {
    return composeSchemas(meta, sources) as BuiltSchema<ComposeDocs<Ss>>;
  },
} as const;
