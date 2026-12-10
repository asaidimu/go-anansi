# TODO Index

Entry point for work tracked under `todo/`. State folders:

- `active/` — workstreams partially landed or currently in progress.
- `pending/` — planned or captured work not yet started (or only open follow-ups).
- `done/` — completed work kept for reference and history.
- `investigation/` — potential features under investigation / design proposals.

Status markers: `[ ]` planned · `[-]` in progress · `[*]` done · `[=]` skipped · `[X]` blocked.

## Current focus

- `active/schema_encoding.md` — RFC schema-encoding v1.2 spec is Final; the binary
  codec is implemented on branch `feat/schema-binary-encoding` but still needs
  integration into `main` (see `investigation/schema-encoding/`). The related
  `pending/schema-registry.md` migration depends on it.
- Remaining bundle `go-anansi-containervm.bundle` in the repo root is still
  unreviewed (see `investigation/containervm-performance/`).

## Active

| Status | Document | Summary |
|---|---|---|
| `[-]` | [active/schema_encoding.md](./active/schema_encoding.md) | Schema binary encoding spec v1.2 (Final); codec implemented on a feature branch, not yet merged. |

## Pending

| Status | Document | Summary |
|---|---|---|
| `[ ]` | [pending/monorepo-decomposition.md](./pending/monorepo-decomposition.md) | Split go-anansi into independently valuable modules (plan, not started). |
| `[ ]` | [pending/query-engine-overhaul.md](./pending/query-engine-overhaul.md) | Make `core/query` externally configurable; collapse the pre-partitioning path (open item). |
| `[ ]` | [pending/schema-registry.md](./pending/schema-registry.md) | Byte-backed `CompiledSchema` on `bits.Registry[K, T]`; aligns with the schema-encoding spec. |
| `[ ]` | [pending/container-validator-trial.md](./pending/container-validator-trial.md) | Ledger of bugs from the reverted container-validator attempt, to redo from a clean baseline. |

## Done

| Status | Document | Summary |
|---|---|---|
| — | _(none yet)_ | Completed work will be moved here from `active/`. |

## Investigation

| Status | Document | Summary |
|---|---|---|
| `[ ]` | [investigation/anansi_encoding.md](./investigation/anansi_encoding.md) | Anansi binary wire-format spec v1.0 (Dense/Sparse/Batch). |
| `[ ]` | [investigation/badgerdb_interactor.md](./investigation/badgerdb_interactor.md) | Make BadgerDB the default interactor (draft for review; nothing implemented). |
| `[ ]` | [investigation/QUERYLANG.md](./investigation/QUERYLANG.md) | Natural-language query grammar mapping to the JSON Query DSL. |
| `[ ]` | [investigation/Questions.md](./investigation/Questions.md) | 100 calculus-driven robustness questions for go-anansi. |
| `[ ]` | [investigation/search.md](./investigation/search.md) | Pluggable full-text search proposal (dual-cursor architecture). |
| `[ ]` | [investigation/bundle-application/](./investigation/bundle-application/) | Notes for applying the (now integrated) `go-anansi`/`hestia` git bundles. |
| `[ ]` | [investigation/schema-encoding/](./investigation/schema-encoding/) | RFC schema-encoding v1.2 technical report (implementation not yet in `main`). |
| `[ ]` | [investigation/containervm-performance/](./investigation/containervm-performance/) | ContainerVM vs map-lane performance report (bundle still unreviewed). |
| `[ ]` | [investigation/struct-serialization/](./investigation/struct-serialization/) | Struct-level serialization feasibility report + independent validation. |
| `[ ]` | [investigation/validation-engine/](./investigation/validation-engine/) | SparseContainer + plan-driven validation spec (proposal). |
| `[ ]` | [investigation/schema-registry/](./investigation/schema-registry/) | Manifest-driven singleton schema registry RFC (draft). |
