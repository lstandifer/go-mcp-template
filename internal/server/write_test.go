/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/inventory"
	"github.com/lstandifer/go-mcp-template/internal/targets"
)

func TestWriteActionRequiresGatewayAndSupportsPreview(t *testing.T) {
	f := newFixture(t)
	inv, _ := inventory.New(f.inv.URL, "inv_good", false)

	// Non-gateway call is refused.
	nonGW := New(targets.NewInventory(inv), inv, "test")
	sess := connect(t, nonGW)
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "example_write_action",
		Arguments: map[string]any{
			"target": "target01",
			"action": "reload",
			"ticket": "CHG0012345",
			"reason": "maintenance",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "gateway-mcp") {
		t.Fatalf("expected gateway-only error, got %v %s", res.IsError, res.Content[0].(*mcp.TextContent).Text)
	}

	// Gateway call supports preview -> apply with if_match.
	gwServer := New(targets.NewInventory(inv), inv, "test", func(s *srv) {
		s.isGateway = func(*mcp.CallToolRequest) bool { return true }
	})
	gwSess := connect(t, gwServer)

	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"src":"ldap","sub":"Alice"}`))
	idToken := "hdr." + payload + ".sig"

	res, err = gwSess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "example_write_action",
		Arguments: map[string]any{
			"target": "target01",
			"action": "reload",
			"ticket": "CHG0012345",
			"reason": "maintenance",
		},
		Meta: mcp.Meta{
			metaPhase:    "preview",
			metaIdentity: idToken,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("preview failed: %s", res.Content[0].(*mcp.TextContent).Text)
	}
	var prev struct {
		Result struct {
			Summary string         `json:"summary"`
			Details map[string]any `json:"details"`
			IfMatch string         `json:"if_match"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &prev); err != nil {
		t.Fatal(err)
	}
	if prev.Result.IfMatch == "" || prev.Result.Details["caller"] != "ldap:alice" {
		t.Fatalf("unexpected preview: %+v", prev.Result)
	}

	// Stale if_match is rejected.
	res, err = gwSess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "example_write_action",
		Arguments: map[string]any{
			"target":   "target01",
			"action":   "reload",
			"ticket":   "CHG0012345",
			"reason":   "maintenance",
			"if_match": "stale",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "if_match") {
		t.Fatalf("expected if_match failure, got %v %s", res.IsError, res.Content[0].(*mcp.TextContent).Text)
	}

	// Matching if_match applies.
	res, err = gwSess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "example_write_action",
		Arguments: map[string]any{
			"target":   "target01",
			"action":   "reload",
			"ticket":   "CHG0012345",
			"reason":   "maintenance",
			"if_match": prev.Result.IfMatch,
		},
		Meta: mcp.Meta{metaIdentity: idToken},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, `"status":"applied"`) {
		t.Fatalf("apply failed: %v %s", res.IsError, res.Content[0].(*mcp.TextContent).Text)
	}
}

func TestChangeWindow(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	w, err := parseChangeWindow("2026-06-01T13:00:00Z", "2026-06-01T15:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.check(now, true); err != nil {
		t.Errorf("preview before window should be allowed: %v", err)
	}
	if err := w.check(now, false); err == nil {
		t.Error("apply before window must fail")
	}
	if err := w.check(now.Add(2*time.Hour), false); err != nil {
		t.Errorf("apply inside window failed: %v", err)
	}
	if err := w.check(now.Add(4*time.Hour), true); err == nil {
		t.Error("preview after window must fail")
	}
}
