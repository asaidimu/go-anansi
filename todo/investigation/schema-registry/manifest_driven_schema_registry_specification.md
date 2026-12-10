---
title: Manifest-Driven Singleton Schema Registry
description: "Formal definitions, architectural invariants, identifier bit-packing, arena storage contract, and per-namespace manifest reconciliation protocol."
rfcStatus: draft
rfcId: schema-registry
---

**Version:** 2.0  
**Status:** Draft  
**Scope:** Distributed Schema Identity, Manifest Allocation Authority, Singleton Runtime Projection, Arena Storage Lifecycle, and Reconciliation

---

## 1. Executive Summary & Architectural Rationale

In high-throughput RPC and storage engines, compiled schema metadata must be resolved on the hot path with deterministic latency, compact wire/header footprints, and zero garbage-collection (GC) pointer scanning. Using compact fixed-width integers (such as an 8-bit family ID or 24-bit handle ID block) directly as global schema identifiers introduces two systemic failure modes in distributed systems:

1. **Identity Conflation:** If a schema's canonical identity is coupled to its compact wire address, exposing that schema across multiple subsystems (e.g., persisting in a Storage engine while serving over an RPC router) or migrating it across namespaces alters its identity.
2. **Uncoordinated Allocation Collisions:** Assigning compact slots via local counters or hashing canonical names into small bit-spaces (`8` to `24` bits) produces silent overwrites, while requiring synchronous distributed consensus on every read or local registration destroys hot-path throughput.

This architecture resolves both problems by separating **authoritative allocation** from **runtime projection**:

* **Manifests (Authoritative Allocation):** Immutable, ancestry-linked declarations owned by a specific domain namespace. A manifest binds canonical schema families to compact local addresses, maintains append-only revision histories, enforces reservations, and records permanent tombstones.
* **Singleton `SchemaRegistry` (Runtime Projection):** A single process-wide, lock-free read-optimized projection engine that consumes manifests across all namespaces, reconciles state transitions, and materializes compiled schema binaries into `1 + N` shared, contiguous byte arenas indexed by packed 32-bit `SchemaKey`s and process-local 64-bit `Handle`s.

---

## 2. Formal Definitions & Domain Model

To avoid overloaded terminology, implementations **must** adhere to the following strict definitions:

| Term | Formal Definition |
| :--- | :--- |
| **Canonical Schema** | The logical, domain-independent definition of a data structure (e.g., `Product` at semantic version `2.3.4`), identified independently of any storage or transport slot assignment. |
| **Schema Family** | A named, evolving lineage of Canonical Schemas sharing a stable canonical `FamilyID` (e.g., `"Product"`). |
| **Compiled Schema** | An immutable, deterministic binary artifact produced by compiling a single version of a Canonical Schema according to the Anansi Schema Binary Encoding specification (`schema-encoding.md`), identified by a content/artifact `CompiledID`. |
| **Registry Class** | A functional infrastructure subsystem with distinct operational constraints (`storage`, `rpc`, `event`). A Schema Family may participate in multiple Registry Classes simultaneously. |
| **Registry Namespace (`RegistryID`)** | An 8-bit (`0..255`) administrative partition within the singleton `SchemaRegistry`. Each `(RegistryClass, RegistryID)` pair defines an isolated allocation namespace governed by exactly one active Manifest lineage. |
| **Manifest** | An immutable, revisioned control-plane document acting as the sole allocation authority for one `(RegistryClass, RegistryID)` namespace. |
| **Singleton `SchemaRegistry`** | The single process-wide runtime service (`SchemaRegistry[T]`) that holds active manifests for all namespaces, maintains an atomic `SchemaKey` lookup table, and manages `1 + N` shared Storage Arenas. |
| **Storage Arena (`Registry[K, T]`)** | A self-contained, snapshot-isolated memory slab consisting of a binary slot header (up to `65,535` live slots) and a contiguous `[]byte` payload buffer (up to `4 GiB`), shared across namespaces inside the singleton. |

---

## 3. Cardinality, Ownership & Address Portability

### 3.1. Structural Hierarchy & Cardinality

