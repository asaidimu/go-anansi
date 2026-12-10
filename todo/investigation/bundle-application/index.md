# Investigation: Bundle Application

**Status:** applied / historical
**Topic:** Applying the `go-anansi` and `hestia` git bundles

## Summary

`APPLYING.md` records how to apply two git bundles (one per repository) that each
hold a branch rebased on the then-current upstream `main`. It inventories the
commits in each bundle (`go-anansi.bundle`: 4, `hestia.bundle`: 2), explains the
required merge order (go-anansi release first, then bump hestia's dependency),
and lists the known gaps (offline scaffold tests, missing codegen check mode,
refreshing the committed devnotes index).

The `go-anansi` bundle has since been integrated into `main` (its tip is an
ancestor of `main`), so this document is now a historical record of the
integration.

## Contents

| File | Kind |
|---|---|
| [APPLYING.md](./APPLYING.md) | Instructions / integration notes |
| [files.md](./files.md) | File manifest and provenance |
