/*
Copyright © 2026 Leslie Standifer
*/

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lstandifer/go-mcp-template/internal/templatehost"
)

func TestTemplateAPIOnlyForTheGateway(t *testing.T) {
	plain := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	tpl := TemplateAPI{Store: &templatehost.Store{BuiltinDir: t.TempDir(), CustomDir: t.TempDir()}}
	for name, h := range map[string]http.Handler{
		"plain":            plain,
		"mTLS, no gateway": gatewayHandler(plain, nil, tpl, nil),
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/templates", nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: GET /templates = %d, want 404", name, rec.Code)
		}
	}
}
