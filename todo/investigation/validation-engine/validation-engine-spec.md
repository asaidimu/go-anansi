**Implementation Spec: SparseContainer + Plan-Driven Validation**

**Version:** 0.1 (proposal)  
**Status:** Design for unification of `DocumentValidator` / `ContainerValidator`  
**Primary goal:** Keep the exact performance profile of the current container lane while giving the validation engine a clean, abstract data surface.

---

### 1. Goals & Non-Goals

**Goals**
- Preserve the zero-allocation, single-lookup, typed, precomputed-key hot path of `ContainerValidator`.
- Allow the same compiled plan (`cvSlot` tree or successor) to run against `*DataContainer`, `map[string]any`, structs, and future backends.
- Keep issue codes, paths, modes (`Strict` / `PartialStrict` / `Loose`), and observable behaviour identical to today.
- Make the container the **first-class** implementation; everything else is an adapter.

**Non-Goals**
- Full visitor / cursor API with string keys on every step.
- Changing the `CompiledSchema` / `FieldDescriptor` / addressing IR.
- Supporting features the current container plan cannot express without fallback (records, unions, composites, custom predicates, geometry, cross-field constraints) on the fast path.
- Breaking the existing public `DocumentValidator` API in the first iteration.

---

### 2. Core Interface

```go
package definition // or a new package core/schema/validate

import "github.com/asaidimu/go-anansi/v8/core/container"

// SparseContainer is the minimal data surface required by the plan-driven
// validator. DataContainer implements it directly with zero overhead.
type SparseContainer interface {
    // Position returns the tri-state of a precomputed key in one lookup.
    //   ok == false          → NotSet
    //   ok == true, idx < 0  → Explicit Null
    //   ok == true, idx >= 0 → HasValue (idx is an opaque handle)
    Position(key container.DataContainerKey) (idx int32, ok bool)

    // Typed getters. Only called when the plan already knows the type
    // and only for values that need inspection (enums today).
    // Must be allocation-free on *container.DataContainer.
    GetInt(key container.DataContainerKey) (int64, bool, error)
    GetString(key container.DataContainerKey) (string, bool, error)
    GetBool(key container.DataContainerKey) (bool, bool, error)
    GetFloat(key container.DataContainerKey) (float64, bool, error)
    // Additional scalar getters may be added later as needed.

    // Array-of-object descent. Children themselves implement SparseContainer.
    // On DataContainer this returns the existing []*DataContainer slice.
    GetArrayObject(key container.DataContainerKey) ([]SparseContainer, bool, error)
}
```

**Notes**
- No `Keys()`, no string-path methods, no `any` getters on the hot interface.
- `idx` is deliberately opaque; the plan never interprets it.
- Implementations may return `nil` children slice + `ok=true` for empty arrays.

---

### 3. Plan Representation (unchanged shape)

Keep the existing `cvSlot` / `cvLeaf` / `cvSub` structures. They already encode everything the fast path needs:

```go
type cvSlot struct {
    leaves  []cvLeaf
    subs    []cvSub
    maxPath int
}

type cvLeaf struct {
    key      container.DataContainerKey
    path     string          // relative, for issue paths only
    dt       container.DataType
    required bool
    nullable bool
    enum     *cvEnum
}

type cvSub struct {
    leafKey  container.DataContainerKey // only for array-of-object
    isArray  bool
    path     string
    required bool
    nullable bool
    child    *cvSlot
}
```

Compilation (`NewContainerValidator` / `cvBuilder`) stays the same. The only change is that the runtime methods accept `SparseContainer` instead of `*container.DataContainer`.

---

### 4. Validator Structure

```go
type ContainerValidator struct {
    cs     *CompiledSchema
    fmap   PredicateMap
    config ValidationConfig

    root *cvSlot

    // unsupported forces the map fallback lane (unchanged semantics)
    unsupported string
    graph       *ValidationGraph
}

// Public entry points stay identical in signature for the container case.
func (v *ContainerValidator) Validate(c SparseContainer) ([]common.Issue, bool)
func (v *ContainerValidator) ValidatePartial(c SparseContainer) ([]common.Issue, bool)
func (v *ContainerValidator) ValidateLoose(c SparseContainer) ([]common.Issue, bool)
```

**Dual-path dispatch (recommended)**

```go
func (v *ContainerValidator) validate(c SparseContainer, mode ValidationMode) ([]common.Issue, bool) {
    if v.unsupported != "" {
        // existing materialize + graph path
        return v.fallback(c, mode)
    }

    // Fast path: prefer concrete type to keep monomorphization / inlining
    if dc, ok := c.(*container.DataContainer); ok {
        return v.validateConcrete(dc, mode)
    }
    return v.validateGeneric(c, mode)
}
```

- `validateConcrete` is the current code with `*DataContainer` (zero change in generated code quality).
- `validateGeneric` is the identical algorithm written against the interface.

This preserves today’s performance for the dominant case while opening the abstraction.

---

### 5. Core Runtime Algorithms (generic version)

