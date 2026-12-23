/*
Copyright © 2026 Leslie Standifer
*/

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppNameFromModule(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"github.com/you/my-mcp":    "my-mcp",
		"github.com/you/my-mcp/v2": "my-mcp",
		"example.com/tools/srv/v0": "srv",
		"single":                   "single",
		"":                         "",
	}

	for module, want := range tests {
		if got := appNameFromModule(module); got != want {
			t.Errorf("appNameFromModule(%q) = %q, want %q", module, got, want)
		}
	}
}

func TestEnvPrefixFor(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"go-mcp-template": "GO_MCP_TEMPLATE",
		"pure-mcp":        "PURE_MCP",
		"net.box-2":       "NET_BOX_2",
	}

	for in, want := range tests {
		if got := envPrefixFor(in); got != want {
			t.Errorf("envPrefixFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPlanRewritesEveryFlavourOfTheName(t *testing.T) {
	t.Parallel()

	p := testPlan(t, "github.com/acme/pure-mcp", "")

	in := strings.Join([]string{
		`module github.com/lstandifer/go-mcp-template`,
		`import "github.com/lstandifer/go-mcp-template/internal/server"`,
		`image: ghcr.io/lstandifer/go-mcp-template:${TAG:-latest}`,
		`ServiceName: "go-mcp-template"`,
		`GO_MCP_TEMPLATE_LISTEN=:8091`,
		`GO_MCP_TEMPLATE_TOKEN=secret`,
		`/var/lib/go-mcp-template/gateway-tls`,
	}, "\n")

	want := strings.Join([]string{
		`module github.com/acme/pure-mcp`,
		`import "github.com/acme/pure-mcp/internal/server"`,
		`image: ghcr.io/acme/pure-mcp:${TAG:-latest}`,
		`ServiceName: "pure-mcp"`,
		`PURE_MCP_LISTEN=:8091`,
		`PURE_MCP_TOKEN=secret`,
		`/var/lib/pure-mcp/gateway-tls`,
	}, "\n")

	if got := p.apply(in); got != want {
		t.Errorf("apply() =\n%s\nwant\n%s", got, want)
	}
}

func TestPlanDoesNotRewriteInsideTheNewModuleOrImagePath(t *testing.T) {
	t.Parallel()

	p := testPlan(t, "github.com/you/go-mcp-template-fork", "forked")

	in := strings.Join([]string{
		`import "github.com/lstandifer/go-mcp-template/internal/server"`,
		`image: ghcr.io/lstandifer/go-mcp-template:latest`,
		`ENTRYPOINT ["go-mcp-template"]`,
	}, "\n")
	want := strings.Join([]string{
		`import "github.com/you/go-mcp-template-fork/internal/server"`,
		`image: ghcr.io/you/go-mcp-template-fork:latest`,
		`ENTRYPOINT ["forked"]`,
	}, "\n")

	if got := p.apply(in); got != want {
		t.Errorf("apply() =\n%s\nwant\n%s", got, want)
	}
}

func TestPlanReplacesCopyrightLine(t *testing.T) {
	t.Parallel()

	p := testPlan(t, "github.com/you/my-mcp", "")
	p.copyright = "Copyright © 2030 Ada Lovelace ada@example.com"

	const in = "/*\nCopyright © 2026 Leslie Standifer\n*/"

	got := p.apply(in)
	if strings.Contains(got, "Leslie Standifer") {
		t.Errorf("old copyright survived:\n%s", got)
	}
	if !strings.Contains(got, p.copyright) {
		t.Errorf("new copyright missing:\n%s", got)
	}
}

func TestPlanRejectsBadInput(t *testing.T) {
	t.Parallel()

	const old = "github.com/lstandifer/go-mcp-template"

	for name, module := range map[string]string{
		"empty":     "",
		"unchanged": old,
		"spaces":    "github.com/you/my mcp",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := newPlan(old, module, "", "nobody", ""); err == nil {
				t.Errorf("newPlan(%q) = nil error, want one", module)
			}
		})
	}
}