```
Canonical Schema Family ("Product")
        │
        ├── Storage Class ──► Manifest (Class=storage, RegistryID=2, Rev=14)
        │                           │ (projects into)
        └── RPC Class     ──► Manifest (Class=rpc,     RegistryID=1, Rev=9)
                                    │ (projects into)
                                    ▼
                    ┌───────────────────────────────┐
                    │   Singleton SchemaRegistry    │
                    │  - activeManifests[NS]        │
                    │  - atomic lookupSnapshot      │
                    │    (SchemaKey -> ArenaLoc)    │
                    └───────┬───────────────┬───────┘
                            │               │
                            ▼               ▼
                      ┌──────────┐    ┌──────────┐
                      │ Arena 0  │    │ Arena N  │  (1 + N Shared Slabs)
                      │ header   │    │ header   │
                      │ data[]   │    │ data[]   │
                      └──────────┘    └──────────┘
```

1. **Process Singleton (`1` per process):** Exactly one `SchemaRegistry[T]` instance exists per process, multiplexing all `RegistryClass`es and `RegistryID`s.
2. **Namespace Ownership (`1:1` Manifest Lineage per Namespace):** Each `(RegistryClass, RegistryID)` namespace is governed by exactly one linear `Manifest` revision chain.
3. **Single-Manifest Membership per Class:** Within a given `RegistryClass` and routing domain, a Schema Family (`FamilyID`) **must** belong to at most one Manifest. This makes manifest selection deterministic and prevents competing slot allocations.
4. **Globally Unique `RegistryID` Partitioning (Recommended):** Because `SchemaKey` (`uint32`) encodes `RegistryID` (`8b`) without `RegistryClass`, `RegistryID` ranges (`0..255`) **should** be partitioned disjointly across classes (e.g., `0..63` for `storage`, `64..191` for `rpc`, `192..255` for `event`). If overlapping `RegistryID`s across classes are required, 2 bits of `RegistryClass` **must** be packed into bits `26..27` of `SchemaKey`.

### 3.2. Wire-Portable vs. Process-Local Identifiers

Implementations **must** strictly separate portable cross-node identifiers from node-local memory locators:

* **Wire-Portable (`SchemaKey` or `(RegistryID, Packed 24-bit ID)`):** Safe to transmit across RPC headers, persist in storage block headers, and share across nodes. Every node reconciling the same Manifest resolves a `SchemaKey` to the exact same Compiled Schema payload.
* **Process-Local (`ArenaLocation{arenaIdx, Handle}`):** Strictly local to a single process and snapshot. Because `Handle` embeds a 16-bit arena slot index (`Offset`) and does not encode `arenaIdx`, **a raw `Handle` must never be transmitted across process or network boundaries as a global reference**.

---

## 4. Identifier & Bit-Packing Specification

### 4.1. Logical Identity Components (32-Bit Space)

| Component | Width | Range | Location | Semantics |
| :--- | :--- | :--- | :--- | :--- |
| **Registry ID** | 8 bits | `0..255` | `SchemaKey` only (external to `Handle`) | Identifies the owning registry namespace. |
| **Schema ID** | 8 bits | `0..255` | `SchemaKey` & `Handle` ID block | Compact family address assigned by the namespace Manifest. |
| **Epoch** | 2 bits | `0..3` | `SchemaKey` & `Handle` ID block | History address epoch for version rollover. |
| **Version** | 8 bits | `0..255` | `SchemaKey` & `Handle` ID block | Compact history index within the current epoch. |
| **Compression** | 1 bit | `0..1` | `Handle` ID block only | `0` = uncompressed payload sections; `1` = compressed sections. |
| **Header Extension** | 2 bits | `0..3` | `Handle` ID block only | Header word count (`1` = 16B default, `2` = 24B, `3` = 32B). |
| **Reserved** | 3 bits | `0` | `Handle` ID block only | Must be zero; reserved for future runtime/wire flags. |

### 4.2. `SchemaKey` (Packed `uint32`)

`SchemaKey` is the canonical 32-bit lookup coordinate inside the singleton `SchemaRegistry`:

```
 31       26 25       18 17       10 9     8 7         0
+-----------+-----------+-----------+-------+-----------+
| Reserved  | Registry  | Schema    | Epoch | Version   |
|   (6b)    |  ID (8b)  |  ID (8b)  | (2b)  |   (8b)    |
+-----------+-----------+-----------+-------+-----------+
```

* **Bit Extraction:**
  * `Version = uint8(k & 0xFF)`
  * `Epoch = uint8((k >> 8) & 0x3)`
  * `SchemaID = uint8((k >> 10) & 0xFF)`
  * `RegistryID = uint8((k >> 18) & 0xFF)`
* **Collision Immunity:** `SchemaRegistry` indexes the full 32-bit `SchemaKey` in `byKey`, guaranteeing zero hash-truncation collisions between distinct schema versions or families.

### 4.3. `Handle` (Packed `uint64`) & Slot Indirection

Each entry stored inside a Storage Arena is addressed by a 64-bit `Handle` paired with a `HandleSpec` configured with `lengthBits = 24`:

```
 63                  40 39                  16 15                 0
+----------------------+----------------------+--------------------+
|    ID Block (24b)    |    Length (24b)      | Slot Offset (16b)  |
+----------------------+----------------------+--------------------+
```

The 24-bit **ID Block** packs:

```
 23   21 20   19 18   17   16 15        8 7         0
+-------+-------+----+-------+-----------+-----------+
| Resv  | Hdr   |Comp| Epoch |  Version  | Schema ID |
| (3b)  | Ext   |(1b)| (2b)  |   (8b)    |   (8b)    |
|       | (2b)  |    |       |           |           |
+-------+-------+----+-------+-----------+-----------+
```

#### Rationale for Slot Indirection Over Raw Pointers
1. **Relocation Without Handle Invalidation:** Bits `0..15` encode a **header slot index** (`0..65,534`), not a byte offset. The arena header maps that slot index to a **32-bit byte offset** (`0..4 GiB`) in `snap.data`. Compaction can slide byte slices and update the header slot while existing `Handle`s remain valid.
2. **Zero GC Pointer Scanning:** Payloads live in flat `[]byte` buffers and handles are scalar `uint64`s, eliminating per-schema heap pointers during Go GC mark cycles.
3. **Lock-Free Atomic Reads:** Readers load `atomic.Pointer[snapshot]` without mutexes and slice immutable byte ranges safely.

---

## 5. Storage Arena Internals, Construction & Maintenance

Each Storage Arena (`Registry[K, T]`) is an append-mostly, copy-on-write byte slab backing the singleton.

### 5.1. Binary Header Layout

The arena `header` (`[]byte`) is an array of little-endian `uint64` words:

* **Prefix Words (`Words 0..2`, 24 bytes):**
  * **Word 0:** Prefix word count minus 1 (`bits 0..1`), header format version (`bits 2..9`), and `ConfiguredLengthBits()` (`bits 10..17`).
  * **Word 1:** `LiveCount` (`bits 0..31`) and intrusive free-list head `FreeHead` (`bits 32..63`, initialized to `0xFFFFFFFF`).
  * **Word 2:** `SlotCount` (`bits 0..31`, total allocated slot entries).
* **Slot Directory (`Words 3..3+SlotCount-1`, 8 bytes per slot):**
  * **Bits `0..31` (`offsetOrNext`):** Byte offset into `snap.data` when alive; next free slot index when freed.
  * **Bits `32..62` (`generation`):** 31-bit monotonic counter incremented on free to prevent ABA stale reads.
  * **Bit `63` (`alive`):** `1` if live; `0` if free.

### 5.2. Structurally Shared Snapshot State

Each arena atomically publishes immutable `snapshot` instances containing:
* `data []byte`: Contiguous payload buffer (maximum `4 GiB - 1`).
* `header []byte`: Prefix words + 8-byte slot directory.
* `entries *persistentEntries`: Paged array (`256` `Handle`s/page) with copy-on-write page cloning.
* `slotToEntry *persistentSlotToEntry`: Paged array (`256` `int32`s/page) mapping slot index $\rightarrow$ dense `entries` position.
* `idIndex *idTable`: Open-addressed hash table with tombstone tracking and automatic rehashing at `compactionThreshold` (default `256`).
* `holes []hole`: Free byte spans `{offset, length}` available for first-fit reuse.

