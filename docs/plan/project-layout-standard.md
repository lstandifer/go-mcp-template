# Project Layout Standard

Reference conventions for the `go-mcp-template` Go MCP server repository. Use
this file when adding packages, tools, deployment files, CI checks, or docs,
and when reviewing a repository that has drifted.

Each rule is marked:

- **MUST**: follow it. Breaking it has already caused a real failure.
- **SHOULD**: the default. Break it only for a reason you write down.
- **AVOID**: patterns known to create maintenance or security problems.

---

## 1. Repository layout

`go-mcp-template` is a single-service Go MCP server without subcommands, so
`main.go` owns CLI flags, environment wiring, signal handling, and transport
startup while all domain logic lives under `internal/`.

```
.
├── .github/workflows/       # CI, tagged releases, and release reminders
├── main.go                  # Entry point: flags, env wiring, stdio/HTTP/mTLS startup
├── internal/
│   ├── client/              # Downstream target REST/TLS client
│   ├── gatewaytls/          # Stdlib-only: gateway mTLS enrollment, CA pin/TOFU, cert rotation
│   ├── inventory/           # Stdlib-only: inventory client, credential release, mTLS enroll
│   ├── server/              # MCP server, tools, prompts, HTTP/auth, exports, write guard
│   ├── targets/             # Target registry (standalone JSON or inventory API)
│   └── templatehost/        # Stdlib-only: gateway-only /templates CRUD confined with os.Root
├── templates/               # Built-in Markdown prompt templates (embedded via //go:embed)
├── custom_templates/        # Local custom prompt templates (git-ignored except README.txt)
├── api-docs/                # Downstream product API docs and OpenAPI/Swagger specs (excluded from Docker image)
├── docs/
│   ├── plan/                # Build plan, handoff, progress checklist, and this standard
│   ├── adr/                 # Optional: architecture decision records (NNNN-title.md)
│   └── notes/               # Optional: dated one-off investigations or reusable write-ups
├── targets.example.json     # Example standalone target configuration
├── .env.example             # Documented environment variables (.env is git-ignored)
├── Dockerfile               # Multi-stage non-root container image
├── docker-compose.yml       # Production-ready Compose stack
├── .dockerignore            # Excludes .git, docs/, api-docs/, build outputs, and custom_templates
├── .goreleaser.yaml         # Cross-platform binary release configuration
├── .golangci.yml            # golangci-lint v2 configuration
├── Makefile                 # Common development tasks (Git Bash / WSL / Linux / macOS)
├── AGENTS.md                # Architecture table, session rules, commands, and invariants
├── CLAUDE.md                # Single line `@AGENTS.md` so Claude Code loads AGENTS.md
└── README.md                # Overview, layout, tools, configuration, and quick start
```

Rules:

- **MUST** keep `internal/gatewaytls`, `internal/inventory`, and
  `internal/templatehost` restricted to the Go standard library so they remain
  portable across MCP server repositories.
- **MUST** use a full module path (`github.com/<owner>/<repo>`), never a bare
  name.
- **SHOULD** keep the repository root free of loose notes, scratch files, or
  build outputs. Build into `bin/` (git-ignored); put one-off reports in
  `docs/notes/`.
- **SHOULD** keep domain code under `internal/` in short lowercase packages with
  no underscores (`client`, `targets`, `server`). **AVOID** `_controller`,
  `_service`, or `_handlers` suffixes.

---

## 2. Go code, platform files, and tests

- **MUST** return errors wrapped with `%w` and context. Never `panic` or call
  `os.Exit` outside `main.go` and `tools/`.
- **MUST** log with structured `log/slog` to **stderr** — never stdout, because
  stdout carries the MCP stdio transport.
- **MUST NOT** name a file `<anything>_<goos>.go` or `<anything>_<goarch>.go`
  unless you intend that build constraint: Go applies it silently from the
  filename.
- When OS-specific code is needed, **MUST** keep syscalls/file/exec logic in
  `<concern>_<goos>.go` with a `//go:build` fallback (`<concern>_other.go` or
  `<concern>_unsupported.go`), and keep all parsing in untagged files so CI can
  test it on Linux.
- **MUST** keep unit tests free of live infrastructure (use `httptest.Server`,
  temp dirs, and fakes). Tests that require real hardware or networks belong in
  `*_live_test.go` and skip unless explicitly enabled by an environment variable.
