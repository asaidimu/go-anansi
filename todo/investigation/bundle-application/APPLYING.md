# Applying these changes

Two git bundles, one per repository. Each holds a branch on top of the **current** upstream `main`
(rebased after the owner merged and released the first go-anansi patch), and each was verified
by fetching it into a fresh clone and testing there.

    # in your go-anansi checkout (base e71fe42 = v8.12.0)
    git fetch /path/to/go-anansi.bundle feat/cli-config-and-fixes:feat/cli-config-and-fixes

    # in your hestia checkout (base e339265)
    git fetch /path/to/hestia.bundle feat/embed-anansi-cli:feat/embed-anansi-cli

The bundles list their base commits as prerequisites, so `git fetch origin` first if yours are not
present.

## go-anansi.bundle  (4 commits)

| Commit | What it does |
|---|---|
| feat(cli): load a config file over a caller-supplied base | `cli.LoadConfigOver`: apply an `anansi.json` on top of defaults a host derived itself. |
| fix(cli): emit the generated-code header before the package clause | The "Code generated ... DO NOT EDIT." header came after the package clause, so Go tooling did not treat generated files as generated. Affects the standalone `anansi` binary too. |
| feat(cli): expose ErrNoSchemas for "no schema files matched" | Lets a host tell "no schemas yet" from a failure. |
| fix(cli): make migrate generate --check and --dry-run write nothing | `--check` rewrote schemas and left `.bak` files; `--dry-run` could prune the lockfile. Affects the standalone binary too. |

## hestia.bundle  (2 commits)

| Commit | What it does |
|---|---|
| feat(cli): built-in anansi tooling and hestia sync | Mounts `hestia schema|migrate|codegen|agents`, adds `hestia sync` (`--dry-run`, `--check`), derives anansi settings from `hestia.json`, and makes `service new` use the same generator. No more per-service `model/migrations/`. Resolves tool-20261029-002..006 and records four follow-ups. |
| docs: describe the single-tool workflow | README and agent skill. |

## Order, and why hestia does not build yet

`go.mod`/`go.sum` are deliberately unchanged: hestia still pins go-anansi v8.10.3, and the new code needs
`cli.LoadConfigOver` and `cli.ErrNoSchemas`, which are only in go-anansi.bundle. So:

1. Merge go-anansi.bundle and cut a go-anansi release.
2. In hestia: `go get github.com/asaidimu/go-anansi/v8@<that release>`.

To try it before then, without committing anything: `go work init . ../go-anansi` in hestia (untracked `go.work`).
I could not exercise `go.work` here; I built with an equivalent `replace` in a throwaway modfile.

## Known gaps (also recorded as devnotes)

- `TestScaffoldService` and `TestScaffoldModule` need the network (`go mod tidy`); they failed offline before and after.
- `hestia sync --check` covers migrations only; anansi has no check mode for code generation (tool-20261203-001).
- After merging, run `devnotes index init` in each repo to refresh the committed index.

## superseded/

Earlier deliverables for reference only: the first review bundle, the example authenticator, and the
patch series from before the rebase (the first go-anansi patch is now upstream as v8.12.0).