### 5.3. Construction & Operational Contract

1. **Singleton Initialization (`NewSchemaRegistry`):**
   * Configures `HandleSpec` with `lengthBits = 24` (`16 MiB` maximum single schema payload, `24-bit` ID space).
   * Eagerly initializes **Arena 0** and an empty atomic `lookupSnapshot`. Additional arenas (`1..N`) are allocated lazily only when all existing arenas hit capacity (`65,535` live slots or `4 GiB` data).
   * Sets `DefragmentationPeriod = 0` by default. Because Compiled Schemas projected from immutable Manifests are never deleted in normal operation, disabling background defragmentation eliminates background timer goroutines and copy churn.
2. **Boundary Guardrails:**
   * **Slot Cap:** `allocSlot` **must** cap `SlotCount` at `65,535` (`MaxOffset - 1`) so a 16-bit `Handle.Offset()` (`0..65,535`) never wraps `65,536` to slot `0`.
   * **Exact Key Probing:** `idTable` inside each arena **must** verify full key equality (`t.keys[i] == key`) during open-address probing rather than relying solely on a masked 24-bit ID, preventing silent eviction on hash collisions.
3. **Maintenance & Observability Operations:**
   * **`Clone()`:** $O(1)$ snapshot share for dry-run reconciliation or isolated read forks.
   * **`Export()` / `Import()`:** Serializes/hydrates an arena using the `ANR1` binary frame (`[Magic "ANR1" (4B)] [NumEntries uint32] [DataLen uint32] [Handles...] [Data...]`).
   * **`Stats()`:** Exposes per-arena `Entries`, `Holes`, `DataBytes`, `WastedBytes`, `HeaderBytes`, `FreeSlots`, `IDIndexEntries`, `Tombstones`, `Compactions`, and `Defragments`.
   * **`Close()`:** Terminates any active background defragmentation workers cleanly during process shutdown.

---

## 6. Manifest Structure & Reconciliation Protocol

### 6.1. Manifest Data Model

```go
type RegistryClass string

const (
	ClassStorage RegistryClass = "storage"
	ClassRPC     RegistryClass = "rpc"
	ClassEvent   RegistryClass = "event"
)

type NamespaceKey struct {
	Class      RegistryClass
	RegistryID uint8
}

type RevisionEntry struct {
	Epoch           uint8       // 0..3
	Version         uint8       // 0..255 (compact history index)
	SemanticVersion string      // e.g., "2.3.4"
	CompiledID      string      // canonical artifact identifier
	Flags           SchemaFlags // Compression, HeaderExt, Reserved
}

type FamilyAllocation struct {
	FamilyID  string          // canonical schema family identity (e.g., "Product")
	SchemaID  uint8           // compact slot (0..255) within RegistryID
	Revisions []RevisionEntry // strictly append-only history
}

type Manifest struct {
	ManifestID     string
	RegistryClass  RegistryClass
	RegistryID     uint8
	Revision       uint64
	ParentRevision uint64 // 0 for initial manifest revision

	Allocations  map[string]FamilyAllocation // keyed by canonical FamilyID
	Reservations map[uint8]string           // SchemaID -> reservation note
	Tombstones   map[uint8]string           // SchemaID -> permanent retirement reason
}
```

### 6.2. Per-Namespace Reconciliation Algorithm

When the singleton `SchemaRegistry` receives a manifest revision `next`:

1. **Namespace Lookup & Ancestry Validation:**
   * Acquire `sr.mu` and locate `current = sr.activeManifests[NamespaceKey{next.RegistryClass, next.RegistryID}]`.
   * If `current == nil`, require `next.ParentRevision == 0`.
   * If `next.Revision == current.Revision`, verify `next.ManifestID == current.ManifestID` and return idempotently.
   * Require `next.ParentRevision == current.Revision`; otherwise fail with `ErrManifestDiverged` (signaling missed intermediate revisions or a split-brain history).
