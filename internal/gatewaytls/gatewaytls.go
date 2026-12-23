/*
Copyright © 2026 Leslie Standifer
*/

// Package gatewaytls lets this server accept the MCP gateway over mutual TLS
// instead of a shared static token.
//
// The server keeps a persistent P-256 key, enrolls it with the gateway
// (POST <GATEWAY_ENROLL_URL>/enroll with a CSR and the gateway server name it
// wants to be), and polls until an admin approves it in the gateway. The
// gateway then hands back a certificate from its own CA, bound to the
// gateway server name, plus the CA certificate. Only then does a second
// listener start (GATEWAY_TLS_LISTEN, default :8443): TLS with that
// certificate, requiring a client certificate from the same CA that carries
// the gateway's identity (URI SAN urn:gateway-mcp:gateway). A request that
// arrives there is the gateway; the plain listener and its token are
// untouched.
//
// The CA is pinned to GATEWAY_CA_FINGERPRINT when set, and otherwise trusted
// on first approval and remembered: a different CA later is refused until the
// directory is cleared. Certificates are renewed by the gateway; this side
// re-fetches on the gateway's poll schedule and swaps them in without a
// restart.
//
// The package uses only the standard library, so it is copied as-is between
// the MCP server repos (like internal/inventory). Keep the copies in step.
package gatewaytls

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// GatewayURI is the URI SAN on the gateway's client certificate.
	GatewayURI = "urn:gateway-mcp:gateway"
	// ServerURIPrefix + gateway server name is this server's URI SAN.
	ServerURIPrefix = "urn:gateway-mcp:server:"

	keyFile  = "key.pem"
	certFile = "cert.pem"
	caFile   = "ca.pem"

	minPoll     = 15 * time.Second
	maxPoll     = 6 * time.Hour
	defaultPoll = 30 * time.Second
	errorPoll   = time.Minute
)

// Options configures a Manager. See FromEnv.
type Options struct {
	EnrollURL     string // base URL of the gateway's mcp service, e.g. http://gateway-mcp-mcp-1:8090
	Server        string // gateway server name to enroll as, e.g. go-mcp-template
	Dir           string // where the key, certificate and CA are kept
	Listen        string // mTLS listen address
	CAFingerprint string // optional pin, "sha256:<hex>" of the CA's public key
	ServiceName   string
	Version       string
	Log           *slog.Logger
	HTTPClient    *http.Client
}

// FromEnv reads the GATEWAY_* settings. It returns nil, nil when
// GATEWAY_ENROLL_URL is unset: gateway mTLS is opt-in.
func FromEnv(serviceName, version string, log *slog.Logger) (*Options, error) {
	get := func(k string) string { return strings.TrimSpace(os.Getenv(k)) }
	enroll := get("GATEWAY_ENROLL_URL")
	if enroll == "" {
		return nil, nil
	}
	if !strings.HasPrefix(enroll, "http://") && !strings.HasPrefix(enroll, "https://") {
		return nil, fmt.Errorf("GATEWAY_ENROLL_URL must be an http(s) URL, got %q", enroll)
	}
	o := &Options{
		EnrollURL:     strings.TrimRight(enroll, "/"),
		Server:        get("GATEWAY_SERVER_NAME"),
		Dir:           get("GATEWAY_TLS_DIR"),
		Listen:        get("GATEWAY_TLS_LISTEN"),
		CAFingerprint: strings.ToLower(get("GATEWAY_CA_FINGERPRINT")),
		ServiceName:   serviceName,
		Version:       version,
		Log:           log,
	}
	if o.Server == "" {
		return nil, errors.New("GATEWAY_ENROLL_URL is set but GATEWAY_SERVER_NAME (this server's name in the gateway) is not")
	}
	if o.Dir == "" {
		o.Dir = path.Join("/var/lib", serviceName, "gateway-tls") // a container path
	}
	if o.Listen == "" {
		o.Listen = ":8443"
	}
	if o.CAFingerprint != "" && !validFingerprint(o.CAFingerprint) {
		return nil, fmt.Errorf("GATEWAY_CA_FINGERPRINT must look like sha256:<64 hex>, got %q", o.CAFingerprint)
	}
	return o, nil
}

