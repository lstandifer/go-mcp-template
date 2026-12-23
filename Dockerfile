# The go-mcp-template server, serving Streamable HTTP at /mcp on :8091.
ARG VERSION=dev

FROM golang:1.27-alpine AS builder
ARG VERSION

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
      -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/go-mcp-template .

FROM alpine:latest

# The state, identity and gateway-tls folders exist and belong to the service
# user in the image, so a new named volume mounted there starts out writable
# (Docker copies the image folder's ownership into an empty volume).
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 mcp \
    && mkdir -p /var/lib/go-mcp-template/custom_templates \
       /var/lib/go-mcp-template/identity \
       /var/lib/go-mcp-template/gateway-tls \
       /var/lib/go-mcp-template/state \
    && chown -R mcp:mcp /var/lib/go-mcp-template

WORKDIR /home/mcp
COPY --from=builder /out/go-mcp-template /usr/local/bin/go-mcp-template

# Built-in prompt templates are embedded in the binary. Custom templates live in
# /var/lib/go-mcp-template/custom_templates on the named volume mounted by
# docker-compose.yml. The gateway creates, edits and deletes them over mutual
# TLS; one named like a built-in template replaces it.

# Not root: it writes only to the folders above. Credentials read from the
# inventory live in memory for a few minutes and are never written down.
USER mcp

# Point INVENTORY_API_SERVER at the inventory api, or mount a target config and
# set GO_MCP_TEMPLATE_CONFIG (plus GO_MCP_TEMPLATE_TOKEN for callers to present).
ENV GO_MCP_TEMPLATE_LISTEN=:8091
ENV GO_MCP_TEMPLATE_CUSTOM_TEMPLATES=/var/lib/go-mcp-template/custom_templates
ENV GO_MCP_TEMPLATE_STATE_DIR=/var/lib/go-mcp-template/state

EXPOSE 8091

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:8091/healthz || exit 1

ENTRYPOINT ["go-mcp-template"]
