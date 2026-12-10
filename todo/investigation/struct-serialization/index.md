# Investigation: Struct-Level Serialization

**Status:** report validated; underlying branch integrated into `main`
**Topic:** Struct-level serialization feasibility (decoupling the document model from the schema-binding substrate)

## Summary

This topic holds two artifacts: the feasibility report and an independent
validation of it.

- The report proposes a new `core/schema/binding` layer with document-free
  marshal/unmarshal and deterministic output, on branch `investigation/struct-api`
  (commits `1c8d3ea`–`6c523be`).
- `STRUCT_API_VALIDATION.md` checks every quantitative and behavioral claim
  against the code and the branch's own suites and benchmarks, on validation
  branch `validate/struct-serialization-report` based on `6c523be`, and lists the
  defects it found and fixed.

The `investigation/struct-api` tip (`6c523be`, ContainerValidator) is now an
ancestor of `main`.

## Contents

| File | Kind |
|---|---|
| [go-anansi-struct-serialization-feasibility.pdf](./go-anansi-struct-serialization-feasibility.pdf) | Feasibility report (PDF, 14 pp) |
| [STRUCT_API_VALIDATION.md](./STRUCT_API_VALIDATION.md) | Independent validation write-up |
| [files.md](./files.md) | File manifest and provenance |