// Manager holds the identity and the current certificate.
type Manager struct {
	opts        Options
	key         *ecdsa.PrivateKey
	csrPEM      []byte
	fingerprint string

	mu    sync.RWMutex
	cert  *tls.Certificate
	leaf  *x509.Certificate
	ca    *x509.Certificate
	pool  *x509.CertPool
	state string
	ready chan struct{}
	once  sync.Once
}

// New loads or creates the key and loads any certificate saved by an
// earlier run, so a restart serves mTLS at once.
func New(opts Options) (*Manager, error) {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("gateway tls dir: %w", err)
	}
	m := &Manager{opts: opts, ready: make(chan struct{})}
	key, created, err := loadOrCreateKey(filepath.Join(opts.Dir, keyFile))
	if err != nil {
		return nil, err
	}
	m.key = key
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: opts.ServiceName},
	}, key)
	if err != nil {
		return nil, err
	}
	m.csrPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	m.fingerprint = spki(pubDER)
	if created {
		opts.Log.Info("gateway mTLS key generated", "fingerprint", m.fingerprint, "dir", opts.Dir)
	} else {
		opts.Log.Info("gateway mTLS key loaded", "fingerprint", m.fingerprint)
	}

	certPEM, errC := os.ReadFile(filepath.Join(opts.Dir, certFile)) //nolint:gosec // G304: path is within configured TLS dir
	caPEM, errA := os.ReadFile(filepath.Join(opts.Dir, caFile))     //nolint:gosec // G304: path is within configured TLS dir
	if errC == nil && errA == nil {
		if err := m.install(certPEM, caPEM, false); err != nil {
			opts.Log.Warn("saved gateway certificate not usable; enrolling again", "err", err)
		}
	} else if errA == nil {
		// Keep the remembered CA even without a certificate, for the
		// trust-on-first-use check.
		if ca, err := parseCert(caPEM); err == nil {
			m.ca = ca
		}
	}
	return m, nil
}

// Fingerprint is this server's key fingerprint, as the gateway shows it.
func (m *Manager) Fingerprint() string { return m.fingerprint }

// Listen is the mTLS listen address.
func (m *Manager) Listen() string { return m.opts.Listen }

// Ready is closed once a certificate is installed.
func (m *Manager) Ready() <-chan struct{} { return m.ready }

// enrollResponse mirrors the gateway's.
type enrollResponse struct {
	Fingerprint      string `json:"fingerprint"`
	Server           string `json:"server"`
	State            string `json:"state"`
	Reason           string `json:"reason"`
	PollAfterSeconds int    `json:"poll_after_seconds"`
	Certificate      string `json:"certificate"`
	CA               string `json:"ca"`
	Error            string `json:"error"`
}

