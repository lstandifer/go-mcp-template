/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// promptTemplate is one Markdown file from templates/, served as an MCP prompt.
// Front matter declares name, title, description, and arguments; {{argument}}
// placeholders in the body are filled from caller arguments or defaults.
type promptTemplate struct {
	Name        string
	Title       string
	Description string
	Arguments   []promptArg
	Body        string
}

type promptArg struct {
	Name        string
	Description string
	Required    bool
	Default     string
}

func loadPrompts(fsys fs.FS) ([]promptTemplate, error) {
	files, err := fs.Glob(fsys, "*.md")
	if err != nil {
		return nil, err
	}
	slices.Sort(files)

	var out []promptTemplate
	for _, f := range files {
		data, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		t, err := parsePrompt(string(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if t.Name == "" {
			t.Name = strings.TrimSuffix(path.Base(f), ".md")
		}
		out = append(out, t)
	}
	return out, nil
}

func parsePrompt(text string) (promptTemplate, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return promptTemplate{Body: strings.TrimSpace(text)}, nil
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return promptTemplate{}, fmt.Errorf("front matter is not closed with ---")
	}
	front, body := text[4:4+end], text[4+end+4:]

	var t promptTemplate
	var arg *promptArg
	inArgs := false
	for _, line := range strings.Split(front, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indented := strings.HasPrefix(line, " ")
		item := strings.HasPrefix(strings.TrimSpace(line), "- ")
		k, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "- "), ":")
		if !ok {
			return promptTemplate{}, fmt.Errorf("front matter line %q is not key: value", line)
		}
		k, v = strings.TrimSpace(k), unquote(strings.TrimSpace(v))

		if !indented {
			inArgs = k == "arguments"
			switch k {
			case "name":
				t.Name = v
			case "title":
				t.Title = v
			case "description":
				t.Description = v
			}
			continue
		}
		if !inArgs {
			continue
		}
		if item {
			t.Arguments = append(t.Arguments, promptArg{})
			arg = &t.Arguments[len(t.Arguments)-1]
		}
		if arg == nil {
			return promptTemplate{}, fmt.Errorf("argument field %q before any - name:", k)
		}
		switch k {
		case "name":
			arg.Name = v
		case "description":
			arg.Description = v
		case "required":
			arg.Required, _ = strconv.ParseBool(v)
		case "default":
			arg.Default = v
		}
	}
	t.Body = strings.TrimSpace(body)
	return t, nil
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		return v[1 : len(v)-1]
	}
	return v
}

