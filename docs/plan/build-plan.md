# go-mcp-template — Phased Build Plan

**Name:** go-mcp-template
**Owner:** <!-- your name / team -->
**Status:** Draft — replace placeholders after running `tools/rename`

---

## 1. Vision

<!-- Describe in 3–5 bullets what this MCP server exposes, which downstream
systems it talks to, and what operators or AI assistants will accomplish with
it. -->

- **Read-first operational visibility:** expose safe, structured read-only MCP
  tools over `<downstream system>` so assistants can inspect health, inventory,
  and configuration without credentials ever reaching the model.
- **Standalone or managed:** run locally over stdio with a JSON targets file, or
  over Streamable HTTP (`/mcp`) backed by the shared inventory API and
  `gateway-mcp` mutual TLS.
- **Guarded writes:** any mutating tool requires the gateway mTLS listener and
  an explicit preview/approval handshake (`preview` -> `if_match` -> apply) with
  change-ticket and maintenance-window validation.
- **Portable and auditable:** ship as a single static Go binary and non-root
  container image with structured `slog` stderr logging and deterministic tests.

### Non-goals (v1)

- Returning target passwords, API keys, or raw secrets to the MCP client or model
- Exposing `/templates` or write tools on the unauthenticated or plain HTTP listener
- Direct browser/UI frontends (clients connect via MCP or `gateway-mcp`)

### Success criteria

- Every read tool returns accurate, bounded results (`GO_MCP_TEMPLATE_MAX_RESULT`)
  across multiple targets in parallel, reporting per-target failures beside
  healthy results
- Credentials are released in memory with short TTLs and never logged or emitted
  in tool output
- Built-in and custom prompt templates work over stdio and hot-reload cleanly
  over HTTP/mTLS
- CI (`gofmt`, `go vet`, `go test -race`, `go build`, `golangci-lint`) is green
  on every PR and tagged releases publish signed/checksummed binaries and
  multi-arch container images

---

## 2. Architecture overview

```
  MCP Client / gateway-mcp
        │
        ├── stdio (local dev)
        ├── HTTP /mcp (bearer token)
        └── mTLS :8443 (/mcp + /templates + write tools)
        ▼
  ┌──────────────────────────────────────────────────────────┐
  │                     go-mcp-template                      │
  │  internal/server        MCP tools, prompts, exports,     │
  │                         write preview guard, HTTP/auth   │
  │  internal/targets       Standalone JSON or inventory API │
  │  internal/client        Downstream REST/TLS client       │
  │  internal/gatewaytls    Gateway mTLS CSR & cert rotation │
  │  internal/inventory     Inventory client & mTLS enroll   │
  │  internal/templatehost  Gateway-only /templates CRUD     │
  └──────────────────────────┬───────────────────────────────┘
                             │ HTTPS (TLS 1.2+ or opt-in legacy profile)
                             ▼
                     Downstream Targets
```

### Key design decisions

| Area | Choice | Why |
| --- | --- | --- |
| Language & SDK | **Go** + `github.com/modelcontextprotocol/go-sdk` | Single static binary, official MCP SDK, strong concurrency for parallel target queries |
| Transport | **stdio** and **Streamable HTTP (`/mcp`)** | Supports local CLI/IDE usage and containerized gateway deployments with one binary |
| Gateway trust | **Mutual TLS (`internal/gatewaytls`)** | Eliminates shared static tokens; strictly gates `/templates` and write tools via `fromGateway(req)` |
| Shared packages | **Stdlib-only** (`gatewaytls`, `inventory`, `templatehost`) | Keeps shared infrastructure packages portable across MCP server repositories |
| Target discovery | **Standalone JSON** or **Inventory API** | Local development works with zero external services; production uses centralized inventory and short-lived credential release |
| Downstream TLS | **Modern TLS 1.2+ default**, opt-in `legacy_tls` | Secure by default while still supporting legacy enterprise appliances when explicitly configured |

---

## 3. Tools, prompts, and safety contract

Replace the example rows below with the real tools and prompts for this server.

| Kind | Name | Listener / Guard | Summary |
| --- | --- | --- | --- |
| Read tool | `list_targets` | Any | Lists configured targets (address, region, group) without contacting targets |
| Read tool | `get_target_status` | Any | Queries live status from selected or all targets in parallel |
| Export tool | `export_report` | Any | Generates a Markdown/CSV report and relays or writes the download artifact |
| Write tool | `example_write_action` | Gateway mTLS (`fromGateway`) | Preview/approval handshake (`preview`, `if_match`, ticket, change window) — replace with real write tools |
| Prompt | `example_health_check` | Embedded (`templates/`) | Routine health-check workflow using read-only tools — replace or extend |

### Security invariants

- `/templates` (`internal/templatehost`) is mounted **only** on the gateway mTLS
  listener (`gatewayHandler`), never on plain HTTP.
