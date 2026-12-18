# Atlas

**Scoped, expiring, revocable capabilities for SPIFFE workloads — verified offline in microseconds without sharing secrets.**

Atlas replaces shared API keys and live auth-server calls in the request path with signed, single-hop capability records (ES256 / P-256 JWS). An issuer grants a narrow scope between two SPIFFE trust domains; the receiving service verifies it locally from pinned trust material and signed revocation snapshots — failing closed if revocation freshness cannot be proven.

## 30-Second Quickstart

Run the self-contained end-to-end demo (builds the server and CLI on a temp store, issues a capability, kills the server, verifies offline, revokes, checks staleness fail-closed, and refuses a tampered bundle):

```sh
bash examples/unforgettable.sh
```

Or run the server locally in public sandbox mode (`-sandbox`) alongside the CLI:

```sh
go run ./cmd/atlas-server -sandbox
go run ./cmd/atlas doctor
```

Run the Go verification gates:

```sh
go vet ./...
go test -race ./...
make importlint
```

## Architecture & Components

- **Core Engine (`internal/`)**:
  - `record` — ES256 JWS capability envelope, canonical payload, strict duplicate-key & algorithm checks
  - `issuance` — scope attenuation (`SubsetSatisfied`), max-TTL policy enforcement, and principal binding
  - `verify` — 6-check verification core (`identity_binding`, `integrity`, `expiry`, `scope_integrity`, `revocation_status`, `presenter_binding`), unconditional decision trace, fail-closed on stale revocation snapshots
  - `truststore`, `revstatus`, `revorigin` — trust material and signed revocation snapshots with bounded freshness `R`
- **Server (`cmd/atlas-server`)**: HTTP JSON API (`/issue`, `/verify`, `/revoke`, `/delegations`, `/audit`, `/graph`, `/stats`, `/bundle`, `/backup`, `/metrics`, `/activity`, `/health`, `/readyz`, `/version`), durable atomic JSON store, bearer auth, pinned/comma-separated CORS, per-IP LRU rate limiting (hard-capped at 10,000 buckets), TLS / SPIFFE mTLS + `-require-presenter`.
- **CLI (`cmd/atlas`)**: `delegate`, `verify` (including `--offline --bundle`, `--require-presenter --presenter`, and `--require-scope`), `revoke`, `delegations`, `graph`, `audit`, `doctor`, `version`, `inspect`, `bundle`.
- **MCP Server (`cmd/atlas-mcp`)**: Exposes Atlas capability tools over MCP stdio.
- **Reference Gate (`examples/atlas-gate`)**: Reverse proxy admitting requests only with an offline-verified capability carrying the required scope.
- **UI (`ui/`)**: Lightweight Vite + vanilla JS/CSS landing page and operator console.

## Production vs. Sandbox Flags

`atlas-server` is **fail-closed by default** for production deployments and offers an explicit `-sandbox` mode for local/public demos.

| Flag / Env Var | Production (`-prod` or `PORT` set) | Sandbox (`-sandbox` / `ATLAS_SANDBOX=true`) |
|---|---|---|
| **Startup requirements** | Requires `-api-key` (`ATLAS_API_KEY`), `-key` (`ATLAS_KEY`), and `-store` (`ATLAS_STORE`) | Ephemeral keys and in-memory state allowed |
| **Auth (`/health` always public)** | When `APIKey` is set, **all** operational endpoints (`/issue`, `/revoke`, `/verify`, `/delegations`, `/audit`, `/graph`, `/stats`, `/bundle`, `/backup`, `/metrics`, `/activity`, `/readyz`, `/version`) require `Authorization: Bearer <key>` | Open for isolated `X-Atlas-Session` demo (`/issue` and `/revoke` require a valid `X-Atlas-Session` header; `/backup` and `/metrics` disabled with `403` unless `-api-key` is set) |
| **`POST /session`** | Disabled (`404`) | Enabled, rate-limited, body-capped (`64 KiB`), max `100` sessions (`200` delegations / `500` audit entries per session) |
| **CORS (`-allow-origin` / `ATLAS_ALLOW_ORIGIN`)** | Omitted unless explicitly configured (never `*` by default) | Explicit origin required when `PORT` is set (never falls back to `*`) |
| **Rate limiting (`-rate-limit` / `ATLAS_RATE_LIMIT`)** | Configurable RPM (`0` = off unless set); hard bucket cap `10,000`, `15m` idle TTL | Defaults to `60` RPM per IP across `/issue`, `/revoke`, `/verify`, `/session` |
| **Max capability TTL (`-max-ttl` / `ATLAS_MAX_TTL`)** | Default `24h`, hard ceiling `720h` (`30d`) | Default `24h`, hard ceiling `720h` (`30d`) |

