/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"log/slog"
	"net/http"

	"github.com/lstandifer/go-mcp-template/internal/gatewaytls"
	"github.com/lstandifer/go-mcp-template/internal/templatehost"
)

// TemplateAPI is the template store the gateway manages over mutual TLS: the
// built-in templates (read-only) and the custom ones, which the gateway may
// create, edit, rename and delete. Store nil leaves the API out.
type TemplateAPI struct {
	Store *templatehost.Store
	// Changed makes the server reload its prompts after a write
	// (WatchPrompts' return value).
	Changed func()
}

// gatewayHandler is what the gateway mTLS listener serves: the MCP handler
// plus the template API. No other listener carries the API, and stdio mode
// has no listener at all, so templates can be edited only by the gateway.
func gatewayHandler(handler http.Handler, gw *gatewaytls.Manager, tpl TemplateAPI, logger *slog.Logger) http.Handler {
	if tpl.Store == nil {
		return handler
	}
	return templatehost.Wrap(handler, templatehost.Options{
		Store:   tpl.Store,
		Allow:   gw.IsGateway,
		Changed: tpl.Changed,
		Log:     logger,
	})
}
