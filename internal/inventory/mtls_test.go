/*
Copyright © 2026 Leslie Standifer
*/

package inventory

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestIdentityPersistence(t *testing.T) {
	dir := t.TempDir()

	id1, err := LoadOrCreateIdentity(dir, "go-mcp-template")
	if err != nil {
		t.Fatalf("first LoadOrCreateIdentity: %v", err)
	}
	if !id1.Created || id1.Fingerprint == "" {
		t.Fatalf("unexpected first identity: %+v", id1)
	}

	id2, err := LoadOrCreateIdentity(dir, "go-mcp-template")
	if err != nil {
		t.Fatalf("second LoadOrCreateIdentity: %v", err)
	}
	if id2.Created || id1.Fingerprint != id2.Fingerprint {
		t.Fatalf("identity did not persist cleanly: %s vs %s", id1.Fingerprint, id2.Fingerprint)
	}
}

func TestMTLSRefusedOverHTTP(t *testing.T) {
	force := true
	_, err := NewWithOptions(Options{
		Server:      "http://inventory-api:3000",
		IdentityDir: t.TempDir(),
		ServiceName: "go-mcp-template",
		MTLS:        &force,
	})
	if err == nil {
		t.Fatal("expected error when mTLS is forced over plain http")
	}
}

func TestMTLSEnrollmentAndCertPresentation(t *testing.T) {
	var approved atomic.Bool

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			http.Error(w, `{"message":"no client certificate"}`, http.StatusUnauthorized)
			return
		}
		fp := spkiFingerprint(r.TLS.PeerCertificates[0])

		switch r.URL.Path {
		case "/api/mcp-clients/enrollment":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(EnrollmentStatus{Fingerprint: fp, State: "pending", PollAfterSeconds: 30})
				return
			}
			state := "pending"
			if approved.Load() {
				state = "approved"
			}
			_ = json.NewEncoder(w).Encode(EnrollmentStatus{Fingerprint: fp, State: state, PollAfterSeconds: 30})
		case "/api/credentials/cred-1/secret":
			if !approved.Load() {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "not_approved", "message": "pending"})
				return
			}
			if r.Header.Get("Authorization") != "" {
				t.Errorf("expected no Authorization header for mTLS call, got %q", r.Header.Get("Authorization"))
			}
			_ = json.NewEncoder(w).Encode(Secret{Name: "svc", Username: "admin", Password: "secret"})
		default:
			http.NotFound(w, r)
		}
	}))
	srv.TLS = &tls.Config{
		ClientAuth: tls.RequestClientCert,
		ClientCAs:  x509.NewCertPool(),
	}
	srv.StartTLS()
	defer srv.Close()

	client, err := NewWithOptions(Options{
		Server:        srv.URL,
		SkipTLSVerify: true,
		IdentityDir:   t.TempDir(),
		ServiceName:   "go-mcp-template",
		Version:       "1.0.0",
	})
	if err != nil {
		t.Fatalf("NewWithOptions: %v", err)
	}
	if !client.UsingMTLS() {
		t.Fatal("expected mTLS enabled")
	}

	ctx := context.Background()
	st, err := client.Enroll(ctx)
	if err != nil || st.State != "pending" {
		t.Fatalf("Enroll = %+v, err=%v", st, err)
	}

	approved.Store(true)
	st, err = client.CheckEnrollment(ctx)
	if err != nil || st.State != "approved" {
		t.Fatalf("CheckEnrollment = %+v, err=%v", st, err)
	}
	sec, err := client.Secret(ctx, "cred-1", "")
	if err != nil || sec.Password != "secret" {
		t.Fatalf("Secret = %+v, err=%v", sec, err)
	}
}
