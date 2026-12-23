/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCustomPromptsOverrideAndReload(t *testing.T) {
	builtin := fstest.MapFS{
		"status.md": {Data: []byte("---\nname: check_status\n---\nBuilt-in status.")},
		"health.md": {Data: []byte("Built-in health.")},
	}
	base, err := loadPrompts(builtin)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("override.md", "---\nname: check_status\n---\nCustom status.")
	write("mine.md", "My own prompt.")
	write("broken.md", "---\nname: broken\n")

	server := mcp.NewServer(&mcp.Implementation{Name: "t"}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	watchPrompts(ctx, server, base, dir, 20*time.Millisecond, io.Discard)
	session := connect(t, server)

	names := func() []string {
		t.Helper()
		list, err := session.ListPrompts(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range list.Prompts {
			out = append(out, p.Name)
		}
		slices.Sort(out)
		return out
	}
	text := func(name string) string {
		t.Helper()
		got, err := session.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return got.Messages[0].Content.(*mcp.TextContent).Text
	}

	if got, want := names(), []string{"check_status", "health", "mine"}; !slices.Equal(got, want) {
		t.Fatalf("prompts = %v, want %v", got, want)
	}
	if got := text("check_status"); got != "Custom status." {
		t.Fatalf("custom template should replace the built-in, got %q", got)
	}

	if err := os.Remove(filepath.Join(dir, "override.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "mine.md")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !slices.Equal(names(), []string{"check_status", "health"}) {
		if time.Now().After(deadline) {
			t.Fatalf("prompts after reload = %v", names())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := text("check_status"); got != "Built-in status." {
		t.Fatalf("built-in should be back, got %q", got)
	}
}

func TestCustomPromptsMissingFolder(t *testing.T) {
	tpls, errs := loadCustomPrompts(filepath.Join(t.TempDir(), "nope"))
	if len(tpls) != 0 || len(errs) != 0 {
		t.Fatalf("missing folder should be empty and quiet, got %v %v", tpls, errs)
	}
}

func TestCustomPromptsReloadNow(t *testing.T) {
	dir := t.TempDir()
	server := mcp.NewServer(&mcp.Implementation{Name: "t"}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	reload := watchPrompts(ctx, server, nil, dir, time.Hour, io.Discard)
	session := connect(t, server)
	if err := os.WriteFile(filepath.Join(dir, "fresh.md"), []byte("Fresh."), 0o644); err != nil {
		t.Fatal(err)
	}
	reload()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := session.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "fresh"}); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the new template was not served after reload()")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
