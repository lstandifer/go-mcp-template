/*
Copyright © 2026 Leslie Standifer
*/

package client

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestTLSConfigDefaultsAndLegacy(t *testing.T) {
	modern, err := (Target{Name: "t1"}).TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	if modern.MinVersion != tls.VersionTLS12 || modern.InsecureSkipVerify {
		t.Fatalf("modern tls config = min %x skip %v", modern.MinVersion, modern.InsecureSkipVerify)
	}

	legacy, err := (Target{Name: "t2", LegacyTLS: true, SkipVerify: true}).TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	if legacy.MinVersion != tls.VersionTLS10 || !legacy.InsecureSkipVerify || len(legacy.CipherSuites) != len(LegacyCipherSuites) {
		t.Fatalf("legacy tls config = min %x skip %v suites %d", legacy.MinVersion, legacy.InsecureSkipVerify, len(legacy.CipherSuites))
	}
}

func TestTLSConfigAcceptsBase64CA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Status{Healthy: true, Version: "1.0"})
	}))
	defer srv.Close()

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	b64 := base64.StdEncoding.EncodeToString(certPEM)

	sess, err := Open(context.Background(), Target{Name: "tls-target", Host: srv.URL, CACertPEM: b64})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()

	st, err := sess.Status(context.Background())
	if err != nil || !st.Healthy || st.Version != "1.0" {
		t.Fatalf("Status = %+v, err=%v", st, err)
	}
}

func TestRetryOn503AndUnauthorized(t *testing.T) {
	orig := retryDelays
	retryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { retryDelays = orig })

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		if user != "admin" || pass != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if attempts.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(Status{Healthy: true, Version: "2.0"})
	}))
	defer srv.Close()

	// Retry recovers from transient 503s.
	sess, err := Open(context.Background(), Target{Name: "t1", Host: srv.URL, Username: "admin", Password: "good"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := sess.Status(context.Background())
	sess.Close()
	if err != nil || !st.Healthy || attempts.Load() != 3 {
		t.Fatalf("Status after 503s = %+v, err=%v, attempts=%d", st, err, attempts.Load())
	}

	// Wrong password yields ErrUnauthorized.
	bad, err := Open(context.Background(), Target{Name: "t1", Host: srv.URL, Username: "admin", Password: "bad"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = bad.Status(context.Background())
	bad.Close()
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("want ErrUnauthorized, got %v", err)
	}
}