// Run enrolls and polls until ctx ends. It never exits the process over the
// gateway's verdict; it logs each change of state.
func (m *Manager) Run(ctx context.Context) {
	enroll := true
	for {
		var (
			resp enrollResponse
			err  error
		)
		if enroll {
			resp, err = m.post(ctx)
		} else {
			resp, err = m.poll(ctx)
			if errors.Is(err, errUnknown) {
				enroll = true
				continue
			}
		}
		wait := errorPoll
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			m.opts.Log.Warn("gateway enrollment", "err", err, "retry_in", wait.String())
		} else {
			enroll = false
			m.report(resp)
			if resp.State == "approved" && resp.Certificate != "" {
				if err := m.install([]byte(resp.Certificate), []byte(resp.CA), true); err != nil {
					m.opts.Log.Error("gateway certificate refused", "err", err)
				}
			}
			wait = clamp(time.Duration(resp.PollAfterSeconds) * time.Second)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (m *Manager) report(r enrollResponse) {
	m.mu.Lock()
	changed := r.State != m.state
	m.state = r.State
	m.mu.Unlock()
	if !changed {
		return
	}
	log := m.opts.Log.With("fingerprint", m.fingerprint, "server", r.Server)
	switch r.State {
	case "pending":
		log.Info("gateway mTLS enrollment pending: approve it in the gateway (Servers > Upstream enrollments, or gateway-cli enrollment approve)")
	case "approved":
		log.Info("gateway mTLS enrollment approved")
	case "denied":
		log.Warn("gateway mTLS enrollment denied", "reason", r.Reason)
	case "blacklisted":
		log.Warn("gateway mTLS key is blacklisted by the gateway")
	}
}

var errUnknown = errors.New("enrollment unknown to the gateway")

func (m *Manager) post(ctx context.Context) (enrollResponse, error) {
	body, _ := json.Marshal(map[string]string{
		"csr": string(m.csrPEM), "server": m.opts.Server,
		"service": m.opts.ServiceName, "version": m.opts.Version,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.opts.EnrollURL+"/enroll", bytes.NewReader(body))
	if err != nil {
		return enrollResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	return m.do(req)
}

func (m *Manager) poll(ctx context.Context) (enrollResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.opts.EnrollURL+"/enroll/"+m.fingerprint, nil)
	if err != nil {
		return enrollResponse{}, err
	}
	return m.do(req)
}

func (m *Manager) do(req *http.Request) (enrollResponse, error) {
	res, err := m.opts.HTTPClient.Do(req)
	if err != nil {
		return enrollResponse{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return enrollResponse{}, err
	}
	var out enrollResponse
	_ = json.Unmarshal(b, &out)
	switch {
	case res.StatusCode == http.StatusNotFound && req.Method == http.MethodGet:
		return out, errUnknown
	case res.StatusCode == http.StatusForbidden && out.State == "blacklisted":
		out.PollAfterSeconds = int(maxPoll.Seconds())
		return out, nil
	case res.StatusCode != http.StatusOK:
		msg := out.Error
		if msg == "" {
			msg = strings.TrimSpace(string(b))
		}
		return out, fmt.Errorf("gateway answered %s: %s", res.Status, msg)
	}
	if out.Fingerprint != "" && out.Fingerprint != m.fingerprint {
		return out, fmt.Errorf("gateway answered for fingerprint %s, not ours", out.Fingerprint)
	}
	return out, nil
}

// install checks and swaps in a certificate. The certificate must be for our
// key, chain to the CA, and the CA must match the pin or the remembered CA.
func (m *Manager) install(certPEM, caPEM []byte, save bool) error {
	leaf, err := parseCert(certPEM)
	if err != nil {
		return fmt.Errorf("certificate: %w", err)
	}
	ca, err := parseCert(caPEM)
	if err != nil {
		return fmt.Errorf("ca: %w", err)
	}
	if !ca.IsCA {
		return errors.New("ca certificate is not a CA")
	}
	caFP := spki(ca.RawSubjectPublicKeyInfo)
	if m.opts.CAFingerprint != "" && caFP != m.opts.CAFingerprint {
		return fmt.Errorf("gateway CA %s does not match GATEWAY_CA_FINGERPRINT", caFP)
	}
	m.mu.RLock()
	known := m.ca
	m.mu.RUnlock()
	if known != nil && !bytes.Equal(known.Raw, ca.Raw) {
		return fmt.Errorf("gateway CA changed (now %s); clear %s to trust a new one", caFP, m.opts.Dir)
	}
	if spki(leaf.RawSubjectPublicKeyInfo) != m.fingerprint {
		return errors.New("certificate is not for this server's key")
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return fmt.Errorf("certificate: %w", err)
	}
	name := ""
	for _, u := range leaf.URIs {
		if s, ok := strings.CutPrefix(u.String(), ServerURIPrefix); ok {
			name = s
		}
	}
	if name == "" {
		return errors.New("certificate carries no gateway server name")
	}

	m.mu.RLock()
	same := m.leaf != nil && bytes.Equal(m.leaf.Raw, leaf.Raw)
	m.mu.RUnlock()
	if same {
		return nil
	}
	if save {
		if err := writeFile(filepath.Join(m.opts.Dir, caFile), caPEM, 0o644); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(m.opts.Dir, certFile), certPEM, 0o644); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.cert = &tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: m.key, Leaf: leaf}
	m.leaf, m.ca, m.pool = leaf, ca, pool
	m.mu.Unlock()
	m.opts.Log.Info("gateway mTLS certificate installed", "server", name, "not_after", leaf.NotAfter, "ca", caFP)
	m.once.Do(func() { close(m.ready) })
	return nil
}

// TLSConfig serves the current certificate and admits only the gateway.
func (m *Manager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			m.mu.RLock()
			defer m.mu.RUnlock()
			if m.cert == nil {
				return nil, errors.New("no gateway certificate yet")
			}
			return m.cert, nil
		},
		// Verified in VerifyConnection against the current CA, which can be
		// installed after the config is built.
		ClientAuth: tls.RequireAnyClientCert,
		VerifyConnection: func(cs tls.ConnectionState) error {
			return m.verifyGateway(cs.PeerCertificates)
		},
	}
}

func (m *Manager) verifyGateway(certs []*x509.Certificate) error {
	if len(certs) == 0 {
		return errors.New("no client certificate")
	}
	m.mu.RLock()
	pool := m.pool
	m.mu.RUnlock()
	if pool == nil {
		return errors.New("no gateway CA yet")
	}
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	if _, err := certs[0].Verify(x509.VerifyOptions{
		Roots:         pool,
		Intermediates: inter,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		return fmt.Errorf("client certificate: %w", err)
	}
	for _, u := range certs[0].URIs {
		if u.String() == GatewayURI {
			return nil
		}
	}
	return errors.New("client certificate is not the gateway's")
}

// IsGateway reports whether r arrived on the mTLS listener from the gateway.
// The plain listener never has r.TLS, and the handshake already refused
// anything else; the check is repeated so a mistake in wiring fails closed.
func (m *Manager) IsGateway(r *http.Request) bool {
	if m == nil || r == nil || r.TLS == nil {
		return false
	}
	return m.verifyGateway(r.TLS.PeerCertificates) == nil
}

// Serve runs the mTLS listener with handler once a certificate is installed,
// until ctx ends. handler typically sits behind a bearer-token check: a
// placeholder bearer is added to gateway requests that carry none, so that
// check reaches a verifier which then accepts on IsGateway.
func (m *Manager) Serve(ctx context.Context, handler http.Handler) error {
	select {
	case <-ctx.Done():
		return nil
	case <-m.ready:
	}
	srv := &http.Server{
		Addr:              m.opts.Listen,
		Handler:           m.withPlaceholderBearer(handler),
		TLSConfig:         m.TLSConfig(),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(m.opts.Log.Handler(), slog.LevelDebug),
	}
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServeTLS("", "") }()
	m.opts.Log.Info("gateway mTLS listening", "addr", m.opts.Listen)
	select {
	case err := <-errs:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

// PlaceholderBearer is what withPlaceholderBearer sends. It grants nothing
// by itself: a verifier must accept a request only on IsGateway.
const PlaceholderBearer = "gateway-mtls"

func (m *Manager) withPlaceholderBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" && m.IsGateway(r) {
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer "+PlaceholderBearer)
		}
		next.ServeHTTP(w, r)
	})
}

// ---- helpers ----

func loadOrCreateKey(path string) (*ecdsa.PrivateKey, bool, error) {
	if b, err := os.ReadFile(path); err == nil { //nolint:gosec // G304: path is within configured TLS dir
		block, _ := pem.Decode(b)
		if block == nil {
			return nil, false, fmt.Errorf("%s: not PEM", path)
		}
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", path, err)
		}
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return nil, false, fmt.Errorf("%s: not an ECDSA key", path)
		}
		return ec, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, false, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, false, err
	}
	if err := writeFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return nil, false, err
	}
	return key, true, nil
}

// writeFile replaces path atomically.
func writeFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func parseCert(b []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("expected a PEM CERTIFICATE")
	}
	return x509.ParseCertificate(block.Bytes)
}

func spki(der []byte) string {
	sum := sha256.Sum256(der)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func validFingerprint(s string) bool {
	h, ok := strings.CutPrefix(s, "sha256:")
	if !ok || len(h) != 64 {
		return false
	}
	_, err := hex.DecodeString(h)
	return err == nil
}

func clamp(d time.Duration) time.Duration {
	switch {
	case d <= 0:
		return defaultPoll
	case d < minPoll:
		return minPoll
	case d > maxPoll:
		return maxPoll
	}
	return d
}