2. **Monotonicity, Reservation & Tombstone Enforcement:**
   * Every `SchemaID` in `current.Tombstones` **must** remain in `next.Tombstones` and **must not** appear in `next.Allocations` or `next.Reservations`.
   * No active `FamilyAllocation` in `next` may reference a `SchemaID` in `next.Tombstones` or `next.Reservations`.
   * For every `FamilyID` present in `current.Allocations`:
     * `nextAlloc.SchemaID` **must** equal `prevAlloc.SchemaID` (a family's compact address never changes within a manifest; migration requires retiring the old entry and allocating a new one).
     * `len(nextAlloc.Revisions)` **must** be $\ge$ `len(prevAlloc.Revisions)`, and all prefix entries `0..len(prevAlloc.Revisions)-1` **must** match `(Epoch, Version, CompiledID)` identically.
3. **Arena Projection & Atomic Swap:**
   * For each `(FamilyAllocation, RevisionEntry)` in `next`, compute `key = NewSchemaKey(next.RegistryID, alloc.SchemaID, rev.Epoch, rev.Version)`.
   * Skip keys already materialized in `lookupSnapshot.byKey`.
   * Fetch missing compiled binaries via `PayloadProvider(rev.CompiledID)`, write them into the first arena with available capacity (lazily appending Arena `N+1` if all current arenas are full), and verify that the packed 24-bit `Handle` ID block does not alias an unrelated key in the same `RegistryID`.
   * Publish the updated `lookupSnapshot` (including active tombstones per `RegistryID`) atomically and record `sr.activeManifests[ns] = next`.

---

## 7. End-to-End Resolution & Failure Modes

### 7.1. Hot-Path Lookup Walkthrough

To resolve **`Product`**, semantic version **`2.3.4`**, mapped in the `rpc` manifest (`RegistryID = 1`) to **`SchemaID = 37`**, **`Epoch = 2`**, **`Version = 12`**:

1. **Key Construction:** Pack `(RegistryID=1, SchemaID=37, Epoch=2, Version=12)` into `SchemaKey` (`uint32`).
2. **Lock-Free Snapshot Read:** Load `snap := sr.lookup.Load()` without taking `sr.mu`.
   * Check `snap.tombstones[key.RegistryID()][key.SchemaID()]` $\rightarrow$ if present, return `ErrFamilyTombstoned`.
   * Look up `loc, ok := snap.byKey[key]` $\rightarrow$ returns `ArenaLocation{arenaIdx: 0, handle: h}`.
3. **Zero-Copy Arena Dereference:**
   * Load `arenaSnap := sr.arenas[loc.arenaIdx].snap.Load()`.
   * Extract `slotIdx = h.Offset()` and `byteLen = spec.Length(h)`.
   * Read `byteOffset` from `arenaSnap.header` at `slotIdx`, verify `slotAliveBit` and slice bounds, and invoke `NewView(h, arenaSnap.data[byteOffset : byteOffset+byteLen])`.
4. **On-Demand Binary Navigation:** The view reads the 144-byte compiled schema header and jumps via the 128-byte Fixed Navigation Directory directly to `Schemas`, `Descriptors`, `LocalOffsets`, or `Metadata`.

### 7.2. Capacity Exhaustion & Cold-Start Persistence

* **Arena Capacity Exhaustion (`>65,535` entries or `>4 GiB`):** Handled transparently by lazy creation of Arena `N+1` inside the singleton; no manifest change or downtime is required.
* **Namespace `SchemaID` Exhaustion (`>256` families in one `RegistryID`):** Allocate a new `RegistryID` (e.g., `RegistryID = 2`) with a fresh initial Manifest (`ParentRevision = 0`) for new families while keeping the saturated `RegistryID` mounted read-only in the singleton.
* **Revision Exhaustion (`>1,024` versions in one family across 4 epochs):** Retire the family via `Tombstones` in the Manifest and register a successor family (e.g., `"ProductV2"`) on a newly allocated `SchemaID`.
* **Cold-Start Recovery:** On startup, a node loads the persisted Manifest set and hydrated `ANR1` arena snapshots from local storage, verifies every manifest revision's `CompiledID` entries against the loaded arena keys, and fetches any missing payloads from the control plane before serving traffic.