# go-mcp-template build progress checklist

Sources: [`build-plan.md`](build-plan.md), [`handoff.md`](handoff.md), open
issues, and release tags.

`[ ]` not started, `[ ] ... (started YYYY-MM-DD)` in progress, `[x]` done.
Update it twice per item — when starting and when finishing (see `AGENTS.md`).

## Where the build stands

Project scaffolded from the Go MCP server template. Phase 0 (bootstrap and
foundations) has not started yet.

| Phase | Scope | Status | Release |
| --- | --- | --- | --- |
| 0 | Bootstrap and foundations | Not started | — |
| 1 | Downstream client and read-only tools | Not started | — |
| 2 | Prompts, reports, and exports | Not started | — |
| 3 | Write tools and gateway/inventory integration | Not started | — |
| 4 | Hardening, operations, and release | Not started | — |

## Phase 0: Bootstrap and foundations

- [ ] Template bootstrap
  - [ ] Run `go run ./tools/rename <module-path>` and verify `go mod tidy`
  - [ ] Confirm `gofmt`, `go vet`, `go test`, and `go build` pass
- [ ] Project plan and configuration
  - [ ] Fill out vision, architecture, and tool/prompt contract in `docs/plan/build-plan.md`
  - [ ] Add downstream product API specs/docs to `api-docs/`
  - [ ] Set `inventory.DefaultAssetPath` (if using the inventory API)
  - [ ] Review `targets.example.json` and `.env.example`
- [ ] Exit criteria
  - [ ] Zero template placeholders remain and CI is green on `main`

## Phase 1: Downstream client and read-only tools

- [ ] Downstream client (`internal/client/`)
  - [ ] Implement target API endpoints and response types
  - [ ] Configure TLS/cipher profile and verify CA pinning / retries
  - [ ] Unit tests against mock HTTP/TLS servers
- [ ] Read-only MCP tools (`internal/server/`)
  - [ ] Implement domain read tools and replace example status wiring
  - [ ] Verify parallel fan-out, partial errors, and `GO_MCP_TEMPLATE_MAX_RESULT` truncation
- [ ] Exit criteria
  - [ ] Read tools verified against mock servers and at least one real/lab target
  - [ ] No credentials or secrets in logs or tool outputs

## Phase 2: Prompts, reports, and exports

- [ ] Built-in prompts (`templates/`)
  - [ ] Replace `example_health_check.md` with domain prompt templates
  - [ ] Verify argument defaults, rendering, and hot-reload of custom templates
- [ ] Reports and exports
  - [ ] Customize `export_report` Markdown/CSV generation
  - [ ] Verify stdio, direct HTTP, and gateway-relayed download paths
- [ ] Exit criteria
  - [ ] Prompts and exports verified across all transport modes

## Phase 3: Write tools and gateway/inventory integration

- [ ] Write tools (or remove `example_write_action` if strictly read-only)
  - [ ] Enforce `fromGateway(req)` mTLS guard on every write tool
  - [ ] Implement preview/approval handshake (`preview`, `if_match`, ticket, change window)
- [ ] Platform integration
  - [ ] Verify inventory API target loading and credential release (bearer or mTLS)
  - [ ] Verify `gateway-mcp` mTLS enrollment, certificate rotation, and `/templates` listener isolation
- [ ] Exit criteria
  - [ ] Write tools and `/templates` are unreachable outside the gateway mTLS listener
  - [ ] Preview mode mutates nothing and apply mode validates `if_match`

## Phase 4: Hardening, operations, and release

- [ ] Quality and packaging
  - [ ] `golangci-lint run ./...`, `go test -race -count=1 ./...`, and `make docker` pass
  - [ ] Review `Dockerfile`, `docker-compose.yml`, `.env.example`, and `.goreleaser.yaml`
- [ ] Documentation and release
  - [ ] Update `README.md` and `AGENTS.md` with final tools, flags, and operational invariants
  - [ ] Cut initial tagged release (`v0.1.0` / `v1.0.0`) and verify published artifacts
- [ ] Exit criteria
  - [ ] Clean container deploy from `.env.example` passes health checks
  - [ ] Release artifacts (multi-arch images + binaries + checksums) verified

## Open items outside the phase lists

Follow-ups and manual checks that do not belong to a specific phase.

<!-- Add items here as they arise:
- [ ] #123: short description
-->
