/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/inventory"
	"github.com/lstandifer/go-mcp-template/internal/targets"
)

type fixture struct {
	target *httptest.Server
	inv    *httptest.Server
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		if u != "svc" || p != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/status" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":    "target01",
				"version": "1.2.3",
				"healthy": true,
				"details": "all systems nominal",
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(target.Close)

	inv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer inv_good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/auth/me":
			_, _ = w.Write([]byte(`{"user":"tester"}`))
		case "/api/inventory/targets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"msg": map[string]any{
					"array": []map[string]any{
						{"name": "target01", "ip_or_fqdn": target.URL, "region": "us-west", "group": "group-a", "credential_id": "cred-1"},
					},
				},
			})
		case "/api/credentials/cred-1/secret":
			_ = json.NewEncoder(w).Encode(inventory.Secret{Name: "svc", Username: "svc", Password: "pw"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(inv.Close)

	return &fixture{target: target, inv: inv}
}

func connect(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
	t1, t2 := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	go func() { _ = server.Run(ctx, t1) }()

	c := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
	sess, err := c.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

func TestListAndStatusTools(t *testing.T) {
	f := newFixture(t)
	inv, err := inventory.New(f.inv.URL, "inv_good", false)
	if err != nil {
		t.Fatal(err)
	}
	sess := connect(t, New(targets.NewInventory(inv), inv, "test"))

	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_targets"})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError || !strings.Contains(text, `"target01"`) {
		t.Fatalf("list_targets = %v %s", res.IsError, text)
	}

	res, err = sess.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_target_status"})
	if err != nil {
		t.Fatal(err)
	}
	text = res.Content[0].(*mcp.TextContent).Text
	if res.IsError || !strings.Contains(text, `"healthy":true`) || !strings.Contains(text, `"1.2.3"`) {
		t.Fatalf("get_target_status = %v %s", res.IsError, text)
	}
}