func TestBootstrapSectionIsStripped(t *testing.T) {
	t.Parallel()

	const in = "# Title\n\n<!-- template-bootstrap:start -->\nrun the tool\n<!-- template-bootstrap:end -->\n\n## Usage\n"
	const want = "# Title\n\n## Usage\n"

	if got := stripBootstrap(in); got != want {
		t.Errorf("stripBootstrap() = %q, want %q", got, want)
	}
}

func TestWalkSkipsBinaryAndIgnoredDirectories(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, "go.mod", "module github.com/lstandifer/go-mcp-template\n")
	write(t, root, "main.go", `import "github.com/lstandifer/go-mcp-template/internal/server"`)
	write(t, root, ".git/config", "url = github.com/lstandifer/go-mcp-template")
	write(t, root, "bin/go-mcp-template.exe", "go-mcp-template\x00binary")

	p := testPlan(t, "github.com/you/my-mcp", "")

	changed, err := p.walk(root, false)
	if err != nil {
		t.Fatalf("walk: %v", err)
	}

	if len(changed) != 2 {
		t.Errorf("changed = %v, want go.mod and main.go only", changed)
	}
	if got := read(t, root, ".git/config"); !strings.Contains(got, "go-mcp-template") {
		t.Error(".git was rewritten; it must be skipped")
	}
	if got := read(t, root, "bin/go-mcp-template.exe"); !strings.Contains(got, "go-mcp-template") {
		t.Error("binary file was rewritten; it must be skipped")
	}
}

func TestWalkStripsBootstrapFromReadmeAndAgents(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const doc = "# go-mcp-template\n\n<!-- template-bootstrap:start -->\nrun the tool\n<!-- template-bootstrap:end -->\n\n## Usage\n"
	write(t, root, "README.md", doc)
	write(t, root, "AGENTS.md", doc)
	write(t, root, "docs/other.md", doc)

	p := testPlan(t, "github.com/you/my-mcp", "")
	if _, err := p.walk(root, false); err != nil {
		t.Fatalf("walk: %v", err)
	}

	for _, f := range []string{"README.md", "AGENTS.md"} {
		if got := read(t, root, f); strings.Contains(got, "run the tool") || !strings.Contains(got, "# my-mcp") {
			t.Errorf("%s = %q, want the bootstrap section gone and the name rewritten", f, got)
		}
	}
	if got := read(t, root, "docs/other.md"); !strings.Contains(got, "run the tool") {
		t.Error("docs/other.md lost its section; only README.md and AGENTS.md are bootstrap docs")
	}
}

func TestWalkDryRunWritesNothing(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const original = "module github.com/lstandifer/go-mcp-template\n"
	write(t, root, "go.mod", original)

	p := testPlan(t, "github.com/you/my-mcp", "")

	changed, err := p.walk(root, true)
	if err != nil {
		t.Fatalf("walk: %v", err)
	}

	if len(changed) != 1 {
		t.Errorf("changed = %v, want go.mod", changed)
	}
	if got := read(t, root, "go.mod"); got != original {
		t.Errorf("dry run wrote to disk: %q", got)
	}
}

func TestRemoveSelfDropsAnEmptyToolsDirectory(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write(t, root, "tools/rename/main.go", "package main")

	if err := removeSelf(root); err != nil {
		t.Fatalf("removeSelf: %v", err)
	}

	if _, err := os.Stat(filepath.Join(root, "tools")); !os.IsNotExist(err) {
		t.Errorf("tools/ survived: %v", err)
	}
}

func testPlan(t *testing.T, module, appName string) plan {
	t.Helper()

	p, err := newPlan("github.com/lstandifer/go-mcp-template", module, appName, "nobody", "")
	if err != nil {
		t.Fatalf("newPlan: %v", err)
	}
	p.copyright = ""
	return p
}

func write(t *testing.T, root, rel, contents string) {
	t.Helper()

	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, rel string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
