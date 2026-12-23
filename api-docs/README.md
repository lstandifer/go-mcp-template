# api-docs

Product API documentation and specifications for the downstream system that
`go-mcp-template` integrates with.

## What goes here

- Vendor OpenAPI / Swagger specifications (`.yaml`, `.json`), versioned per
  product release when the API evolves across versions (for example,
  `v1.spec.yaml`, `v2.spec.yaml`).
- Official REST/RPC reference guides, schema definitions, error-code tables,
  and endpoint notes.
- Source notes recording where the specs were fetched from and how to refresh
  them when a new product release ships.

## Why keep it in the repository

- Gives developers and coding agents an authoritative local reference for
  endpoint paths, query parameters, pagination, and response fields without
  guessing.
- Serves as the input directory if you add a spec-driven endpoint catalog or
  client generator (for example, under `cmd/` or `tools/`).

## Rules

- **Never commit secrets or live environment data:** no API keys, tokens,
  passwords, private keys, or real production captures.
- **Excluded from container images:** `api-docs/` is listed in `.dockerignore`
  so vendor specs are never sent to the Docker build context or baked into the
  image. If the server needs spec metadata at runtime, generate a compact
  artifact under `internal/` and embed only that.
