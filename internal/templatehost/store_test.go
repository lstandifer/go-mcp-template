/*
Copyright © 2026 Leslie Standifer
*/

package templatehost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	s := &Store{BuiltinDir: filepath.Join(dir, "templates"), CustomDir: filepath.Join(dir, "custom")}
	for _, d := range []string{s.BuiltinDir, s.CustomDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestValidFile(t *testing.T) {
	for _, ok := range []string{"a.md", "capacity-review.md", "show_all_nodes.md", "x" + strings.Repeat("y", 63) + ".md"} {
		if !ValidFile(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{
		"", ".md", "../x.md", "..%2Fx.md", "a/b.md", `a\b.md`, ".hidden.md", "X.md", "x.MD", "x.md.txt",
		"x" + strings.Repeat("y", 64) + ".md", "x\x00.md", "README.txt", "-x.md", "x y.md", "x.md/",
	} {
		if ValidFile(bad) {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestListSkipsWhatServersSkip(t *testing.T) {
	s := newStore(t)
	put(t, filepath.Join(s.CustomDir, "good.md"), "Body.")
	put(t, filepath.Join(s.CustomDir, "README.txt"), "not a template")
	put(t, filepath.Join(s.CustomDir, ".tmp-abc"), "half written")
	put(t, filepath.Join(s.CustomDir, "Shout.MD"), "Body.")
	if err := os.Mkdir(filepath.Join(s.CustomDir, "sub.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	files, err := s.List(Custom)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Name != "Shout.MD" || files[0].Valid || files[0].SHA256 != "" ||
		files[1].Name != "good.md" || !files[1].Valid || files[1].SHA256 != Digest([]byte("Body.")) {
		t.Fatalf("listed %+v", files)
	}
}

func TestMissingFolders(t *testing.T) {
	s := &Store{BuiltinDir: filepath.Join(t.TempDir(), "nope")}
	l, err := s.Listing()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Builtin) != 0 || len(l.Custom) != 0 || l.CustomStore || l.Writable {
		t.Fatalf("listing = %+v", l)
	}
	if _, err := s.Create("a.md", []byte("x")); !errors.Is(err, ErrNoStore) {
		t.Fatalf("create without a store: %v", err)
	}
	if _, _, err := s.Read(Custom, "a.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read without a store: %v", err)
	}
}

func TestWriteCycle(t *testing.T) {
	s := newStore(t)
	put(t, filepath.Join(s.BuiltinDir, "daily.md"), "Built in.")

	info, err := s.Create("mine.md", []byte("One."))
	if err != nil || info.SHA256 != Digest([]byte("One.")) {
		t.Fatalf("create: %+v %v", info, err)
	}
	if _, err := s.Create("mine.md", []byte("Two.")); !errors.Is(err, ErrExists) {
		t.Fatalf("second create: %v", err)
	}
	if _, err := s.Replace("mine.md", []byte("Two."), Digest([]byte("stale"))); !errors.Is(err, ErrChanged) {
		t.Fatalf("replace with a stale sha: %v", err)
	}
	if _, err := s.Replace("mine.md", []byte("Two."), info.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Replace("gone.md", []byte("x"), ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replace must not create: %v", err)
	}
	if _, err := s.Create("other.md", []byte("Other.")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rename("mine.md", "other.md"); !errors.Is(err, ErrExists) {
		t.Fatalf("rename onto a taken name: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(s.CustomDir, "other.md")); string(b) != "Other." {
		t.Fatalf("rename clobbered: %q", b)
	}
	if _, err := s.Rename("mine.md", "renamed.md"); err != nil {
		t.Fatal(err)
	}
	data, _, err := s.Read(Custom, "renamed.md")
	if err != nil || string(data) != "Two." {
		t.Fatalf("read renamed: %q %v", data, err)
	}
	if err := s.Remove("renamed.md"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Read(Custom, "renamed.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read removed: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(s.BuiltinDir, "daily.md")); string(b) != "Built in." {
		t.Fatalf("built-in changed: %q", b)
	}
	if entries, _ := os.ReadDir(s.CustomDir); len(entries) != 1 {
		t.Fatalf("left behind in custom: %v", entries)
	}
}

func TestLimits(t *testing.T) {
	s := newStore(t)
	if _, err := s.Create("../x.md", []byte("x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad name: %v", err)
	}
	if _, err := s.Create("big.md", make([]byte, MaxBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large: %v", err)
	}
	if _, _, err := s.Read("other", "x.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown folder: %v", err)
	}
}

func TestConcurrentCreate(t *testing.T) {
	s := newStore(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Create("race.md", []byte("x")); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d creates succeeded, want 1", wins)
	}
}

func TestBuiltinFS(t *testing.T) {
	s := &Store{BuiltinFS: fstest.MapFS{
		"daily.md":      {Data: []byte("Daily.")},
		"README.txt":    {Data: []byte("not a template")},
		"examples/x.md": {Data: []byte("nested, not listed")},
	}, CustomDir: t.TempDir()}
	files, err := s.List(Builtin)
	if err != nil || len(files) != 1 || files[0].Name != "daily.md" || files[0].SHA256 != Digest([]byte("Daily.")) {
		t.Fatalf("List(builtin) = %+v, %v", files, err)
	}
	data, _, err := s.Read(Builtin, "daily.md")
	if err != nil || string(data) != "Daily." {
		t.Fatalf("Read(builtin) = %q, %v", data, err)
	}
	if _, _, err := s.Read(Builtin, "x.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a nested file must not be readable: %v", err)
	}
}
