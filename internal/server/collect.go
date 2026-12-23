/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstandifer/go-mcp-template/internal/client"
	"github.com/lstandifer/go-mcp-template/internal/targets"
)

// maxResult caps a tool's answer in bytes. Past it the text is cut with a note
// explaining how to narrow the call. Set with GO_MCP_TEMPLATE_MAX_RESULT;
// defaults to 1,000,000 (1 MB).
var maxResult = getMaxResult()

func getMaxResult() int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GO_MCP_TEMPLATE_MAX_RESULT"))); err == nil && n > 0 {
		return n
	}
	return 1_000_000
}

// parallel caps concurrent target queries per tool call.
const parallel = 8

type target struct {
	targets.Entry
}

// resolveTargets resolves the targets a call names, or every target when names
// is empty. An unknown target name is an error, not a silent skip.
func resolveTargets(ctx context.Context, reg targets.Registry, key string, names []string) ([]target, error) {
	all, err := reg.List(ctx, key)
	if err != nil {
		return nil, err
	}

	if len(names) == 0 {
		out := make([]target, 0, len(all))
		for _, e := range all {
			out = append(out, target{e})
		}
		return out, nil
	}

	var out []target
	var unknown []string
	for _, n := range names {
		idx := slices.IndexFunc(all, func(e targets.Entry) bool { return strings.EqualFold(e.Name, strings.TrimSpace(n)) })
		if idx < 0 {
			unknown = append(unknown, n)
			continue
		}
		out = append(out, target{all[idx]})
	}
	if len(unknown) > 0 {
		known := make([]string, 0, len(all))
		for _, e := range all {
			known = append(known, e.Name)
		}
		return nil, fmt.Errorf("unknown target %s; known targets: %s", strings.Join(unknown, ", "), strings.Join(known, ", "))
	}
	return out, nil
}

// each opens a session with every target, runs fn, and closes it, up to
// parallel targets at a time. A target that fails is reported in the errors
// map while the rest still answer.
func each[T any](ctx context.Context, reg targets.Registry, key string, ts []target,
	fn func(context.Context, target, *client.Session) (T, error),
) (map[string]T, map[string]string) {
	results := map[string]T{}
	errs := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, parallel)

	for _, t := range ts {
		wg.Add(1)
		go func(t target) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			value, err := func() (T, error) {
				var zero T
				session, err := reg.Open(ctx, t.Name, key)
				if err != nil {
					return zero, err
				}
				defer session.Close()
				return fn(ctx, t, session)
			}()

			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs[t.Name] = err.Error()
				return
			}
			results[t.Name] = value
		}(t)
	}
	wg.Wait()

	return results, errs
}

// result renders a tool's answer as compact JSON, with any per-target errors
// beside it. A call where every target failed returns a tool error.
func result(value any, errs map[string]string, attempted int) (*mcp.CallToolResult, any, error) {
	if attempted > 0 && len(errs) == attempted {
		var parts []string
		for name, e := range errs {
			parts = append(parts, name+": "+e)
		}
		slices.Sort(parts)
		return nil, nil, fmt.Errorf("no target answered: %s", strings.Join(parts, "; "))
	}

	body := map[string]any{"result": value}
	if len(errs) > 0 {
		body["errors"] = errs
	}

	data, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}

	text := string(data)
	if len(text) > maxResult {
		text = text[:maxResult] + fmt.Sprintf("\n\n[truncated: %d of %d bytes shown - narrow the targets or filters]", maxResult, len(text))
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
}
