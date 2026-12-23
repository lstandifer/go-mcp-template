/*
Copyright © 2026 Leslie Standifer
*/

// Package templatehost serves an MCP server's prompt templates to the MCP
// gateway: the built-in templates that ship in the image (read-only) and the
// custom templates in the server's own store, which the gateway may create,
// replace, rename and delete. The gateway reaches it only over the server's
// gateway mTLS listener (see Wrap), so the templates never leave the
// container on any other path, and nothing on the host is mounted or copied.
//
// The canonical copy lives in gateway-mcp/templatehost; each MCP server
// carries it unchanged as internal/templatehost. It uses only the standard
// library so that copy needs no dependencies.
//
// Every file access goes through os.Root, and no path is built from request
// data: the only input is a file name matched against ValidFile. Anything that
// is not a regular file (a symlink, a directory) is "not found" for reads and
// writes and "taken" for creates, so nothing is followed or written through.
package templatehost

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The two template folders.
const (
	Builtin = "builtin"
	Custom  = "custom"
)

// MaxBytes is the largest template the servers load.
const MaxBytes = 64 << 10

var (
	ErrNotFound = errors.New("template not found")
	ErrExists   = errors.New("a template with that name already exists")
	ErrChanged  = errors.New("the template changed since it was read")
	ErrInvalid  = errors.New("invalid template name")
	ErrTooLarge = errors.New("template is larger than 64 KiB")
	// ErrNoStore: the server has no custom templates folder configured.
	ErrNoStore = errors.New("this server has no custom templates store")
)

