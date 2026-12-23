# AGENTS.md

Guidance for coding agents and people working in this repository.

## What this repo is

go-mcp-template: a Go Model Context Protocol (MCP) server using the official
`github.com/modelcontextprotocol/go-sdk`, serving over stdio or Streamable HTTP
at `/mcp`, with gateway-mcp mutual TLS enrollment, inventory API integration
(bearer token or mTLS auto-enrollment), embedded and hot-reloaded prompt
templates, gateway template management API, file export relay, write-tool
approval preview handshake, and a downstream REST/TLS client with configurable
cipher profiles (modern default + legacy appliance support). The build plan is
`docs/plan/build-plan.md`; the layout rules are
`docs/plan/project-layout-standard.md`.

**Starting a session:** read `docs/plan/handoff.md` (where the current phase
stands and what is next) before anything else. Work goes issue by issue; each
ends at a checkpoint: PR merged with CI green, `docs/plan/handoff.md` updated
in that PR, and a note that the context can be cleared. A new session needs
only this file, the current phase in `docs/plan/build-plan.md`, and
`docs/plan/handoff.md`.

**Progress checklist:** `docs/plan/progress-checklist.md` tracks every phase's
items and substeps. Update it twice per item. When you start one, append
`(started YYYY-MM-DD)` to its line in the branch's first commit. When it is
done, tick it (`[x]`), drop the started marker, and add the issue or PR number
in the PR that finishes it. When every substep under a parent is ticked, tick
the parent too, and keep the summary table at the top in step with the phase's
status. Add a line for any new issue or follow-up under its phase, or under
"Open items outside the phase lists" if it belongs to no phase.

| Path | What |
| --- | --- |
| `main.go` | CLI flags, environment wiring, signal handling, stdio / HTTP / mTLS startup |
| `internal/gatewaytls/` | Gateway mTLS keypair, CSR enrollment, CA pinning/TOFU, live cert rotation, mTLS listener |
| `internal/inventory/` | Inventory API client, credential release, and mTLS client-cert auto-enrollment |
| `internal/templatehost/` | Gateway-only `/templates` CRUD API (built-in read-only, custom read/write via `os.Root`) |
| `internal/client/` | Downstream target REST/TLS client: modern & legacy cipher suites, CA bundle/base64, per-host session slots, 503 retry |
| `internal/targets/` | Target registry backed by either a standalone JSON config file or the inventory API (with TTL caches) |
| `internal/server/` | MCP server, tools, Streamable HTTP + auth verifier, logging, prompts, template API wiring, exports, write/preview guard |
| `templates/` | Built-in Markdown prompt templates embedded into the binary via `//go:embed` |
| `custom_templates/` | Local custom prompt template folder (git-ignored except `README.txt`) |
| `api-docs/` | Downstream product API documentation and OpenAPI/Swagger specifications (excluded from Docker image) |
| `docs/plan/` | Phased build plan, session handoff, progress checklist, and project layout standard |

<!-- template-bootstrap:start -->
**This repository is a GitHub template.** In a new copy, run `go run ./tools/rename github.com/you/my-mcp` once. It
rewrites the module path, container image reference, app name, env prefix and copyright headers everywhere, removes
this paragraph and the README's bootstrap section, and deletes `tools/rename/`. Until then, keep `tools/rename`
working: its tests pin what it must rewrite.
<!-- template-bootstrap:end -->

## Commands

```bash
go mod tidy && go mod verify
gofmt -l .
go vet ./...
go test -race -count=1 ./...     # without a C compiler (plain Windows), drop -race
go build ./...
make build                       # bin/, stamped with the git tag
```

**Done means** formatting, vet, tests, and build all pass.

## Code rules

- **Errors:** return them wrapped with `%w` and context. Never `panic` or call `os.Exit` outside `main.go` and `tools/`.
- **Logging:** structured logging via `log/slog` to stderr (never stdout — stdout is the MCP stdio transport). Never log tokens, passwords, or private keys.
- **Keep shared packages in step:** `internal/gatewaytls`, `internal/inventory`, and `internal/templatehost` use only the standard library so they stay portable across MCP server repositories.
- **Security boundaries:**
  - The `/templates` API (`templatehost`) MUST be mounted only on the gateway mTLS listener (`gatewayHandler`), never on the plain HTTP listener.
  - Write tools MUST check `fromGateway(req)` (the mTLS listener mark), NOT `viaGateway(req)` (which accepts a client-settable `_meta` relay flag).
  - Never send target credentials to the model; keep released secrets in memory with short TTLs.
- **TLS & Ciphers:** default to TLS 1.2+ with Go's secure defaults. Use `LegacyTLS: true` in `internal/client` only for legacy appliances that cannot negotiate modern TLS, with explicit `//nolint:gosec` justification.
- **Headers:** copyright lines carry a name only, never an email address.