- Write tools check `fromGateway(req)` (mTLS listener mark), **never**
  `viaGateway(req)` (client-settable `_meta` flag).
- Logs go exclusively to stderr via `log/slog`; stdout is reserved for the MCP
  stdio transport. Never log tokens, passwords, or private keys.

---

## 4. Phased build plan

Layout rules live in [`project-layout-standard.md`](project-layout-standard.md).
Track individual items in [`progress-checklist.md`](progress-checklist.md) and
session state in [`handoff.md`](handoff.md).

### Phase 0 — Bootstrap and foundations

**Goal:** rebrand the template, define the downstream domain, and confirm the
baseline build, tests, and CI pass.

- [ ] Run `go run ./tools/rename <module-path>` and verify `go mod tidy`, `go vet ./...`, `go test ./...`, and `go build ./...`
- [ ] Fill out Sections 1–3 of this plan (vision, non-goals, real tools/prompts, downstream API details)
- [ ] Add the downstream product's OpenAPI/Swagger specs or API reference docs to `api-docs/`
- [ ] Update `inventory.DefaultAssetPath` in `internal/inventory/client.go` (if using the inventory API) and review `targets.example.json` and `.env.example`
- [ ] Confirm CI workflow passes on the first PR

**Exit criteria**
- Zero remaining template placeholders (module path, image ref, app name, and env prefix all rebranded)
- `go vet ./...`, `go test -race -count=1 ./...`, and `go build ./...` pass locally and in CI

<!-- When a phase closes, add a short completion note here:
**Completed YYYY-MM-DD** (milestone / issues #...; `v0.1.0`). Summary of what was verified.
-->

---

### Phase 1 — Downstream client and read-only tools

**Goal:** connect to the real downstream API and deliver core read-only MCP
tools with full unit test coverage against mock HTTP/TLS servers.

- [ ] Implement downstream REST/API methods and response models in `internal/client/`
- [ ] Configure TLS/cipher profile requirements (modern default; document any legacy appliance constraints)
- [ ] Replace or extend `get_target_status` and add domain read-only tools in `internal/server/`
- [ ] Add unit tests covering parallel fan-out, partial target failures, timeouts, 503 retries, and result truncation (`GO_MCP_TEMPLATE_MAX_RESULT`)

**Exit criteria**
- All read-only tools work against both mock servers in unit tests and at least one real or lab target over stdio and HTTP
- No secrets or credentials appear in tool output or stderr logs

---

### Phase 2 — Prompts, reports, and exports

**Goal:** ship useful built-in Markdown prompt templates and structured
report/export tools.

- [ ] Replace `templates/example_health_check.md` with domain prompt templates under `templates/`
- [ ] Customize `export_report` (Markdown/CSV output) and verify stdio, direct HTTP (`GO_MCP_TEMPLATE_PUBLIC_URL`), and gateway relay (`io.gateway-mcp/files`) paths
- [ ] Verify custom template hot-reload (`--custom-templates`) and gateway `/templates` CRUD API tests

**Exit criteria**
- Built-in prompts render with default and explicit arguments
- Exports work in stdio, direct HTTP, and gateway-relayed modes without leaking secrets

---

### Phase 3 — Write tools and gateway/inventory integration

**Goal:** add guarded mutating tools (if needed) and verify end-to-end
integration with `gateway-mcp` and the inventory API.

- [ ] Implement domain write tools using the gateway-only preview/approval handshake (`fromGateway(req)`, `preview`, `if_match`, ticket & change-window checks) — or remove `example_write_action` if the server is strictly read-only
- [ ] Verify inventory API integration (bearer token and/or mTLS client-cert auto-enrollment)
- [ ] Verify `gateway-mcp` mTLS CSR enrollment, cert rotation, and listener separation (`/templates` and write tools unreachable on plain HTTP)

**Exit criteria**
- Every write tool refuses calls outside the gateway mTLS listener (verified by tests)
- Preview phase performs zero mutations; apply phase validates `if_match` and caller identity

---

### Phase 4 — Hardening, operations, and v1.0 release

**Goal:** verify container builds, operational documentation, and cut a tagged
release.

- [ ] Review `Dockerfile`, `docker-compose.yml`, `.env.example`, and `.goreleaser.yaml` for production readiness
- [ ] Run `golangci-lint run ./...`, `go test -race -count=1 ./...`, and `make docker`
- [ ] Update `README.md` and `AGENTS.md` with final tool list, configuration flags, and operational invariants
- [ ] Tag and publish `v0.1.0` (or `v1.0.0`) and verify the release workflow artifacts

**Exit criteria**
- Clean container deployment from `.env.example` passes health checks
- Tagged release publishes multi-arch container images and cross-platform binaries with checksums
