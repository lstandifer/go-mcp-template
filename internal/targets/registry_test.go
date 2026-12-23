/*
Copyright © 2026 Leslie Standifer
*/

package targets

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/lstandifer/go-mcp-template/internal/inventory"
)

func TestLoadFileAndPasswordEnv(t *testing.T) {
	t.Setenv("TEST_TARGET_PW", "s3cret")
	dir := t.TempDir()
	path := filepath.Join(dir, "targets.json")
	raw := `{"targets":[{"name":"t1","host":"http://127.0.0.1:1","region":"us","group":"g1","username":"admin","password_env":"TEST_TARGET_PW"}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	reg, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	list, err := reg.List(context.Background(), "")
	if err != nil || len(list) != 1 || list[0].Name != "t1" || list[0].Group != "g1" {
		t.Fatalf("List = %+v, err=%v", list, err)
	}
}

func TestInventoryRegistryCachesListAndSecrets(t *testing.T) {
	var listCalls, secretCalls atomic.Int32

	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		if u != "svc" || p != "pw1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"healthy":true,"version":"1.0"}`))
	}))
	defer targetSrv.Close()

	invSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/inventory/targets":
			listCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"msg": map[string]any{
					"array": []map[string]any{
						{"name": "t1", "ip_or_fqdn": targetSrv.URL, "region": "us", "credential_id": "c1"},
					},
				},
			})
		case "/api/credentials/c1/secret":
			secretCalls.Add(1)
			_ = json.NewEncoder(w).Encode(inventory.Secret{Name: "svc", Username: "svc", Password: "pw1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer invSrv.Close()

	inv, err := inventory.New(invSrv.URL, "inv_key", false)
	if err != nil {
		t.Fatal(err)
	}
	reg := NewInventory(inv)

	ctx := context.Background()
	for range 2 {
		sess, err := reg.Open(ctx, "t1", "")
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		st, err := sess.Status(ctx)
		sess.Close()
		if err != nil || !st.Healthy {
			t.Fatalf("Status = %+v, err=%v", st, err)
		}
	}

	if listCalls.Load() != 1 || secretCalls.Load() != 1 {
		t.Fatalf("cache miss: listCalls=%d secretCalls=%d, want 1 each", listCalls.Load(), secretCalls.Load())
	}
}
