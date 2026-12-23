/*
Copyright © 2026 Leslie Standifer
*/

// Package server serves managed targets to AI assistants over the Model Context
// Protocol (stdio or Streamable HTTP), with optional gateway-mcp mTLS,
// inventory integration, hot-reloaded prompt templates, file export relay, and
// write-tool approval previews.
package server

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/inventory"
	"github.com/lstandifer/go-mcp-template/internal/targets"
)

const instructions = `Tools for go-mcp-template. Replace these instructions with a concise guide
describing your server's tools, safety rules, and prompt templates.

list_targets names the targets this server can reach.
get_target_status reads status from one or more targets in parallel (omit targets for all).
export_report builds a Markdown or CSV report file on the server and returns a download link or path.
example_write_action demonstrates a gateway-only write tool with the approval preview handshake;
when the gateway answers that approval is required, give the user the review link and stop.`

// srv holds shared dependencies for all MCP tools.
type srv struct {
	reg targets.Registry

	// inv is the inventory api client, nil when targets come from a config file.
	inv *inventory.Client

	// exports hands generated files to the caller; nil leaves exporting off.
	exports *Exports

	// stateDir is where stateful tools persist data (optional).
	stateDir string

	// isGateway decides whether a write tool may run: fromGateway except in tests.
	isGateway func(*mcp.CallToolRequest) bool

	// caller extracts the caller identity from gateway metadata: callerIdentity except in tests.
	caller func(*mcp.CallToolRequest) string
}

// Option configures New.
type Option func(*srv)

// WithExports enables export tools to deliver files through e.
func WithExports(e *Exports) Option {
	return func(s *srv) { s.exports = e }
}

// WithState configures the directory for persistent server state.
func WithState(dir string) Option {
	return func(s *srv) { s.stateDir = dir }
}

// New builds the MCP server and registers its tools. inv may be nil.
func New(reg targets.Registry, inv *inventory.Client, version string, opts ...Option) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "go-mcp-template",
		Title:   "go-mcp-template",
		Version: version,
	}, &mcp.ServerOptions{Instructions: instructions})

	s := &srv{
		reg:       reg,
		inv:       inv,
		isGateway: fromGateway,
		caller:    callerIdentity,
	}
	for _, o := range opts {
		o(s)
	}
	s.addTools(server)

	return server
}
