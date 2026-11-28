// Schema builder: the unified SchemaBuilder, dependency collection, pure field
// modifiers, validation shape, and the pick/omit/compose projections.

import { describe, it, expect } from "bun:test";
import { s, SchemaBuilder, type InferType } from "../../src/schema/builder.ts";
import { SchemaValidator } from "../../src/validation/schema-validator.ts";
import type { FieldDefinition, SchemaDefinition } from "../../src/schema/generated.ts";

function fields(schema: SchemaDefinition): FieldDefinition[] {
  return Object.values(schema.fields ?? {});
}

function names(schema: SchemaDefinition): string[] {
  return fields(schema).map((f) => f.name).sort();
}

describe("SchemaBuilder", () => {
  it("uses one class for fields, named types, and top-level schemas", () => {
    expect(s.string()).toBeInstanceOf(SchemaBuilder);
    expect(s.array(s.string())).toBeInstanceOf(SchemaBuilder);
    expect(s.object()).toBeInstanceOf(SchemaBuilder);
    expect(s.define("x")).toBeInstanceOf(SchemaBuilder);
  });

  it("emits named object references and collects nested dependencies", async () => {
    const address = s.object().named("address").fields({
      street: s.string().required(),
      city: s.string().default("Nairobi"),
    });
    const schema = s.define("user").fields({
      id: s.string().required(),
      addresses: s.array(address).required(),
    }).build();

    expect(names(schema)).toEqual(["addresses", "id"]);
    const addressField = fields(schema).find((f) => f.name === "addresses")!;
    const addressId = (addressField.schema as { id: string }).id;
    expect(schema.schemas?.[addressId]?.name).toBe("address");
    expect(Object.keys(schema.schemas ?? {})).toHaveLength(1);
    expect(await SchemaValidator.validate(schema)).toEqual([]);
  });

  it("collects every union and composite variant", async () => {
    const a = s.object().named("a").fields({ a: s.string() });
    const b = s.object().named("b").fields({ b: s.integer() });
    const schema = s.define("sums").fields({
      either: s.union([a, b]),
      both: s.composite([a, b]),
    }).build();

    expect(Object.keys(schema.schemas ?? {})).toHaveLength(2);
    for (const field of fields(schema)) {
      expect(Array.isArray(field.schema)).toBe(true);
      expect((field.schema as unknown[]).length).toBe(2);
    }
    expect(await SchemaValidator.validate(schema)).toEqual([]);
  });

  it("auto-names structural kinds used as element or value sources", async () => {
    const schema = s.define("nested").fields({
      matrix: s.array(s.array(s.string())),
      lookup: s.record(s.array(s.integer())),
    }).build();

    for (const name of ["matrix", "lookup"]) {
      const field = fields(schema).find((f) => f.name === name)!;
      const id = (field.schema as { id: string }).id;
      expect(schema.schemas?.[id]?.type).toBe("array");
    }
    expect(Object.keys(schema.schemas ?? {})).toHaveLength(2);
    expect(await SchemaValidator.validate(schema)).toEqual([]);
  });

  it("inlines enums by default and reuses named enum refs", async () => {
    const status = s.enum(["draft", "live"]).named("status");
    const schema = s.define("posts").fields({
      inline: s.enum(["a", "b"]),
      current: s.enumRef(status),
      history: s.array(status),
    }).build();

    const inline = fields(schema).find((f) => f.name === "inline")!;
    expect(inline.schema).toEqual({ type: "string", values: ["a", "b"] });
    const current = fields(schema).find((f) => f.name === "current")!;
    expect(current.schema).toEqual({ id: status.id });
    expect(Object.keys(schema.schemas ?? {})).toHaveLength(1);
    expect(await SchemaValidator.validate(schema)).toEqual([]);
  });

  it("applies chainable modifiers", () => {
    const field = s.string()
      .required()
      .nullable()
      .default(null)
      .description("optional label")
      .deprecated()
      .unique()
      .metadata({ internal: true });
    const schema = s.define("mods").field("label", field).build();
    const out = fields(schema)[0]!;

    expect(out).toMatchObject({
      name: "label",
      type: "string",
      required: true,
      nullable: true,
      default: null,
      description: "optional label",
      deprecated: true,
      unique: true,
      metadata: { internal: true },
    });
  });

  it("emits top-level constraints and indexes", async () => {
    const schema = s.define("indexed")
      .fields({ id: s.string().required() })
      .constraint("c_id", { predicate: "not_empty", fields: ["id"] })
      .index("i_id", { type: "normal", fields: ["id"] })
      .build();

    expect(Object.values(schema.constraints ?? {})).toHaveLength(1);
    expect(Object.values(schema.indexes ?? {})).toHaveLength(1);
    expect(await SchemaValidator.validate(schema)).toEqual([]);
  });

  it("keeps field modifiers pure", () => {
    const base = s.string();
    const required = base.required();
    expect(base._compile("a").def.required).toBeUndefined();
    expect(required._compile("a").def.required).toBe(true);
  });

  it("rejects mode conflicts and invalid arities at definition time", () => {
    expect(() => s.union([s.string()])).toThrow(/≥2 variants/);
    expect(() => s.composite([s.string()])).toThrow(/≥2 variants/);
    expect(() => s.string().fields({ x: s.string() })).toThrow(/Rule 2/);
    expect(() => s.object().fields({ x: s.string() }).array(s.string())).toThrow(/Rule 2/);
  });
});