```go
func (v *ContainerValidator) validateSlot(s *cvSlot, c SparseContainer, seg *cvPathSeg, issues *[]common.Issue) {
    for i := range s.leaves {
        l := &s.leaves[i]
        pos, ok := c.Position(l.key)
        if !ok {
            if l.required {
                cvRequiredIssue(cvIssuePath(seg, l.path), lastName(l.path), issues)
            }
            continue
        }
        if pos < 0 {
            if !l.nullable {
                *issues = append(*issues, failNullNotAllowed(cvIssuePath(seg, l.path)).Issues...)
            }
            continue
        }
        if l.enum != nil {
            v.checkEnum(l, c, seg, issues)
        }
    }
    for i := range s.subs {
        v.validateSub(&s.subs[i], c, seg, issues)
    }
}

func (v *ContainerValidator) validateSub(sub *cvSub, c SparseContainer, seg *cvPathSeg, issues *[]common.Issue) {
    if sub.isArray {
        pos, ok := c.Position(sub.leafKey)
        // ... same null/required logic ...
        children, ok, err := c.GetArrayObject(sub.leafKey)
        // ... iterate children, recurse with validateSlot ...
        return
    }
    // Flattened object presence
    if !cvHasPresence(sub.child, c) {
        if sub.required { ... }
        return
    }
    childSeg := ...
    v.validateSlot(sub.child, c, &childSeg, issues)
}

func cvHasPresence(s *cvSlot, c SparseContainer) bool {
    for i := range s.leaves {
        if _, ok := c.Position(s.leaves[i].key); ok {
            return true
        }
    }
    // recurse into subs exactly as today
    ...
}
```

`checkEnum` becomes a thin switch on `l.dt` that calls the corresponding typed getter.

---

### 6. Adapters

#### 6.1 Map adapter (for fallback / DocumentValidator migration)

```go
type MapSparseContainer struct {
    root map[string]any
    // optional: precomputed key → path mapping if we ever want
    // to run the cv plan against maps without materializing a container
}

func (m *MapSparseContainer) Position(key container.DataContainerKey) (int32, bool) {
    // resolve key → path via CompiledSchema, then walk the map
    // return the tri-state
}
```

This adapter is deliberately slower; it exists so the same plan can be used while the graph lane is being retired.

#### 6.2 Struct adapter (future)

A generated or reflective walker that implements `SparseContainer` by mapping `DataContainerKey`s back to struct fields (using the same binding information already present in `core/schema/binding`).

---

### 7. Fallback Lane (unchanged semantics)

When `unsupported != ""` the validator still materializes via the existing `cvMaterializeSlot` (or a new `SparseContainer` → `map[string]any` helper) and runs the classic `ValidationGraph`. Behaviour and issue set stay identical.

---

### 8. Migration Plan

1. **Phase 0** – Introduce the `SparseContainer` interface. Make `*container.DataContainer` satisfy it (it already does).
2. **Phase 1** – Change `ContainerValidator` internal methods to accept `SparseContainer`. Keep public methods taking `*DataContainer` (or add overloads). Add the concrete/generic dispatch.
3. **Phase 2** – Move the map materialization fallback behind the same interface.
4. **Phase 3** – Optionally teach `DocumentValidator` to compile the same `cvSlot` plan and run it via a `MapSparseContainer` for simple schemas, gradually shrinking the graph.
5. **Phase 4** – (Optional) Expose `Validate(SparseContainer)` publicly once the interface is stable.

No public API break is required in the first three phases.

---

### 9. Performance Invariants (must be tested)

- Happy-path validation of a pure container document that uses only supported shapes must perform:
  - Exactly the same number of `Position` calls as today.
  - Zero allocations (except the issue slice on failure).
  - No interface{} boxing of scalar values.
- Concrete `*DataContainer` path must not regress vs current `ContainerValidator` benchmarks.
- Generic path may be slower; that is acceptable.

Add / keep the existing `container_validator_bench_test.go` and differential suite.

---

### 10. Testing Strategy

- Keep the full differential suite (`container_validator_test.go`) that compares against `DocumentValidator` on the materialized map.
- Add a table-driven test that runs the same plan against both `*DataContainer` and a `MapSparseContainer` and asserts identical issue sets.
- Benchmark both the concrete and generic paths.
- Fuzz the plan compiler and the presence / null logic.

---

### 11. Open Questions / Future Extensions

- Should `GetArrayObject` return `[]SparseContainer` or a more specialized `ArrayObjectView` to avoid a slice of interfaces?
- Do we need a batched `Positions(keys []DataContainerKey)` for very wide objects?
- Can the graph lane eventually be expressed as a second plan dialect that still runs on `SparseContainer`?
- Should the interface live in `core/container` (so other packages can depend on it) or stay inside `definition`?

---

### 12. Summary of the Design Choice

The abstraction is deliberately **not** a general walkable tree. It is the smallest surface that still lets the existing container plan run at full speed. By making `Position` + typed getters + `GetArrayObject` the only required methods, `DataContainer` remains the optimal implementation and every other backend is forced to meet it on its own terms (or fall back).

This is the cleanest evolution path that satisfies the original proposition while protecting the performance work already invested in the container lane.