Running `atlas-server` locally with neither `-prod`, `PORT`, nor `-sandbox` starts in local dev mode with a startup warning if `-api-key`, `-key`, or `-store` are omitted.

## Security Model & Known Limitations

> **Status: pre-1.0 reference implementation.** No third-party security audit has been completed. See [`LIMITATIONS.md`](LIMITATIONS.md) and [`docs/architecture/THREAT_MODEL.md`](docs/architecture/THREAT_MODEL.md) for the full trust model.

Key boundaries to understand before deploying:

1. **Audit log is a plain JSON file**: The server audit log is stored as plain JSON on disk — it is **not** hash-chained or cryptographically signed yet. Do not rely on it for tamper-evident forensic non-repudiation.
2. **Single-node PEM key & file store**: V1 uses a single plaintext P-256 PEM signing key (`authority-key-1`, no KMS/HSM or automated rotation yet) and single-node atomic JSON file persistence (`state.json`).
3. **Trust-bundle distribution requires out-of-band integrity**: Relying parties verify offline against a trust bundle (`/bundle`). Initial distribution and pinning of authority public keys must occur over an authenticated, integrity-protected out-of-band channel.
4. **Single-hop boundary**: Atlas enforces single-hop delegation at the **verifying service boundary**. If a verifying service uses its own downstream credentials to call a third service, Atlas cannot observe or bound that downstream hop.
5. **Bearer replay within TTL unless presenter binding is enabled**: Capabilities act as bearer assertions until expiry or revocation (`FM8` in [`LIMITATIONS.md`](LIMITATIONS.md)) unless `-mtls` + `-require-presenter` (or `--require-presenter` offline) binds the presenter SPIFFE ID. Keep capability TTLs short and scope strings narrow.

## SDKs

Zero-dependency clients are provided in [`sdk/go`](sdk/go), [`sdk/python`](sdk/python), and [`sdk/typescript`](sdk/typescript). All three resolve `ATLAS_API` (default `http://127.0.0.1:8087`) and `ATLAS_API_KEY` from the environment:

- **Go**: `atlas.New("")` (reads `ATLAS_API` and `ATLAS_API_KEY`; override with `atlas.WithAPIKey(...)`)
- **Python**: `AtlasClient()` (reads `ATLAS_API` and `ATLAS_API_KEY`)
- **TypeScript**: `new AtlasClient()` (reads `ATLAS_API` and `ATLAS_API_KEY`)

## Verification & Conformance

| Check | Command | Scope |
|---|---|---|
| Conformance vectors | `go test ./tests/vectors` | 45 JSON vectors (10 verdict, 20 adversarial/negative, 15 revocation) |
| Race & unit suite | `go test -race ./...` | Full Go suite under the race detector |
| Fuzz target | `go test ./internal/verify -run=XXX -fuzz=FuzzVerify -fuzztime=60s` | Coverage-guided fuzzing of the verification core |
| Module boundaries | `make importlint` | Enforces dependency rules R1–R7 across packages |
| Benchmarks | `bash scripts/run-benchmarks.sh` | Substrate-independent latency benchmarks ([`docs/BENCHMARKS.md`](docs/BENCHMARKS.md)) |

## Documentation & Contributing

- [`docs/guides/START_HERE.md`](docs/guides/START_HERE.md) — orientation path
- [`docs/architecture/SYSTEM_ARCHITECTURE.md`](docs/architecture/SYSTEM_ARCHITECTURE.md) — system & module architecture
- [`docs/architecture/THREAT_MODEL.md`](docs/architecture/THREAT_MODEL.md) — threat model & proof mapping
- [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md) & [`docs/runbooks/V1_OPERATION.md`](docs/runbooks/V1_OPERATION.md) — deployment & operations
- [`CONTRIBUTING.md`](CONTRIBUTING.md) · [`SECURITY.md`](SECURITY.md) · [`ROADMAP.md`](ROADMAP.md) · [`LICENSE`](LICENSE)
