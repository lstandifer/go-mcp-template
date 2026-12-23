/*
Copyright © 2026 Leslie Standifer
*/

package templatehost

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func newAPI(t *testing.T, allow bool) (*Store, *httptest.Server, *atomic.Int32) {
	t.Helper()
	s := newStore(t)
	var changes atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "mcp") })
	h := Wrap(next, Options{Store: s, Allow: func(*http.Request) bool { return allow }, Changed: func() { changes.Add(1) }})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return s, srv, &changes
}

func do(t *testing.T, method, url, body string, hdr ...string) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestRefusedCallerSeesNothing(t *testing.T) {
	s, srv, changes := newAPI(t, false)
	put(t, filepath.Join(s.BuiltinDir, "daily.md"), "Built in.")
	_, missing, _ := do(t, "GET", srv.URL+"/no-such-route", "")
	for _, c := range []struct{ method, path string }{
		{"GET", "/templates"}, {"GET", "/templates/builtin/daily.md"},
		{"PUT", "/templates/custom/x.md"}, {"DELETE", "/templates/custom/x.md"},
		{"POST", "/templates/custom/x.md/rename"},
	} {
		code, body, _ := do(t, c.method, srv.URL+c.path, "x", "If-None-Match", "*")
		if code != http.StatusNotFound || body != "404 page not found\n" {
			t.Errorf("%s %s = %d %q, want a plain 404", c.method, c.path, code, body)
		}
	}
	if missing != "mcp" {
		t.Fatalf("other paths must reach the wrapped handler, got %q", missing)
	}
	if changes.Load() != 0 {
		t.Fatal("a refused write signalled a change")
	}
}

func TestAPI(t *testing.T) {
	s, srv, changes := newAPI(t, true)
	put(t, filepath.Join(s.BuiltinDir, "daily.md"), "Built in.")

	code, body, _ := do(t, "GET", srv.URL+"/templates", "")
	var l Listing
	if code != 200 || json.Unmarshal([]byte(body), &l) != nil || len(l.Builtin) != 1 || !l.CustomStore || !l.Writable {
		t.Fatalf("listing = %d %s", code, body)
	}

	code, body, hdr := do(t, "GET", srv.URL+"/templates/builtin/daily.md", "")
	if code != 200 || body != "Built in." || hdr.Get("ETag") != `"`+Digest([]byte("Built in."))+`"` {
		t.Fatalf("read = %d %q etag %q", code, body, hdr.Get("ETag"))
	}

	if code, _, _ := do(t, "PUT", srv.URL+"/templates/custom/mine.md", "One."); code != http.StatusPreconditionRequired {
		t.Fatalf("PUT without a precondition = %d", code)
	}
	if code, _, _ := do(t, "PUT", srv.URL+"/templates/custom/mine.md", "One.", "If-None-Match", "*"); code != 200 {
		t.Fatalf("create = %d", code)
	}
	if code, _, _ := do(t, "PUT", srv.URL+"/templates/custom/mine.md", "Again.", "If-None-Match", "*"); code != http.StatusConflict {
		t.Fatalf("second create = %d", code)
	}
	if code, _, _ := do(t, "PUT", srv.URL+"/templates/custom/mine.md", "Two.", "If-Match", `"deadbeef"`); code != http.StatusPreconditionFailed {
		t.Fatalf("stale replace = %d", code)
	}
	if code, _, _ := do(t, "PUT", srv.URL+"/templates/custom/mine.md", "Two.", "If-Match", `"`+Digest([]byte("One."))+`"`); code != 200 {
		t.Fatalf("replace = %d", code)
	}
	if code, _, _ := do(t, "PUT", srv.URL+"/templates/builtin/daily.md", "x", "If-None-Match", "*"); code != http.StatusMethodNotAllowed && code != http.StatusNotFound {
		t.Fatalf("write to built-in = %d", code)
	}
	if code, _, _ := do(t, "POST", srv.URL+"/templates/custom/mine.md/rename", `{"to":"new.md"}`); code != 200 {
		t.Fatalf("rename = %d", code)
	}
	if code, _, _ := do(t, "POST", srv.URL+"/templates/custom/new.md/rename", `{"to":"../x.md"}`); code != http.StatusBadRequest {
		t.Fatalf("rename to a bad name = %d", code)
	}
	if code, _, _ := do(t, "DELETE", srv.URL+"/templates/custom/new.md", ""); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if code, _, _ := do(t, "DELETE", srv.URL+"/templates/custom/new.md", ""); code != http.StatusNotFound {
		t.Fatalf("second delete = %d", code)
	}
	if got := changes.Load(); got != 4 {
		t.Fatalf("changes signalled = %d, want 4 (create, replace, rename, delete)", got)
	}
}
