/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/inventory"
	"github.com/lstandifer/go-mcp-template/internal/targets"
)

func TestExportRelayedForGateway(t *testing.T) {
	f := newFixture(t)
	inv, _ := inventory.New(f.inv.URL, "inv_good", false)
	exports := NewExports("", "")
	verify, _ := Verifier(inv, "s3cret")
	srv := httptest.NewServer(Handler(New(targets.NewInventory(inv), inv, "test", WithExports(exports)), verify, slog.New(slog.DiscardHandler), exports))
	defer srv.Close()
	session := connect(t, New(targets.NewInventory(inv), inv, "test", WithExports(exports)))
	args := map[string]any{"output": "csv"}

	// Not from the gateway and no public URL or dir: exports are off.
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "export_report", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; !res.IsError || !strings.Contains(text, "gateway-mcp") {
		t.Fatalf("direct call without public URL = %v %q", res.IsError, text)
	}

	// From the gateway (relay flag): held and named in _meta.
	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "export_report", Arguments: args, Meta: mcp.Meta{RelayRequestKey: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		t.Fatal(text)
	}
	var out struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if _, ok := out.Result["url"]; ok || out.Result["download"] == nil || out.Result["path"] != nil {
		t.Fatalf("relayed result = %v", out.Result)
	}

	raw, _ := json.Marshal(res.Meta[RelayMetaKey])
	var files []struct {
		Path, Name, Mime, Expires string
		Bytes                     int
	}
	if err := json.Unmarshal(raw, &files); err != nil || len(files) != 1 {
		t.Fatalf("_meta %s = %s (%v)", RelayMetaKey, raw, err)
	}
	file := files[0]
	if !strings.HasPrefix(file.Path, "/exports/") || !strings.HasSuffix(file.Path, "/"+file.Name) ||
		!strings.HasSuffix(file.Name, ".csv") || !strings.Contains(file.Mime, "text/csv") || file.Expires == "" || file.Bytes == 0 {
		t.Fatalf("relayed file = %+v", file)
	}

	resp, err := http.Get(srv.URL + file.Path)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || len(body) != file.Bytes || !strings.Contains(string(body), "target01") {
		t.Fatalf("fetch = %d, %d bytes, body=%q", resp.StatusCode, len(body), string(body))
	}
}

func TestExportStdioDir(t *testing.T) {
	dir := t.TempDir()
	e := NewExports("", dir)
	loc, err := e.Put("report.md", "text/markdown", []byte("# ok\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(loc.Where)
	if err != nil || string(got) != "# ok\n" {
		t.Fatalf("stdio export = %q, %v", string(got), err)
	}
}

func TestViaGateway(t *testing.T) {
	mtls := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{},
		Extra:  &mcp.RequestExtra{TokenInfo: tokenInfo(map[string]any{keyField: "", viaField: "gateway"})},
	}
	flag := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Meta: mcp.Meta{RelayRequestKey: true}}}
	token := &mcp.CallToolRequest{
		Params: &mcp.CallToolParamsRaw{},
		Extra:  &mcp.RequestExtra{TokenInfo: tokenInfo(map[string]any{keyField: ""})},
	}
	if !viaGateway(mtls) || !viaGateway(flag) || viaGateway(token) || viaGateway(nil) {
		t.Errorf("viaGateway: mtls %v, flag %v, token %v", viaGateway(mtls), viaGateway(flag), viaGateway(token))
	}
}

func tokenInfo(extra map[string]any) *auth.TokenInfo { return &auth.TokenInfo{Extra: extra} }
