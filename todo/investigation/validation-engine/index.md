# Investigation: Validation Engine

**Status:** proposal (v0.1)
**Topic:** SparseContainer + Plan-Driven Validation

## Summary

`validation-engine-spec.md` is an implementation spec to unify
`DocumentValidator` and `ContainerValidator` behind a clean, abstract data
surface (the `SparseContainer` lane), while preserving the container lane's
zero-allocation, single-lookup, typed, precomputed-key hot path. It is a
proposal, not yet implemented.

## Contents

| File | Kind |
|---|---|
| [validation-engine-spec.md](./validation-engine-spec.md) | Implementation spec (proposal) |
| [files.md](./files.md) | File manifest and provenance |
