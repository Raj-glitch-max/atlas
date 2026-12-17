# Contributing

Contributions are welcome. This document covers local setup, commands, repository layout, and commit conventions.

## 1. First-time setup

```sh
make init     # installs pre-commit + commit-msg hooks
make help     # list all targets
```

Toolchain: `go` (see `go.mod`), `git`, `python3` + `pre-commit`, and `npx` (Node) for markdown lint. Optionally `gitleaks` — CI installs its own copy.

## 2. Day-to-day commands

| Target | Does |
|---|---|
| `make build` | `go build ./...` |
| `make test` | `go test ./...` |
| `make race` | `go test -race ./...` |
| `make vet` | `go vet ./...` |
| `make fmtcheck` | Check `gofmt -l .` |
| `make importlint` | Enforce dependency rules R1–R7 (see §6) |
| `make lint` | pre-commit hooks on all files |
| `make format` | Auto-fixing hooks only |
| `make docs-lint` | Markdown lint (markdownlint-cli2) |
| `make secrets` | Secret scan (gitleaks) |
| `make ci` | Everything above — the local equivalent of CI |
| `make upgrade` | `pre-commit autoupdate` |

Two things CI/benchmarks run separately:

- **Coverage-guided fuzzing** — `go test ./internal/verify -run=XXX -fuzz=FuzzVerify -fuzztime=60s`.
  Run it locally before touching the verification core.
- **Benchmarks** — `bash scripts/run-benchmarks.sh` regenerates
  [`docs/BENCHMARKS.md`](docs/BENCHMARKS.md) with the machine's details attached.

## 3. Repository layout

```text
cmd/          binaries: atlas (CLI), atlas-server, atlas-mcp
internal/     the engine — six modules, with verify as the conformance definition:
              record · issuance · verify · truststore · revstatus · revorigin · workload
sdk/          zero-dependency clients: go, python, typescript
examples/     runnable demos against the real engine, plus atlas-gate (reverse proxy)
tests/        conformance kit, language-neutral vectors, acceptance tests, harness
ui/           product site + operator console (Vite + vanilla JS/CSS)
deploy/       hardened container (distroless, nonroot) + compose
docs/         architecture, product, engineering, guides, runbooks
scripts/      CI helpers: import lint, benchmark capture
```

**`internal/` is the load-bearing part.** Everything else composes it through public APIs only, and the import lint enforces that.

## 4. Branches and commits

- `main` is the integration branch. CI runs on pushes to `main` and on all PRs.
- Keep branches short-lived and scoped to one reviewable change.
- Stage explicit paths. Don't sweep unrelated work into a commit.

Conventional Commits 1.0.0, enforced by the `commit-msg` hook:

```text
feat(server): add readiness probe
fix(verify): reject duplicate JSON keys
docs: correct the benchmark methodology
chore(ci): pin the gitleaks version
```

Scope is optional; `!` marks a breaking change. Write a clear body explaining *why*.

## 5. Pull requests

A PR is ready for review when:

- `make ci` passes locally,
- new behavior has tests, and any change to the verification core has a conformance vector.

Changes to `internal/verify` carry a higher bar than the rest of the tree: it is the conformance definition, and a silent behavior change there desynchronizes every implementation that trusts the vectors.

## 6. Dependency rules (R1–R7)

`scripts/check-imports.sh` enforces the module dependency graph — which module may import which. Violations fail the build rather than review. The script self-tests (`--self-test`) so the checker itself is checked.

## 7. Security

Do not open a public issue for a vulnerability. Follow the private disclosure process in [`SECURITY.md`](SECURITY.md).

## 8. License

Atlas is licensed under the [Apache License 2.0](LICENSE). Contributions are accepted under the same license. See [`NOTICE`](NOTICE) for attribution and third-party dependency licenses.