describe("s.pick / s.omit / s.compose", () => {
  const address = s.object().named("address").fields({ street: s.string() });
  const base = s.define("base").fields({
    id: s.string().required(),
    address,
    note: s.string(),
  }).build();

  it("picks fields and carries only reachable nested schemas", () => {
    const picked = s.pick(base, { name: "picked" }, ["id", "address"]);
    expect(names(picked)).toEqual(["address", "id"]);
    expect(Object.keys(picked.schemas ?? {})).toHaveLength(1);
    expect(picked.name).toBe("picked");
  });

  it("omits fields and rejects unknown names", () => {
    const omitted = s.omit(base, { name: "omitted" }, ["note"]);
    expect(names(omitted)).toEqual(["address", "id"]);
    expect(() => s.pick(base, { name: "x" }, ["missing"])).toThrow(/does not exist/);
    expect(() => s.omit(base, { name: "x" }, ["missing"])).toThrow(/does not exist/);
  });

  it("composes disjoint schemas and fails fast on name conflicts", () => {
    const left = s.define("left").fields({ a: s.string() }).build();
    const right = s.define("right").fields({ b: s.string() }).build();
    expect(names(s.compose({ name: "joined" }, left, right))).toEqual(["a", "b"]);

    const clash = s.define("clash").fields({ a: s.integer() }).build();
    expect(() => s.compose({ name: "bad" }, left, clash)).toThrow(/declared by both/);
  });

  it("rejects composing the same schema twice", () => {
    expect(() => s.compose({ name: "twice" }, base, base)).toThrow(/declared by both/);
  });
});

// --- compile-time builder inference -----------------------------------------

const BUILDER = s.define("typed").fields({
  id: s.string().required(),
  age: s.integer().nullable(),
  tags: s.array(s.string()),
  address: s.object().named("address").fields({ city: s.string().required() }),
});

type BuilderDocument = InferType<typeof BUILDER>;

const builderGood: BuilderDocument = {
  id: "x",
  age: null,
  tags: ["a"],
  address: { city: "Nairobi" },
};
// @ts-expect-error id is required
const builderMissingId: BuilderDocument = { age: 1, address: { city: "Nairobi" } };
const builderBadAge: BuilderDocument = {
  id: "x",
  // @ts-expect-error age is number | null
  age: "nope",
  address: { city: "Nairobi" },
};
// @ts-expect-error address.city is required
const builderBadNested: BuilderDocument = { id: "x", address: {} };

describe("InferType", () => {
  it("keeps required, optional, nullable, and nested fields distinct", () => {
    expect(builderGood.id).toBe("x");
    expect(builderMissingId).toBeDefined();
    expect(builderBadAge).toBeDefined();
    expect(builderBadNested).toBeDefined();
  });
});
