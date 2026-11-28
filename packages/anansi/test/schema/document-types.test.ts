// Public document shape types: InferType yields user fields; Document and
// DocumentModel add the system fields injected by the Go document layer.

import { describe, it, expect } from "bun:test";
import {
  s,
  type Document,
  type DocumentModel,
  type InferType,
  type SystemMetadata,
} from "../../src/index.ts";

const builder = s.define("User").fields({
  name: s.string().required(),
});

type User = InferType<typeof builder>;
type UserDocument = Document<User>;

const persisted: UserDocument = {
  name: "Ada",
  _id_: "019f40650a3d7ea1bc46bbaeed4bfd6d",
  _metadata_: {
    version: 1,
    created: "1730000000000000000",
    updated: "1730000000000000000",
    checksum: "sha256",
  },
};

// @ts-expect-error persisted documents require system fields
const userOnly: UserDocument = { name: "Ada" };

// Matches the requested public formula exactly.
type DocumentAlias<
  T extends Record<string, any>,
  Metadata extends Record<string, any> = Record<string, any>,
> = T & DocumentModel<Metadata>;

const viaAlias: DocumentAlias<User> = persisted;
const viaExport: Document<User> = viaAlias;

type TenantMeta = { tenant: string };
type TenantDocument = Document<User, TenantMeta>;

const withTenant: TenantDocument = {
  ...persisted,
  _metadata_: { ...persisted._metadata_, tenant: "acme" },
};

// @ts-expect-error tenant is required by the metadata extension
const missingTenant: TenantDocument = persisted;

const systemOnly: DocumentModel<TenantMeta> = persisted._metadata_
  ? {
      _id_: persisted._id_,
      _metadata_: { ...persisted._metadata_, tenant: "acme" },
    }
  : null!;

const metaShape: SystemMetadata = persisted._metadata_;

describe("document shape types", () => {
  it("models user fields plus _id_ and _metadata_", () => {
    expect(persisted.name).toBe("Ada");
    expect(persisted._id_).toHaveLength(32);
    expect(persisted._metadata_.version).toBe(1);
    expect(userOnly).toBeDefined();
    expect(metaShape.checksum).toBe("sha256");
    expect(viaExport._id_).toBe(persisted._id_);
  });

  it("allows provider-defined metadata keys", () => {
    expect(withTenant._metadata_.tenant).toBe("acme");
    expect(missingTenant).toBeDefined();
    expect(systemOnly._metadata_.tenant).toBe("acme");
  });
});
