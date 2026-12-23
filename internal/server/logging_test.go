/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/inventory"
	"github.com/lstandifer/go-mcp-template/internal/targets"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func post(t *testing.T, url, bearer string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestHTTPLogging(t *testing.T) {
	var out syncBuffer
	logger := slog.New(slog.NewTextHandler(&out, nil))

	verify, _ := Verifier(nil, "s3cret")
	srv := httptest.NewServer(Handler(mcp.NewServer(&mcp.Implementation{Name: "t"}, nil), verify, logger, nil))
	defer srv.Close()

	if code := post(t, srv.URL, "leaked-token"); code != 401 {
		t.Fatalf("wrong token = %d", code)
	}
	if _, err := http.Get(srv.URL + "/healthz"); err != nil {
		t.Fatal(err)
	}

	logs := out.String()
	for _, want := range []string{"level=WARN msg=\"bearer check failed\"", "level=WARN msg=\"http request\"", "status=401", "path=/mcp"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "leaked-token") {
		t.Errorf("logs hold the token:\n%s", logs)
	}
	if strings.Contains(logs, "/healthz") {
		t.Errorf("logs hold the health check:\n%s", logs)
	}
}

func TestHTTPLoggingInventoryDown(t *testing.T) {
	var out syncBuffer
	logger := slog.New(slog.NewTextHandler(&out, nil))

	inv, _ := inventory.New("http://127.0.0.1:1", "", false)
	verify, _ := Verifier(inv, "")
	srv := httptest.NewServer(Handler(mcp.NewServer(&mcp.Implementation{Name: "t"}, nil), verify, logger, nil))
	defer srv.Close()

	if code := post(t, srv.URL, "inv_x"); code != 500 {
		t.Fatalf("inventory down = %d", code)
	}
	logs := out.String()
	for _, want := range []string{"level=ERROR msg=\"bearer check failed\"", "calling the inventory", "status=500"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
}

func TestLogCalls(t *testing.T) {
	var out syncBuffer
	logger := slog.New(slog.NewTextHandler(&out, nil))

	f := newFixture(t)
	inv, _ := inventory.New(f.inv.URL, "inv_good", false)
	server := New(targets.NewInventory(inv), inv, "test")
	server.AddReceivingMiddleware(logCalls(logger))
	session := connect(t, server)

	if _, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_targets"}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_target_status", Arguments: map[string]any{"targets": []string{"nosuch"}},
	}); err != nil {
		t.Fatal(err)
	}

	logs := out.String()
	for _, want := range []string{"level=INFO msg=\"tool call\" tool=list_targets", "level=WARN msg=\"tool call returned an error\" tool=get_target_status"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
}
