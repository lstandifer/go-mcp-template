# Handoff

Where the work stands, for a session that starts with a clear context. Read
`AGENTS.md`, the current phase in [`build-plan.md`](build-plan.md), and this
file; then pick up the item named under **Next, in order**. Nothing else from
earlier sessions is needed.

**Checkpoints.** Each issue ends at one: its PR merged (CI green), this file
updated in that PR, and the session says it is a good point to clear context.
Update this file in the PR that finishes the work, never afterwards, so it is
never behind `main`. Keep it short: state and next steps, not history (that is
in git and the issues).

## Phase 0: Bootstrap and foundations (not started)

**In place from the template:**

- MCP server core over stdio and Streamable HTTP (`/mcp`) in `internal/server/`
- Downstream REST/TLS client with modern default + opt-in legacy ciphers, CA
  pinning, per-host session slots, and 503 retry in `internal/client/`
- Target registry (standalone JSON file or inventory API with TTL caches) in
  `internal/targets/`
- Stdlib-only shared packages: `internal/gatewaytls/` (mTLS enrollment & live
  cert rotation), `internal/inventory/` (credential release & mTLS
  auto-enrollment), and `internal/templatehost/` (gateway-only `/templates`
  CRUD API)
- Example tools (`list_targets`, `get_target_status`, `export_report`,
  `example_write_action`) and embedded prompt (`templates/example_health_check.md`)
- Container image (`Dockerfile`), Compose stack (`docker-compose.yml`), CI, and
  GoReleaser workflows

## For the user

- [ ] Decide the module path, target system name, and initial tool scope, then
  run `go run ./tools/rename <module-path>` (if starting from the template).
- [ ] Confirm whether this server will connect to the inventory API (and which
  asset endpoint `inventory.DefaultAssetPath` should use) and whether write
  tools are in scope for v1.

## Next, in order

1. **Bootstrap the repository (Phase 0):** run `tools/rename`, add the
   downstream product's API specs/docs to `api-docs/`, fill in
   [`build-plan.md`](build-plan.md) with the concrete downstream API and tool
   contract, and update [`progress-checklist.md`](progress-checklist.md).
2. **Implement the downstream client (Phase 1):** add API calls and mock-server
   tests in `internal/client/`, then wire the real read-only tools in
   `internal/server/`.
3. **Prompts and exports (Phase 2):** replace `templates/example_health_check.md`
   with real prompts and tailor `export_report`.

## State outside the repo

<!-- Record non-secret details about lab targets, gateway-mcp enrollment state,
or inventory endpoints used for testing. Never record passwords, tokens, or
private keys here. -->

- None yet.

## Working notes

- On plain Windows without a C compiler, drop `-race` from `go test`:
  `go test -count=1 ./...`.
- `Makefile` targets assume Git Bash, WSL, or Linux/macOS; on plain PowerShell,
  run the `go` commands listed in `AGENTS.md` directly.
- Keep `internal/gatewaytls`, `internal/inventory`, and `internal/templatehost`
  free of third-party dependencies so they stay portable across MCP servers.
