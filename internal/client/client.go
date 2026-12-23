/*
Copyright © 2026 Leslie Standifer
*/

// Package client talks to a managed target over HTTPS/REST.
//
// It demonstrates the connection patterns shared by infrastructure MCP servers:
//   - strict TLS 1.2+ by default, with an opt-in legacy TLS/cipher profile for
//     older enterprise appliances that cannot negotiate modern suites;
//   - CA pinning from raw PEM or base64-encoded PEM (as stored in the inventory);
//   - per-host concurrency slots so overlapping calls serialize against a single
//     target while running in parallel across different targets;
//   - stepped retries on transient 503 ("busy") responses.
//
// Replace Status and the REST paths in this package with your target device or
// service's actual API.
package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrUnauthorized is returned when a target refuses credentials. The registry
// uses this to drop a cached secret and re-read it once to pick up a rotation.
var ErrUnauthorized = errors.New("the target refused the credential")

// Target is one downstream device or service and how to reach it.
type Target struct {
	// Name is what this server calls the target, and what tools accept.
	Name string

	// Host is the address (host or host:port, optionally with http:// or
	// https:// scheme). Empty defaults to Name over https://.
	Host string

	Username string
	Password string

	// SkipVerify accepts any TLS certificate. CACertPEM, when set, verifies
	// against that certificate instead.
	SkipVerify bool
	CACertPEM  string

	// LegacyTLS enables TLS 1.0+ and legacy CBC/RSA/3DES cipher suites for
	// older appliances that do not support modern TLS 1.2+ AEAD suites.
	LegacyTLS bool
}

func (t Target) baseURL() string {
	h := strings.TrimRight(strings.TrimSpace(t.Host), "/")
	if h == "" {
		h = t.Name
	}
	if strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "https://") {
		return h
	}
	return "https://" + h
}

func (t Target) slotKey() string {
	return strings.ToLower(t.baseURL())
}

// ModernCipherSuites are the default TLS 1.2 AEAD suites (TLS 1.3 suites are
// always enabled automatically by Go's crypto/tls).
var ModernCipherSuites = []uint16{
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
}

// LegacyCipherSuites covers older enterprise appliances (for example older
// switches, storage arrays, or BMCs) that negotiate only CBC, RSA key exchange,
// or 3DES suites which Go leaves out of its defaults. Used only when
// Target.LegacyTLS is true.
var LegacyCipherSuites = []uint16{
	tls.TLS_AES_128_GCM_SHA256,
	tls.TLS_AES_256_GCM_SHA384,
	tls.TLS_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
	tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
	tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA,
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256,
	tls.TLS_RSA_WITH_AES_128_CBC_SHA,
	tls.TLS_RSA_WITH_AES_256_CBC_SHA,
	tls.TLS_RSA_WITH_AES_128_CBC_SHA256,
	tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
}

// TLSConfig builds the tls.Config for t. It uses TLS 1.2+ and ModernCipherSuites
// by default, switching to LegacyCipherSuites when t.LegacyTLS is true.
func (t Target) TLSConfig() (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		CipherSuites: ModernCipherSuites,
	}
	if t.LegacyTLS {
		cfg.MinVersion = tls.VersionTLS10 //nolint:gosec // G402: opted in for legacy appliances that speak nothing newer
		cfg.CipherSuites = LegacyCipherSuites
	}

	switch {
	case strings.TrimSpace(t.CACertPEM) != "":
		raw := []byte(t.CACertPEM)
		// The inventory stores CA certificates base64-encoded.
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(t.CACertPEM)); err == nil && len(decoded) > 0 {
			raw = decoded
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(raw) {
			return nil, fmt.Errorf("%s: the CA certificate is not PEM", t.Name)
		}
		cfg.RootCAs = pool
	case t.SkipVerify:
		cfg.InsecureSkipVerify = true //nolint:gosec // G402: opted into per target
	}

	return cfg, nil
}

// slots holds one token per target address so overlapping calls to the same
// target serialize while calls to different targets still run in parallel.
var slots sync.Map // lower-cased base URL -> chan struct{}

func slotFor(key string) chan struct{} {
	ch, _ := slots.LoadOrStore(key, make(chan struct{}, 1))
	return ch.(chan struct{})
}

// retryDelays are the pauses before retrying a 503 Service Unavailable answer.
// Overridable in tests.
var retryDelays = []time.Duration{
	5 * time.Second,
	10 * time.Second,
	20 * time.Second,
	30 * time.Second,
}

// Session is an active client session with one target.
type Session struct {
	target  Target
	http    *http.Client
	base    string
	release func()
}

// Open acquires the target's concurrency slot and creates a Session. Callers
// must call Close when finished.
func Open(ctx context.Context, t Target) (*Session, error) {
	slot := slotFor(t.slotKey())
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("%s: waiting for the target's other session to close: %w", t.Name, ctx.Err())
	}

	var once sync.Once
	release := func() { once.Do(func() { <-slot }) }

	tlsCfg, err := t.TLSConfig()
	if err != nil {
		release()
		return nil, err
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsCfg

	return &Session{
		target:  t,
		http:    &http.Client{Transport: transport, Timeout: 30 * time.Second},
		base:    t.baseURL(),
		release: release,
	}, nil
}

// Close releases the session's idle connections and its per-host slot.
// If your target API uses stateful login/logout tokens, perform logout here
// with context.WithoutCancel so cancelled callers never leak sessions.
func (s *Session) Close() {
	if s == nil {
		return
	}
	if tr, ok := s.http.Transport.(*http.Transport); ok {
		tr.CloseIdleConnections()
	}
	if s.release != nil {
		s.release()
	}
}

// Status is an example response returned by GET /api/status on a target.
type Status struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Healthy bool   `json:"healthy"`
	Details string `json:"details,omitempty"`
}

// Status fetches GET /api/status from the target.
func (s *Session) Status(ctx context.Context) (Status, error) {
	var st Status
	if err := s.Get(ctx, "/api/status", &st); err != nil {
		return Status{}, err
	}
	if st.Name == "" {
		st.Name = s.target.Name
	}
	return st, nil
}

// Get sends an authenticated GET request to path and decodes the JSON body
// into out, retrying transient 503 responses.
func (s *Session) Get(ctx context.Context, path string, out any) error {
	resp, body, err := s.do(ctx, http.MethodGet, path)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%s: %w (status %d)", s.target.Name, ErrUnauthorized, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s: GET %s returned status %d: %s", s.target.Name, path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("%s: decode %s: %w", s.target.Name, path, err)
		}
	}
	return nil
}

func (s *Session) do(ctx context.Context, method, path string) (*http.Response, []byte, error) {
	targetURL := s.base + path
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, targetURL, nil)
		if err != nil {
			return nil, nil, err
		}
		if s.target.Username != "" {
			req.SetBasicAuth(s.target.Username, s.target.Password)
		}
		req.Header.Set("Accept", "application/json")

		resp, err := s.http.Do(req)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", s.target.Name, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, nil, fmt.Errorf("%s: reading response: %w", s.target.Name, readErr)
		}

		if resp.StatusCode != http.StatusServiceUnavailable || attempt >= len(retryDelays) {
			return resp, body, nil
		}

		timer := time.NewTimer(retryDelays[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil, ctx.Err()
		case <-timer.C:
		}
	}
}
