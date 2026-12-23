//go:build !windows

/*
Copyright © 2026 Leslie Standifer
*/

package templatehost

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSymlinksAreNotFollowed(t *testing.T) {
	s := newStore(t)
	outside := filepath.Join(t.TempDir(), "secret.md")
	put(t, outside, "outside")
	if err := os.Symlink(outside, filepath.Join(s.CustomDir, "link.md")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Read(Custom, "link.md"); !errors.Is(err, ErrNotFound) {
		t.Errorf("read through a symlink: %v", err)
	}
	if _, err := s.Replace("link.md", []byte("pwned"), ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("replace through a symlink: %v", err)
	}
	if err := s.Remove("link.md"); !errors.Is(err, ErrNotFound) {
		t.Errorf("remove of a symlink: %v", err)
	}
	if _, err := s.Create("link.md", []byte("pwned")); !errors.Is(err, ErrExists) {
		t.Errorf("create over a symlink: %v", err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "outside" {
		t.Fatalf("file outside changed: %q", b)
	}
	if files, _ := s.List(Custom); len(files) != 0 {
		t.Fatalf("a symlink was listed: %+v", files)
	}

	if err := os.Symlink(t.TempDir(), filepath.Join(s.CustomDir, "dir.md")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Read(Custom, "dir.md"); !errors.Is(err, ErrNotFound) {
		t.Errorf("read of a symlinked directory: %v", err)
	}
}
