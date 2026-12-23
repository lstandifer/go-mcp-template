/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/client"
)

type listArgs struct{}

type targetArgs struct {
	Targets []string `json:"targets,omitempty" jsonschema:"Target names, as list_targets returns them. Omit for every target."`
}

type exportArgs struct {
	Targets []string `json:"targets,omitempty" jsonschema:"Target names to include. Omit for every target."`
	Output  string   `json:"output,omitempty" jsonschema:"Output format: markdown (default) or csv."`
}

type exampleWriteArgs struct {
	Target string `json:"target" jsonschema:"Target name to act on."`
	Action string `json:"action" jsonschema:"Action description to preview and execute."`
	writeArgs
}

func (s *srv) addTools(server *mcp.Server) {
	read := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(true)}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_targets",
		Description: "The targets this server can reach, with their address, region and group. Contacts no target.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ listArgs) (*mcp.CallToolResult, any, error) {
		list, err := s.reg.List(ctx, callerKey(req))
		if err != nil {
			return nil, nil, err
		}
		return result(map[string]any{"source": s.reg.Source(), "targets": list}, nil, 0)
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_target_status",
		Description: "Read live status from each named target (or all targets when omitted) in parallel.",
		Annotations: read,
	}, s.getTargetStatus)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "export_report",
		Description: "Build a Markdown or CSV status report file on the server and return a download link (or path over stdio).",
		Annotations: read,
	}, s.exportReport)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "example_write_action",
		Description: "Example gateway-only write tool demonstrating the approval preview handshake, ticket check, and UTC change window. Replace with real write tools.",
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(true),
		},
	}, s.exampleWriteAction)
}

func (s *srv) getTargetStatus(ctx context.Context, req *mcp.CallToolRequest, in targetArgs) (*mcp.CallToolResult, any, error) {
	key := callerKey(req)
	ts, err := resolveTargets(ctx, s.reg, key, in.Targets)
	if err != nil {
		return nil, nil, err
	}
	got, errs := each(ctx, s.reg, key, ts, func(ctx context.Context, _ target, sess *client.Session) (client.Status, error) {
		return sess.Status(ctx)
	})
	return result(got, errs, len(ts))
}

func (s *srv) exportReport(ctx context.Context, req *mcp.CallToolRequest, in exportArgs) (*mcp.CallToolResult, any, error) {
	format := strings.ToLower(strings.TrimSpace(in.Output))
	if format == "" {
		format = "markdown"
	}
	if format != "markdown" && format != "csv" {
		return nil, nil, fmt.Errorf("output must be markdown or csv, got %q", in.Output)
	}

	key := callerKey(req)
	ts, err := resolveTargets(ctx, s.reg, key, in.Targets)
	if err != nil {
		return nil, nil, err
	}
	got, errs := each(ctx, s.reg, key, ts, func(ctx context.Context, _ target, sess *client.Session) (client.Status, error) {
		return sess.Status(ctx)
	})
	if len(ts) > 0 && len(errs) == len(ts) {
		return result(got, errs, len(ts))
	}

	names := slices.Sorted(maps.Keys(got))
	var (
		buf      bytes.Buffer
		filename string
		mime     string
	)
	switch format {
	case "csv":
		filename = "target-status-report.csv"
		mime = "text/csv; charset=utf-8"
		w := csv.NewWriter(&buf)
		_ = w.Write([]string{"target", "version", "healthy", "details"})
		for _, n := range names {
			st := got[n]
			_ = w.Write([]string{st.Name, st.Version, fmt.Sprintf("%t", st.Healthy), st.Details})
		}
		w.Flush()
	default:
		filename = "target-status-report.md"
		mime = "text/markdown; charset=utf-8"
		buf.WriteString("# Target status report\n\n| Target | Version | Healthy | Details |\n|---|---|---|---|\n")
		for _, n := range names {
			st := got[n]
			fmt.Fprintf(&buf, "| %s | %s | %t | %s |\n", st.Name, st.Version, st.Healthy, st.Details)
		}
	}

	out := map[string]any{"targets": len(names), "format": format}
	meta, err := s.export(req, filename, mime, buf.Bytes(), out)
	if err != nil {
		return nil, nil, err
	}
	res, v, err := result(out, errs, len(ts))
	return withMeta(res, v, err, meta)
}

func (s *srv) exampleWriteAction(ctx context.Context, req *mcp.CallToolRequest, in exampleWriteArgs) (*mcp.CallToolResult, any, error) {
	preview := isPreview(req)
	window, err := in.check(s.isGateway(req), preview, "example_write_action")
	if err != nil {
		return nil, nil, err
	}

	in.Target = strings.TrimSpace(in.Target)
	in.Action = strings.TrimSpace(in.Action)
	if in.Target == "" || in.Action == "" {
		return nil, nil, fmt.Errorf("target and action are required")
	}

	ts, err := resolveTargets(ctx, s.reg, callerKey(req), []string{in.Target})
	if err != nil {
		return nil, nil, err
	}
	t := ts[0]

	// Compute a deterministic state digest so the gateway can detect drift
	// between preview and approval.
	sum := sha256.Sum256([]byte(t.Name + "|" + t.Host + "|" + in.Action))
	ifMatch := hex.EncodeToString(sum[:16])

	if preview {
		body := map[string]any{
			"summary": fmt.Sprintf("Run %q on %s (%s)", in.Action, t.Name, in.Ticket),
			"details": map[string]any{
				"target": t.Name,
				"action": in.Action,
				"ticket": in.Ticket,
				"reason": in.Reason,
				"window": window.String(),
				"caller": s.caller(req),
			},
			"if_match": ifMatch,
		}
		res, v, err := result(body, nil, 0)
		return withMeta(res, v, err, mcp.Meta{metaPreview: body})
	}

	if in.IfMatch != "" && in.IfMatch != ifMatch {
		return nil, nil, fmt.Errorf("target state changed since preview (if_match mismatch); re-run preview")
	}

	return result(map[string]any{
		"status": "applied",
		"target": t.Name,
		"action": in.Action,
		"ticket": in.Ticket,
		"caller": s.caller(req),
	}, nil, 0)
}