// fileRE is a template file name: the stem follows the prompt-name rule and
// the extension is a lower-case ".md".
var fileRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}\.md$`)

// ValidFile reports whether name is an acceptable template file name.
func ValidFile(name string) bool { return fileRE.MatchString(name) }

// FileInfo is one template file.
type FileInfo struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	// SHA256 is the content's hex digest; empty for a file that is not
	// Valid or is over MaxBytes.
	SHA256 string `json:"sha256,omitempty"`
	// Valid is false for a Markdown file whose name the gateway will not
	// handle (e.g. "Report.MD"): listed, never touched.
	Valid bool `json:"valid"`
}

// Listing is what GET /templates returns.
type Listing struct {
	Builtin []FileInfo `json:"builtin"`
	Custom  []FileInfo `json:"custom"`
	// CustomStore is false when the server has no custom folder at all.
	CustomStore bool `json:"customStore"`
	// Writable is whether the server can create files in its custom folder.
	Writable bool `json:"writable"`
}

// Store is a server's two template folders. Either may be "" (no built-ins,
// or no custom store). The folders are opened per call, so one created after
// start-up (a fresh volume) is picked up.
type Store struct {
	BuiltinDir string
	// BuiltinFS, when set, holds the built-in templates instead of
	// BuiltinDir: for a server that embeds them in its binary.
	BuiltinFS fs.FS
	CustomDir string
}

func (s *Store) open(dir string) (*os.Root, error) {
	path := s.CustomDir
	switch dir {
	case Builtin:
		path = s.BuiltinDir
	case Custom:
	default:
		return nil, ErrNotFound
	}
	if path == "" {
		if dir == Custom {
			return nil, ErrNoStore
		}
		return nil, ErrNotFound
	}
	r, err := os.OpenRoot(path)
	if errors.Is(err, fs.ErrNotExist) {
		if dir == Custom {
			return nil, ErrNoStore
		}
		return nil, ErrNotFound
	}
	return r, err
}

// List returns the Markdown files directly in one folder, sorted by name:
// regular files only, with the ".md" filter the servers use. Hidden files
// (temporary files among them) are skipped. A missing folder lists empty.
func (s *Store) List(dir string) ([]FileInfo, error) {
	if dir == Builtin && s.BuiltinFS != nil {
		return s.listFS()
	}
	f, err := s.open(dir)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNoStore) {
		return []FileInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := dirNames(f)
	if err != nil {
		return nil, err
	}
	out := []FileInfo{}
	for _, n := range names {
		if strings.HasPrefix(n, ".") || !strings.EqualFold(filepath.Ext(n), ".md") {
			continue
		}
		info, err := f.Lstat(n)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		fi := FileInfo{Name: n, Size: info.Size(), ModTime: info.ModTime().UTC(), Valid: ValidFile(n)}
		if fi.Valid && fi.Size <= MaxBytes {
			if data, err := f.ReadFile(n); err == nil {
				fi.SHA256 = Digest(data)
			}
		}
		out = append(out, fi)
	}
	return out, nil
}

// listFS lists the Markdown files at the top of BuiltinFS, as List does.
func (s *Store) listFS() ([]FileInfo, error) {
	entries, err := fs.ReadDir(s.BuiltinFS, ".")
	if err != nil {
		return nil, err
	}
	out := []FileInfo{}
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, ".") || !strings.EqualFold(filepath.Ext(n), ".md") || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		fi := FileInfo{Name: n, Size: info.Size(), ModTime: info.ModTime().UTC(), Valid: ValidFile(n)}
		if fi.Valid && fi.Size <= MaxBytes {
			if data, err := fs.ReadFile(s.BuiltinFS, n); err == nil {
				fi.SHA256 = Digest(data)
			}
		}
		out = append(out, fi)
	}
	return out, nil
}

// readFS reads one built-in template from BuiltinFS.
func (s *Store) readFS(file string) ([]byte, FileInfo, error) {
	info, err := fs.Stat(s.BuiltinFS, file)
	if err != nil || !info.Mode().IsRegular() {
		return nil, FileInfo{}, ErrNotFound
	}
	if info.Size() > MaxBytes {
		return nil, FileInfo{}, ErrTooLarge
	}
	data, err := fs.ReadFile(s.BuiltinFS, file)
	if err != nil {
		return nil, FileInfo{}, ErrNotFound
	}
	return data, FileInfo{Name: file, Size: int64(len(data)), ModTime: info.ModTime().UTC(), SHA256: Digest(data), Valid: true}, nil
}

// Listing lists both folders.
func (s *Store) Listing() (Listing, error) {
	var l Listing
	var err error
	if l.Builtin, err = s.List(Builtin); err != nil {
		return l, err
	}
	if l.Custom, err = s.List(Custom); err != nil {
		return l, err
	}
	if f, err := s.open(Custom); err == nil {
		_ = f.Close()
		l.CustomStore = true
		l.Writable = s.Writable()
	}
	return l, nil
}

// Read returns one template's content.
func (s *Store) Read(dir, file string) ([]byte, FileInfo, error) {
	if !ValidFile(file) {
		return nil, FileInfo{}, ErrNotFound
	}
	if dir == Builtin && s.BuiltinFS != nil {
		return s.readFS(file)
	}
	f, err := s.open(dir)
	if errors.Is(err, ErrNoStore) {
		return nil, FileInfo{}, ErrNotFound
	}
	if err != nil {
		return nil, FileInfo{}, err
	}
	defer f.Close()
	info, err := f.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return nil, FileInfo{}, ErrNotFound
	}
	fh, err := f.Open(file)
	if err != nil {
		return nil, FileInfo{}, ErrNotFound
	}
	defer fh.Close()
	data, err := io.ReadAll(io.LimitReader(fh, MaxBytes+1))
	if err != nil {
		return nil, FileInfo{}, err
	}
	if len(data) > MaxBytes {
		return nil, FileInfo{}, ErrTooLarge
	}
	return data, FileInfo{Name: file, Size: int64(len(data)), ModTime: info.ModTime().UTC(), SHA256: Digest(data), Valid: true}, nil
}

// Writable reports whether files can be created in the custom folder, by
// creating and removing a probe file.
func (s *Store) Writable() bool {
	f, err := s.open(Custom)
	if err != nil {
		return false
	}
	defer f.Close()
	name := tempName()
	fh, err := f.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return false
	}
	_ = fh.Close()
	_ = f.Remove(name)
	return true
}

func checkWrite(file string, data []byte) error {
	if !ValidFile(file) {
		return ErrInvalid
	}
	if len(data) > MaxBytes {
		return ErrTooLarge
	}
	return nil
}

// Create writes a new custom template and fails with ErrExists if the name is
// taken by anything. The content goes to a hidden temporary file first and is
// published with a hard link, which fails rather than overwrite: the server
// never loads a half-written template, and two creates of one name cannot
// both succeed. Where hard links are unsupported it falls back to an
// exclusive create of the final name.
func (s *Store) Create(file string, data []byte) (FileInfo, error) {
	if err := checkWrite(file, data); err != nil {
		return FileInfo{}, err
	}
	f, err := s.open(Custom)
	if err != nil {
		return FileInfo{}, err
	}
	defer f.Close()
	tmp, err := writeTemp(f, data)
	if err != nil {
		return FileInfo{}, err
	}
	defer f.Remove(tmp)
	if err := f.Link(tmp, file); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return FileInfo{}, ErrExists
		}
		if err := writeExclusive(f, file, data); err != nil {
			return FileInfo{}, err
		}
	}
	return written(f, file, data), nil
}

// Replace swaps an existing custom template's content atomically (a temporary
// file renamed over it). The target must already be a regular file, so a save
// can neither recreate a deleted template nor write through a symlink. When
// ifMatch is set, the current content must have that SHA-256, or ErrChanged.
func (s *Store) Replace(file string, data []byte, ifMatch string) (FileInfo, error) {
	if err := checkWrite(file, data); err != nil {
		return FileInfo{}, err
	}
	f, err := s.open(Custom)
	if errors.Is(err, ErrNoStore) {
		return FileInfo{}, ErrNotFound
	}
	if err != nil {
		return FileInfo{}, err
	}
	defer f.Close()
	if info, err := f.Lstat(file); err != nil || !info.Mode().IsRegular() {
		return FileInfo{}, ErrNotFound
	}
	if ifMatch != "" {
		cur, err := f.ReadFile(file)
		if err != nil {
			return FileInfo{}, ErrNotFound
		}
		if Digest(cur) != ifMatch {
			return FileInfo{}, ErrChanged
		}
	}
	tmp, err := writeTemp(f, data)
	if err != nil {
		return FileInfo{}, err
	}
	if err := f.Rename(tmp, file); err != nil {
		_ = f.Remove(tmp)
		return FileInfo{}, err
	}
	return written(f, file, data), nil
}

// Rename renames a custom template, failing with ErrExists if the new name is
// taken. A plain rename would replace the target, so it links the new name
// (which fails if taken) and then removes the old one.
func (s *Store) Rename(from, to string) (FileInfo, error) {
	if !ValidFile(from) || !ValidFile(to) {
		return FileInfo{}, ErrInvalid
	}
	f, err := s.open(Custom)
	if errors.Is(err, ErrNoStore) {
		return FileInfo{}, ErrNotFound
	}
	if err != nil {
		return FileInfo{}, err
	}
	defer f.Close()
	if info, err := f.Lstat(from); err != nil || !info.Mode().IsRegular() {
		return FileInfo{}, ErrNotFound
	}
	data, err := f.ReadFile(from)
	if err != nil {
		return FileInfo{}, err
	}
	if err := f.Link(from, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return FileInfo{}, ErrExists
		}
		if err := writeExclusive(f, to, data); err != nil {
			return FileInfo{}, err
		}
	}
	if err := f.Remove(from); err != nil {
		return FileInfo{}, err
	}
	return written(f, to, data), nil
}

// Remove deletes a custom template. Only a regular file is removed.
func (s *Store) Remove(file string) error {
	if !ValidFile(file) {
		return ErrInvalid
	}
	f, err := s.open(Custom)
	if errors.Is(err, ErrNoStore) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Lstat(file); err != nil || !info.Mode().IsRegular() {
		return ErrNotFound
	}
	return f.Remove(file)
}

// CleanTemps removes temporary files older than age from the custom folder:
// leftovers of a create or save that died half way.
func (s *Store) CleanTemps(age time.Duration) {
	f, err := s.open(Custom)
	if err != nil {
		return
	}
	defer f.Close()
	names, err := dirNames(f)
	if err != nil {
		return
	}
	for _, n := range names {
		if !strings.HasPrefix(n, tempPrefix) {
			continue
		}
		if info, err := f.Lstat(n); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > age {
			_ = f.Remove(n)
		}
	}
}

// Digest is the hex SHA-256 the API uses for content (ETag, If-Match).
func Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func written(f *os.Root, file string, data []byte) FileInfo {
	fi := FileInfo{Name: file, Size: int64(len(data)), SHA256: Digest(data), Valid: true}
	if info, err := f.Lstat(file); err == nil {
		fi.ModTime = info.ModTime().UTC()
	}
	return fi
}

const tempPrefix = ".tmp-"

// tempName is a hidden name List and the servers' loaders both skip.
func tempName() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return tempPrefix + hex.EncodeToString(b)
}

func writeTemp(f *os.Root, data []byte) (string, error) {
	name := tempName()
	fh, err := f.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := fh.Write(data); err != nil {
		_ = fh.Close()
		_ = f.Remove(name)
		return "", err
	}
	if err := fh.Sync(); err != nil {
		_ = fh.Close()
		_ = f.Remove(name)
		return "", err
	}
	if err := fh.Close(); err != nil {
		_ = f.Remove(name)
		return "", err
	}
	return name, nil
}

func writeExclusive(f *os.Root, file string, data []byte) error {
	fh, err := f.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrExists
		}
		return err
	}
	if _, err := fh.Write(data); err != nil {
		_ = fh.Close()
		_ = f.Remove(file)
		return err
	}
	if err := fh.Close(); err != nil {
		_ = f.Remove(file)
		return err
	}
	return nil
}

func dirNames(root *os.Root) ([]string, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}
