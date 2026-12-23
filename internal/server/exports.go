/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// exportTTL is how long a download link works.
const exportTTL = 15 * time.Minute

// maxExports caps the files held for download; the oldest goes first.
const maxExports = 32

// Exports hands files that tools build to the caller, so large reports never
// have to pass through the assistant's context. Where a file goes depends on
// how the call arrived:
//
//   - From gateway-mcp, the file is held in memory and its path,
//     /exports/<random id>/<file name>, is handed to the gateway in the
//     result's _meta (RelayMetaKey). The gateway gives the caller a link of
//     its own and fetches the file over the connection it already uses.
//   - Over http from anyone else, with a public URL, the file is held the same
//     way and the link is <public URL>/exports/<id>/<name>.
//   - With a directory (stdio), the file is written there and its path returned.
type Exports struct {
	publicURL string
	dir       string
	now       func() time.Time

	mu    sync.Mutex
	files map[string]export
	order []string
}

type export struct {
	name, mime string
	data       []byte
	expires    time.Time
}

var errExportsOff = errors.New("exports are off for this caller: call through gateway-mcp, which relays the download, " +
	"or set GO_MCP_TEMPLATE_PUBLIC_URL to the address direct callers reach this server at, or GO_MCP_TEMPLATE_EXPORT_DIR when running over stdio")

// RelayMetaKey is the _meta key a result names its relayed files under, for
// gateway-mcp: a list of {path, name, mime, bytes, expires}.
const RelayMetaKey = "io.gateway-mcp/files"

// RelayRequestKey is the _meta key gateway-mcp sets on the calls it forwards,
// saying it relays files named under RelayMetaKey.
const RelayRequestKey = "io.gateway-mcp/relay"

// Location is where Put left a file: a URL, a path on this machine, or, when
// Relayed, a path on this server for gateway-mcp to fetch.
type Location struct {
	Where   string
	Expires time.Time
	Relayed bool
}

// NewExports holds files for download at publicURL or, without one, writes
// them to dir. Calls from the gateway are relayed regardless.
func NewExports(publicURL, dir string) *Exports {
	return &Exports{
		publicURL: strings.TrimRight(strings.TrimSpace(publicURL), "/"),
		dir:       strings.TrimSpace(dir),
		now:       time.Now,
		files:     map[string]export{},
	}
}

// Put stores a file and reports where the caller can fetch it.
func (e *Exports) Put(name, mime string, data []byte, relay bool) (Location, error) {
	if e == nil || (!relay && e.publicURL == "" && e.dir == "") {
		return Location{}, errExportsOff
	}
	name = filepath.Base(name)

	if !relay && e.publicURL == "" {
		if err := os.MkdirAll(e.dir, 0o755); err != nil { //nolint:gosec // G301: user-configured export dir
			return Location{}, err
		}
		path := filepath.Join(e.dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return Location{}, err
		}
		return Location{Where: path}, nil
	}

	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return Location{}, err
	}
	id := hex.EncodeToString(raw)
	now := e.now()
	expires := now.Add(exportTTL)

	e.mu.Lock()
	defer e.mu.Unlock()
	e.prune(now)
	for len(e.order) >= maxExports {
		delete(e.files, e.order[0])
		e.order = e.order[1:]
	}
	e.files[id] = export{name: name, mime: mime, data: data, expires: expires}
	e.order = append(e.order, id)
	path := fmt.Sprintf("/exports/%s/%s", id, url.PathEscape(name))
	if relay {
		return Location{Where: path, Expires: expires, Relayed: true}, nil
	}
	return Location{Where: e.publicURL + path, Expires: expires}, nil
}

func (s *srv) export(req *mcp.CallToolRequest, name, mime string, data []byte, out map[string]any) (mcp.Meta, error) {
	loc, err := s.exports.Put(name, mime, data, viaGateway(req))
	if err != nil {
		return nil, err
	}
	switch {
	case loc.Relayed:
		out["download"] = "link added by gateway-mcp, good until " + loc.Expires.UTC().Format(time.RFC3339)
		return mcp.Meta{RelayMetaKey: []map[string]any{{
			"path": loc.Where, "name": filepath.Base(name), "mime": mime, "bytes": len(data),
			"expires": loc.Expires.UTC().Format(time.RFC3339),
		}}}, nil
	case strings.Contains(loc.Where, "://"):
		out["url"], out["expires"] = loc.Where, loc.Expires.UTC().Format(time.RFC3339)
	default:
		out["path"] = loc.Where
	}
	return nil, nil
}

func withMeta(res *mcp.CallToolResult, out any, err error, meta mcp.Meta) (*mcp.CallToolResult, any, error) {
	if res != nil && len(meta) > 0 {
		res.Meta = meta
	}
	return res, out, err
}

func (e *Exports) prune(now time.Time) {
	kept := e.order[:0]
	for _, id := range e.order {
		if now.After(e.files[id].expires) {
			delete(e.files, id)
			continue
		}
		kept = append(kept, id)
	}
	e.order = kept
}

// ServeHTTP serves GET /exports/{id}/{name}.
func (e *Exports) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.PathValue("name")
	e.mu.Lock()
	e.prune(e.now())
	f, ok := e.files[id]
	e.mu.Unlock()
	if !ok || f.name != name {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", f.mime)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", f.name))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(f.data)
}
