# go-mcp-template

A Go Model Context Protocol (MCP) server built on the official
[`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk).
It runs over stdio or Streamable HTTP (`/mcp`), standalone with a JSON target
file or alongside the shared inventory API, with gateway-mcp mutual TLS
enrollment, embedded and hot-reloaded prompt templates, file export relay,
write-tool approval previews, and a downstream REST/TLS client supporting both
modern TLS 1.2+ and opt-in legacy cipher profiles.

<!-- template-bootstrap:start -->
## Getting started

Press **Use this template** on GitHub — or clone and re-init — then run the
bootstrap rename tool once:

```bash
go run ./tools/rename github.com/you/my-mcp
go mod tidy && go test ./... && go build ./...
```

It rewrites the module path, container image path (`ghcr.io/...`), application
name, environment-variable prefix (`GO_MCP_TEMPLATE_` → `MY_MCP_`), and copyright
headers across every text file in the repository, strips this section out of
`README.md` and `AGENTS.md`, and deletes `tools/rename/` afterwards. It uses
only the Go standard library so it behaves identically in PowerShell and bash.

| Flag | Effect |
| --- | --- |
| `-n` | Dry run — list what would change without writing anything |
| `-author`, `-email` | Copyright holder (defaults to `git config user.name`; email is added only with `-email`) |
| `-keep` | Leave `tools/rename` in place afterwards |

The application name defaults to the last element of the module path (ignoring
any `/vN` suffix); pass a second argument to choose a different one:

```bash
go run ./tools/rename github.com/you/my-mcp custom-name
```
<!-- template-bootstrap:end -->

## Project layout

```
.
├── main.go                       Entry point: flags, env vars, stdio/HTTP/mTLS startup
├── internal/
│   ├── client/                   Downstream REST/TLS client (modern & legacy ciphers, CA pinning, per-host slots, 503 retries)
│   ├── gatewaytls/               Gateway mTLS keypair, CSR enrollment, CA pinning/TOFU, live cert rotation, mTLS listener
│   ├── inventory/                Inventory API client, credential release, bearer check, mTLS client-cert auto-enrollment
│   ├── server/                   MCP server, Streamable HTTP, auth verifiers, slog logging, prompts, template API, exports, write guard
│   ├── targets/                  Target registry (standalone JSON file or inventory API with TTL caches)
│   └── templatehost/             Gateway-only /templates CRUD API confined with os.Root
├── templates/                    Built-in Markdown prompt templates embedded via //go:embed
├── custom_templates/             Local custom templates folder (git-ignored except README.txt)
├── api-docs/                     Downstream product API docs and OpenAPI/Swagger specs
├── docs/plan/                    Phased build plan, session handoff, progress checklist, and layout standard
├── targets.example.json          Example standalone target configuration
├── .env.example                  Documented environment variables
├── Dockerfile                    Multi-stage non-root Alpine container image
├── docker-compose.yml            Production-ready Compose stack (read-only rootfs, named volumes, networks)
├── .goreleaser.yaml              Cross-platform binary release configuration
├── .golangci.yml                 golangci-lint v2 configuration
├── .github/workflows/            CI, tagged releases (GHCR + GoReleaser), and release reminder
└── Makefile                      Common development tasks (`make help`)
```

## Tools

| Tool | What it does |
|---|---|
| `list_targets` | Lists the targets this server can reach (address, region, group). Contacts no target. |
| `get_target_status` | Queries live status from named targets (or all targets when omitted) in parallel, reporting per-target errors beside healthy results. |
| `export_report` | Generates a Markdown or CSV status report on the server and returns a download link (relayed through gateway-mcp or served under `GO_MCP_TEMPLATE_PUBLIC_URL`) or a local file path over stdio. |
| `example_write_action` | Demonstrates a gateway-only write tool with the approval preview handshake (`preview` phase, `if_match`, ServiceNow ticket validation, UTC change window, and caller identity). Replace with your real write tools. |

## Prompts & Custom Templates

Every Markdown file in `templates/` is embedded in the binary and served as an
MCP prompt. Front matter defines `name`, `title`, `description`, and
`arguments` (with `required` and `default`); `{{argument}}` placeholders in the
body are substituted at render time.

`--custom-templates` / `GO_MCP_TEMPLATE_CUSTOM_TEMPLATES` names an external folder
of custom `.md` templates layered on top of the built-ins:

- A custom template with the same name as a built-in replaces it; deleting it
  restores the built-in.
- The folder is rescanned every 30 seconds (and immediately after edits via the
  gateway template API).
- Malformed custom files are logged to stderr and skipped without breaking the
  rest.
- When connected to `gateway-mcp` over mutual TLS, the server exposes the
  `/templates` management API (`internal/templatehost`) **only** on the mTLS
  listener. The plain HTTP listener and stdio mode never expose it.

## Downstream TLS & Cipher Profiles

`internal/client` connects to downstream targets with:

- **Modern TLS by default:** TLS 1.2+ with AEAD cipher suites (`ModernCipherSuites`)
  and full certificate verification.
- **Opt-in Legacy TLS (`legacy_tls: true`):** TLS 1.0+ with `LegacyCipherSuites`
  (including CBC, RSA key exchange, and 3DES suites) for older enterprise
  appliances that cannot negotiate modern TLS.
- **CA pinning:** accepts raw PEM (`ca_cert_file`) or base64-encoded PEM
  (`ca_cert_base64` from the inventory), or per-target `skip_verify`.
- **Per-host concurrency slots & 503 retries:** serializes overlapping sessions
  to the same host while running different targets in parallel, retrying
  transient `503` responses with stepped backoff.

## Authentication & mTLS

### With the inventory API

Set `--inventory-server` / `INVENTORY_API_SERVER` (and update
`inventory.DefaultAssetPath` in `internal/inventory/client.go` to match your
inventory asset endpoint):

- **Static API key:** set `INVENTORY_BEARER_TOKEN` (or `INVENTORY_API_KEY`).
  Over HTTP, callers may either bring their own inventory API key or present
  `GO_MCP_TEMPLATE_TOKEN` to act with the process's key.
- **Inventory mTLS auto-enrollment:** point `INVENTORY_API_SERVER` at an
  `https://` URL without `INVENTORY_BEARER_TOKEN`. On start, the server
  generates a persistent ECDSA P-256 client certificate in
  `INVENTORY_IDENTITY_DIR`, enrolls its SPKI fingerprint with the inventory,
  and polls until approved.

### Standalone (without the inventory)

List targets in a JSON file (see `targets.example.json`), keeping passwords in
environment variables via `password_env`:

```sh
TARGET1_PASSWORD=... go-mcp-template --config targets.json
```

Over HTTP without the inventory, set `GO_MCP_TEMPLATE_TOKEN`; callers authenticate
with `Authorization: Bearer <token>`.

### Gateway mTLS

Instead of sharing `GO_MCP_TEMPLATE_TOKEN` with `gateway-mcp`:

1. Set `GATEWAY_ENROLL_URL` (e.g. `http://gateway-mcp-mcp-1:8090`) and
   `GATEWAY_SERVER_NAME`. On start, the server generates a persistent P-256 key,
   submits a CSR, and logs its fingerprint.
2. Approve it in the gateway (`Servers > Upstream enrollments`, or
   `gateway-cli enrollment approve <fingerprint>`).
3. The server installs the issued certificate and starts the mTLS listener on
   `GATEWAY_TLS_LISTEN` (default `:8443`), admitting only clients with the
   gateway's client certificate (`urn:gateway-mcp:gateway`) signed by the
   pinned/remembered gateway CA.
4. Certificates renew automatically without a restart. Write tools and the
   `/templates` API accept calls exclusively over this listener.

## Exported Files

| Call arrived via | Behavior |
|---|---|
| `gateway-mcp` (mTLS listener or `io.gateway-mcp/relay` in `_meta`) | Held in memory for 15 minutes; result `_meta` includes `io.gateway-mcp/files` so the gateway relays the download link. |
| Direct HTTP | Served at `<GO_MCP_TEMPLATE_PUBLIC_URL>/exports/<id>/<name>` for 15 minutes (128-bit random ID). |
| Stdio | Written to `GO_MCP_TEMPLATE_EXPORT_DIR` (default `<tempdir>/go-mcp-template-exports`) and the path is returned. |

## Optional: Shared History Service

If your MCP server participates in the shared history service
(`github.com/lstandifer/history/sdk`), add it to `go.mod`, wire
`HISTORY_API_SERVER` and `HISTORY_API_KEY` in `main.go` and
`docker-compose.yml`, and register its tools alongside yours in
`internal/server/tools.go`. It is omitted from the template's `go.mod` so the
template builds and tests cleanly without private repository credentials.

## Configuration

| Flag | Environment | Meaning |
|---|---|---|
| `--config` | `GO_MCP_TEMPLATE_CONFIG` | Standalone JSON targets file |
| `--inventory-server` | `INVENTORY_API_SERVER` | Inventory API server URL or hostname |
| `--inventory-port` | `INVENTORY_API_PORT` | Inventory API port when not in server URL |
| `--inventory-token` | `INVENTORY_BEARER_TOKEN` / `INVENTORY_API_KEY` | Inventory API bearer token |
| `--inventory-skip-tls-verify` | `INVENTORY_SKIP_TLS_VERIFY` | Skip TLS verification for inventory API |
| `--inventory-ca-file` | `INVENTORY_CA_FILE` | CA bundle for inventory API |
| `--inventory-identity-dir` | `INVENTORY_IDENTITY_DIR` | Directory for inventory mTLS client cert/key |
| | `INVENTORY_MTLS` | Explicitly force `true`/`false` for inventory mTLS |
| `--listen` | `GO_MCP_TEMPLATE_LISTEN` | Streamable HTTP listen address (e.g. `:8091`); empty = stdio |
| | `GO_MCP_TEMPLATE_TOKEN` | Static bearer token for HTTP callers |
| | `GO_MCP_TEMPLATE_MAX_RESULT` | Max tool answer bytes before truncation (default `1000000`) |
| | `GO_MCP_TEMPLATE_PUBLIC_URL` | Base URL for direct HTTP export download links |
| | `GO_MCP_TEMPLATE_EXPORT_DIR` | Export directory in stdio mode |
| | `GO_MCP_TEMPLATE_STATE_DIR` | Directory for persistent server state |
| `--custom-templates` | `GO_MCP_TEMPLATE_CUSTOM_TEMPLATES` | Folder of custom `.md` prompt templates |
| | `GATEWAY_ENROLL_URL` | Gateway enrollment URL (enables gateway mTLS) |
| | `GATEWAY_SERVER_NAME` | This server's name in gateway-mcp |
| | `GATEWAY_TLS_LISTEN` | Gateway mTLS listen address (default `:8443`) |
| | `GATEWAY_TLS_DIR` | Persistent directory for gateway mTLS key/cert/CA |
| | `GATEWAY_CA_FINGERPRINT` | Optional `sha256:<hex>` pin for the gateway CA |
| `--version` | | Print version and exit |

## Development

```bash
make help    # list targets
make check   # fmt + vet + test
make build   # build into bin/, stamped with the git tag
make docker  # build the local container image
```

## Docker

```sh
cp .env.example .env
docker compose up -d --build
```

## Releases

Pushing a `v*` tag triggers `.github/workflows/release.yml`, which gates on CI,
publishes multi-arch (`linux/amd64`, `linux/arm64`) images to
`ghcr.io/lstandifer/go-mcp-template`, and publishes cross-platform binaries via
GoReleaser:

```sh
git tag -a v0.1.0 -m "Release v0.1.0" && git push origin v0.1.0
```