var placeholder = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_]+)\s*\}\}`)

// Render fills the template's placeholders. A required argument left empty is
// an error; an optional one takes its default.
func (t promptTemplate) Render(args map[string]string) (string, error) {
	values := map[string]string{}
	for _, a := range t.Arguments {
		v := strings.TrimSpace(args[a.Name])
		if v == "" {
			v = a.Default
		}
		if v == "" && a.Required {
			return "", fmt.Errorf("argument %s is required", a.Name)
		}
		values[a.Name] = v
	}
	return placeholder.ReplaceAllStringFunc(t.Body, func(m string) string {
		name := placeholder.FindStringSubmatch(m)[1]
		if v, ok := values[name]; ok {
			return v
		}
		return m
	}), nil
}

// AddPrompts serves every template in fsys as an MCP prompt.
func AddPrompts(server *mcp.Server, fsys fs.FS) error {
	templates, err := loadPrompts(fsys)
	if err != nil {
		return err
	}
	for _, t := range templates {
		addPrompt(server, t)
	}
	return nil
}

func addPrompt(server *mcp.Server, t promptTemplate) {
	p := &mcp.Prompt{Name: t.Name, Title: t.Title, Description: t.Description}
	for _, a := range t.Arguments {
		desc := a.Description
		if a.Default != "" {
			desc = strings.TrimSpace(desc + " (default " + a.Default + ")")
		}
		p.Arguments = append(p.Arguments, &mcp.PromptArgument{Name: a.Name, Description: desc, Required: a.Required})
	}
	server.AddPrompt(p, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		var args map[string]string
		if req != nil && req.Params != nil {
			args = req.Params.Arguments
		}
		text, err := t.Render(args)
		if err != nil {
			return nil, err
		}
		return &mcp.GetPromptResult{
			Description: t.Description,
			Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}},
		}, nil
	})
}

const (
	maxCustomPromptBytes = 64 << 10
	customPromptPoll     = 30 * time.Second
)

func customPromptFiles(dir string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []os.DirEntry
	for _, e := range entries {
		if e.Type().IsRegular() && strings.EqualFold(filepath.Ext(e.Name()), ".md") {
			out = append(out, e)
		}
	}
	return out, nil
}

func loadCustomPrompts(dir string) ([]promptTemplate, []error) {
	files, err := customPromptFiles(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []error{err}
	}
	var out []promptTemplate
	var errs []error
	byName := map[string]string{}
	for _, f := range files {
		if info, err := f.Info(); err == nil && info.Size() > maxCustomPromptBytes {
			errs = append(errs, fmt.Errorf("%s: larger than %d bytes", f.Name(), maxCustomPromptBytes))
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, f.Name())) //nolint:gosec // G304: file listed inside configured custom templates dir
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f.Name(), err))
			continue
		}
		t, err := parsePrompt(string(data))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f.Name(), err))
			continue
		}
		if t.Name == "" {
			t.Name = strings.TrimSuffix(f.Name(), filepath.Ext(f.Name()))
		}
		if t.Body == "" {
			errs = append(errs, fmt.Errorf("%s: template body is empty", f.Name()))
			continue
		}
		if first, dup := byName[t.Name]; dup {
			errs = append(errs, fmt.Errorf("%s: name %q is already used by %s", f.Name(), t.Name, first))
			continue
		}
		byName[t.Name] = f.Name()
		out = append(out, t)
	}
	return out, errs
}

func mergePrompts(base, custom []promptTemplate) []promptTemplate {
	out := slices.Clone(base)
	for _, c := range custom {
		if i := slices.IndexFunc(out, func(t promptTemplate) bool { return t.Name == c.Name }); i >= 0 {
			out[i] = c
			continue
		}
		out = append(out, c)
	}
	return out
}

func customPromptsFingerprint(dir string) string {
	files, err := customPromptFiles(dir)
	if err != nil {
		return "error: " + err.Error()
	}
	var b bytes.Buffer
	for _, f := range files {
		info, err := f.Info()
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "%s|%d|%d\n", f.Name(), info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}

// WatchPrompts serves the templates in builtin (embedded in the binary) and,
// when customDir is set, layers custom templates from customDir on top,
// rescanning every 30 seconds until ctx ends. The returned reload function
// triggers an immediate rescan (wired into TemplateAPI.Changed).
func WatchPrompts(ctx context.Context, server *mcp.Server, builtin fs.FS, customDir string) (reload func(), err error) {
	base, err := loadPrompts(builtin)
	if err != nil {
		return nil, err
	}
	if customDir == "" {
		for _, t := range base {
			addPrompt(server, t)
		}
		return func() {}, nil
	}
	return watchPrompts(ctx, server, base, customDir, customPromptPoll, os.Stderr), nil
}

func watchPrompts(ctx context.Context, server *mcp.Server, base []promptTemplate, dir string, every time.Duration, logw io.Writer) func() {
	poke := make(chan struct{}, 1)
	var registered []string
	reload := func() {
		custom, errs := loadCustomPrompts(dir)
		for _, err := range errs {
			fmt.Fprintf(logw, "go-mcp-template: custom template %v\n", err)
		}
		merged := mergePrompts(base, custom)
		names := make([]string, 0, len(merged))
		for _, t := range merged {
			addPrompt(server, t)
			names = append(names, t.Name)
		}
		var gone []string
		for _, n := range registered {
			if !slices.Contains(names, n) {
				gone = append(gone, n)
			}
		}
		if len(gone) > 0 {
			server.RemovePrompts(gone...)
		}
		registered = names
		fmt.Fprintf(logw, "go-mcp-template: %d custom template(s) loaded from %s\n", len(custom), dir)
	}

	last := customPromptsFingerprint(dir)
	reload()

	go func() {
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			case <-poke:
			}
			if fp := customPromptsFingerprint(dir); fp != last {
				last = fp
				reload()
			}
		}
	}()
	return func() {
		select {
		case poke <- struct{}{}:
		default:
		}
	}
}
