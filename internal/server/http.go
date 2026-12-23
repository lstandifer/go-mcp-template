/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/gatewaytls"
	"github.com/lstandifer/go-mcp-template/internal/inventory"
)

// keyField is where the verifier leaves the caller's inventory api key in
// auth.TokenInfo.Extra, for callerKey to hand to the inventory.
const keyField = "inventory_key"

// viaField marks, in auth.TokenInfo.Extra, a request that came from
// gateway-mcp over its mutual-TLS listener.
const viaField = "via"

// Verifier decides who may call the server over http.
//
// A caller presenting the static token (GO_MCP_TEMPLATE_TOKEN) is accepted, and
// its inventory calls use the process's own inventory api key
// (INVENTORY_BEARER_TOKEN), if one is set. With the inventory, a caller may
// instead bring their own inventory api key: it is checked with the inventory,
// and then used for every inventory call that request makes.
func Verifier(inv *inventory.Client, token string) (auth.TokenVerifier, error) {
	if inv == nil && token == "" {
		return nil, errors.New("over http, set GO_MCP_TEMPLATE_TOKEN or configure an inventory server")
	}

	return func(ctx context.Context, presented string, _ *http.Request) (*auth.TokenInfo, error) {
		if token != "" && subtle.ConstantTimeCompare([]byte(presented), []byte(token)) == 1 {
			return &auth.TokenInfo{Extra: map[string]any{keyField: ""}}, nil
		}
		if inv != nil {
			ok, err := inv.Check(ctx, presented)
			if err != nil {
				return nil, fmt.Errorf("checking the key with the inventory: %w", err)
			}
			if ok {
				return &auth.TokenInfo{Extra: map[string]any{keyField: presented}}, nil
			}
		}
		return nil, fmt.Errorf("%w: wrong token", auth.ErrInvalidToken)
	}, nil
}

// VerifierWithGateway is Verifier plus the gateway over mutual TLS: a request
// that arrived on gw's mTLS listener with the gateway's client certificate is
// accepted as a static-token caller (the process's own inventory key), with
// no token at all. Without gw it is Verifier. With gw, the static token and
// the inventory become optional.
func VerifierWithGateway(inv *inventory.Client, token string, gw *gatewaytls.Manager) (auth.TokenVerifier, error) {
	if gw == nil {
		return Verifier(inv, token)
	}
	var next auth.TokenVerifier
	if inv != nil || token != "" {
		v, err := Verifier(inv, token)
		if err != nil {
			return nil, err
		}
		next = v
	}
	return func(ctx context.Context, presented string, r *http.Request) (*auth.TokenInfo, error) {
		if gw.IsGateway(r) {
			return &auth.TokenInfo{Extra: map[string]any{keyField: "", viaField: "gateway"}}, nil
		}
		if next == nil {
			return nil, fmt.Errorf("%w: only the gateway (over mTLS) may call this server", auth.ErrInvalidToken)
		}
		return next(ctx, presented, r)
	}, nil
}

// ServeHTTP runs the server over MCP's Streamable HTTP transport, stateless,
// until ctx ends. With gw, the same handler is also served on gw's mTLS
// listener once the gateway has approved this server.
func ServeHTTP(ctx context.Context, server *mcp.Server, addr string, verify auth.TokenVerifier, exports *Exports, gw *gatewaytls.Manager, tpl TemplateAPI) error {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	server.AddReceivingMiddleware(logCalls(logger))
	handler := Handler(server, verify, logger, exports)

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	if gw != nil {
		go func() {
			if err := gw.Serve(ctx, gatewayHandler(handler, gw, tpl, logger)); err != nil {
				logger.Error("gateway mTLS listener stopped", "addr", gw.Listen(), "err", err)
			}
		}()
	}

	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	logger.Info("mcp server listening", "addr", addr, "path", "/mcp")

	select {
	case err := <-errs:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

// Handler routes /mcp (behind the bearer check), /healthz, and, when exports
// is set, /exports/{id}/{name} (guarded by the file's random 128-bit ID).
func Handler(server *mcp.Server, verify auth.TokenVerifier, logger *slog.Logger, exports *Exports) http.Handler {
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, Logger: logger})

	protected := auth.RequireBearerToken(logVerifier(logger, verify),
		&auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(handler)

	mux := http.NewServeMux()
	mux.Handle("/mcp", protected)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	if exports != nil {
		mux.Handle("GET /exports/{id}/{name}", exports)
	}
	return logRequests(logger, mux)
}

// viaGateway says a call came from gateway-mcp, which relays exported files:
// over its mTLS listener, or with the gateway's relay flag in the call's _meta.
func viaGateway(req *mcp.CallToolRequest) bool {
	if req == nil {
		return false
	}
	if req.Extra != nil && req.Extra.TokenInfo != nil && req.Extra.TokenInfo.Extra[viaField] == "gateway" {
		return true
	}
	if req.Params != nil {
		if on, _ := req.Params.GetMeta()[RelayRequestKey].(bool); on {
			return true
		}
	}
	return false
}

// callerKey is the inventory api key the request arrived with over http, or
// "" over stdio or for a static-token caller, where the process's own is used.
func callerKey(req *mcp.CallToolRequest) string {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return ""
	}
	key, _ := req.Extra.TokenInfo.Extra[keyField].(string)
	return key
}