- **SHOULD** place tests beside the code (`foo.go`, `foo_test.go`) and put
  reusable fakes in `<pkg>test/` when shared across packages.

---

## 3. MCP security boundaries

- **MUST** mount the `/templates` API (`internal/templatehost`) **only** on the
  gateway mTLS listener (`gatewayHandler`), never on the plain HTTP listener.
- **MUST** gate every write tool on `fromGateway(req)` (the mTLS listener mark),
  **never** on `viaGateway(req)` (which accepts a client-settable `_meta` relay
  flag).
- **MUST NOT** log or return target credentials, bearer tokens, passwords, or
  private keys in logs, errors, or MCP tool results. Keep released secrets in
  memory with short TTLs.
- **MUST** default downstream connections to TLS 1.2+ with Go's secure defaults.
  Use `LegacyTLS: true` in `internal/client` only for legacy appliances that
  cannot negotiate modern TLS, with explicit `//nolint:gosec` justification.
- **MUST** pass write tools through the approval preview handshake (`preview` ->
  `if_match` -> apply) with no side effects during preview.

---

## 4. Configuration, secrets, and containers

- Configuration precedence **SHOULD** stay consistent:
  **flag > environment variable > config file > built-in default**.
- Environment variables **SHOULD** share the `GO_MCP_TEMPLATE_` prefix.
- **MUST** read secrets from environment variables or files (`password_env`,
  mounted files), never from CLI flags (flags appear in process listings).
- **MUST** git-ignore `.env`, `.env.*` (except `.env.example`), `targets.json`,
  and local `custom_templates/*` (except `README.txt`).
- **SHOULD** document every secret, key, or token in `.env.example` with a
  comment above it explaining:
  1. what it is for;
  2. how to generate it (or where to copy it from);
  3. what happens if it changes or is lost.
- **MUST** run the container as a non-root user and pre-create writable state
  directories owned by that UID in the `Dockerfile` so fresh named volumes start
  writable.
- **MUST** keep `.dockerignore` up to date so `.git`, `docs/`, `api-docs/`,
  `custom_templates`, and local build outputs are never sent in the Docker
  build context.

---

## 5. CI, versioning, and releases

- **MUST** read the Go version from `go.mod` (`go-version-file: go.mod`) in CI
  workflows rather than hard-coding it.
- **MUST** use `fetch-depth: 0` in release jobs that stamp versions with
  `git describe --tags`; shallow clones silently ship `dev`.
- **MUST** keep version stamping (`-X main.version=...`) consistent across
  `Makefile`, `Dockerfile`, and `.goreleaser.yaml`.
- **SHOULD** keep `Makefile` targets standard (`help`, `build`, `run`, `install`,
  `test`, `cover`, `lint`, `fmt`, `vet`, `tidy`, `check`, `docker`, `clean`) and
  document the equivalent plain `go` commands in `README.md` and `AGENTS.md` for
  PowerShell users.

---

## 6. Documentation and session continuity

| File | Contains |
| --- | --- |
| `README.md` | What the server does, layout, tools, prompts, auth/mTLS, configuration, and quick start |
| `AGENTS.md` | Package table, session/checklist workflow, commands, and non-negotiable invariants |
| `CLAUDE.md` | The single line `@AGENTS.md` so Claude Code loads it automatically |
| `api-docs/` | Downstream product OpenAPI/Swagger specs and API reference docs (never commit secrets) |
| `docs/plan/build-plan.md` | Vision, architecture decisions, tool/prompt contract, and phased roadmap with exit criteria |
| `docs/plan/handoff.md` | Current state, user action items, ordered next steps, and working notes for clean-context restarts |
| `docs/plan/progress-checklist.md` | Phase-by-phase progress checklist and top-level status table |
| `docs/plan/project-layout-standard.md` | This standard |
| `docs/adr/NNNN-title.md` | Optional: one architecture decision per file (context, decision, consequences) |
| `docs/notes/` | Optional: dated one-off investigations or reusable implementation guides |

- **MUST** commit `AGENTS.md` and `CLAUDE.md` so fresh clones retain the rules.
- **SHOULD** keep `AGENTS.md` concise (about 250 lines at most) because every
  agent session loads all of it. Write invariants as **rule, then why**.
- **MUST** keep copyright headers free of email addresses (name only).
