/**
 * Document shape types.
 *
 * A builder-derived type (see `InferType`) describes only user-defined fields.
 * Persisted Anansi documents additionally carry system fields injected by the
 * Go layer: a UUIDv7 `_id_` and a `_metadata_` block. These types model that
 * full document shape on the TypeScript side.
 */

/** Framework-managed keys inside `_metadata_`. */
export interface SystemMetadata {
  /** Schema/document version counter (optimistic-lock token). */
  version: number;
  /** Creation timestamp, as declared by the default metadata schema. */
  created: string;
  /** Last-update timestamp. */
  updated: string;
  /** SHA-256 integrity hash computed by the document layer. */
  checksum: string;
  /** Optional signature, present only for signed documents. */
  signature?: string;
}

/**
 * The system-field portion of a persisted document, without user fields.
 * `Metadata` adds provider-defined metadata keys on top of the reserved ones.
 */
export type DocumentModel<
  Metadata extends Record<string, any> = Record<string, any>,
> = {
  _id_: string;
  _metadata_: SystemMetadata & Metadata;
};

/** A persisted document: user fields plus system fields. */
export type Document<
  T extends Record<string, any>,
  Metadata extends Record<string, any> = Record<string, any>,
> = T & DocumentModel<Metadata>;
