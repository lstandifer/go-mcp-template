/*
Copyright © 2026 Leslie Standifer
*/

package gatewaytls

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca *testCA) sign(t *testing.T, pub any, uri string, usage x509.ExtKeyUsage) []byte {
	t.Helper()
	u, _ := url.Parse(uri)
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}, URIs: []*url.URL{u},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, pub, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func (ca *testCA) clientCert(t *testing.T, uri string) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	certPEM := ca.sign(t, &key.PublicKey, uri, x509.ExtKeyUsageClientAuth)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	pair, err := tls.X509KeyPair(certPEM, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

type fakeGateway struct {
	t        *testing.T
	ca       *testCA
	mu       sync.Mutex
	approved bool
	csr      *x509.CertificateRequest
	server   string
	posts    int
}

func (g *fakeGateway) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /enroll", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		_ = json.NewDecoder(r.Body).Decode(&req)
		block, _ := pem.Decode([]byte(req["csr"]))
		csr, err := x509.ParseCertificateRequest(block.Bytes)
		if err != nil || csr.CheckSignature() != nil {
			http.Error(w, `{"error":"bad csr"}`, http.StatusBadRequest)
			return
		}
		g.mu.Lock()
		g.csr, g.server = csr, req["server"]
		g.posts++
		g.mu.Unlock()
		g.respond(w)
	})
	mux.HandleFunc("GET /enroll/{fp}", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		known := g.csr != nil && spki(g.csr.RawSubjectPublicKeyInfo) == r.PathValue("fp")
		g.mu.Unlock()
		if !known {
			http.Error(w, `{"error":"unknown enrollment"}`, http.StatusNotFound)
			return
		}
		g.respond(w)
	})
	return mux
}

func (g *fakeGateway) respond(w http.ResponseWriter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]any{
		"fingerprint": spki(g.csr.RawSubjectPublicKeyInfo), "server": g.server,
		"state": "pending", "poll_after_seconds": 1,
	}
	if g.approved {
		out["state"] = "approved"
		out["certificate"] = string(g.ca.sign(g.t, g.csr.PublicKey, ServerURIPrefix+g.server, x509.ExtKeyUsageServerAuth))
		out["ca"] = string(g.ca.pem)
	}
	_ = json.NewEncoder(w).Encode(out)
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestEnrollApproveServe(t *testing.T) {
	ca := newTestCA(t)
	g := &fakeGateway{t: t, ca: ca}
	gw := httptest.NewServer(g.handler())
	defer gw.Close()

	addr := freeAddr(t)
	dir := t.TempDir()
	m, err := New(Options{EnrollURL: gw.URL, Server: "go-mcp-template", Dir: dir, Listen: addr, ServiceName: "go-mcp-template", Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)

	time.Sleep(200 * time.Millisecond)
	select {
	case <-m.Ready():
		t.Fatal("ready before approval")
	default:
	}
	g.mu.Lock()
	if g.posts != 1 || g.server != "go-mcp-template" || spki(g.csr.RawSubjectPublicKeyInfo) != m.Fingerprint() {
		g.mu.Unlock()
		t.Fatalf("enrollment: posts=%d server=%q", g.posts, g.server)
	}
	g.approved = true
	g.mu.Unlock()

	resp, err := m.poll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.install([]byte(resp.Certificate), []byte(resp.CA), true); err != nil {
		t.Fatal(err)
	}
	<-m.Ready()

	var sawGateway bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawGateway = m.IsGateway(r) && r.Header.Get("Authorization") == "Bearer "+PlaceholderBearer
		_, _ = w.Write([]byte("ok"))
	})
	go func() { _ = m.Serve(ctx, handler) }()
	waitListening(t, addr)

	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	get := func(cert *tls.Certificate) error {
		cfg := &tls.Config{RootCAs: pool, InsecureSkipVerify: true}
		if cert != nil {
			cfg.Certificates = []tls.Certificate{*cert}
		}
		tr := &http.Transport{TLSClientConfig: cfg}
		defer tr.CloseIdleConnections()
		res, err := (&http.Client{Transport: tr, Timeout: 3 * time.Second}).Get("https://" + addr + "/mcp")
		if err != nil {
			return err
		}
		return res.Body.Close()
	}

	good := ca.clientCert(t, GatewayURI)
	if err := get(&good); err != nil || !sawGateway {
		t.Fatalf("gateway refused: %v (saw gateway %v)", err, sawGateway)
	}
	if err := get(nil); err == nil {
		t.Fatal("no client certificate accepted")
	}
	impostor := ca.clientCert(t, ServerURIPrefix+"other")
	if err := get(&impostor); err == nil {
		t.Fatal("a non-gateway certificate from the same CA accepted")
	}
	foreign := newTestCA(t).clientCert(t, GatewayURI)
	if err := get(&foreign); err == nil {
		t.Fatal("a certificate from another CA accepted")
	}

	m2, err := New(Options{EnrollURL: gw.URL, Server: "go-mcp-template", Dir: dir, Listen: addr, ServiceName: "go-mcp-template", Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	if m2.Fingerprint() != m.Fingerprint() {
		t.Fatal("key not persisted")
	}
	select {
	case <-m2.Ready():
	default:
		t.Fatal("saved certificate not loaded")
	}
}

func TestInstallRefuses(t *testing.T) {
	ca := newTestCA(t)
	m, err := New(Options{EnrollURL: "http://x", Server: "go-mcp-template", Dir: t.TempDir(), Listen: ":0", ServiceName: "go-mcp-template", Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	ours := ca.sign(t, &m.key.PublicKey, ServerURIPrefix+"go-mcp-template", x509.ExtKeyUsageServerAuth)

	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err := m.install(ca.sign(t, &other.PublicKey, ServerURIPrefix+"go-mcp-template", x509.ExtKeyUsageServerAuth), ca.pem, false); err == nil {
		t.Fatal("certificate for another key accepted")
	}
	if err := m.install(ours, newTestCA(t).pem, false); err == nil {
		t.Fatal("certificate not chaining to the CA accepted")
	}

	pinned, err := New(Options{
		EnrollURL: "http://x", Server: "go-mcp-template", Dir: m.opts.Dir, Listen: ":0", ServiceName: "go-mcp-template", Log: quiet(),
		CAFingerprint: "sha256:00000000000000000000000000000000000000000000000000000000000000ff",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := pinned.install(ours, ca.pem, false); err == nil {
		t.Fatal("CA not matching the pin accepted")
	}

	if err := m.install(ours, ca.pem, false); err != nil {
		t.Fatalf("good certificate refused: %v", err)
	}
	ca2 := newTestCA(t)
	if err := m.install(ca2.sign(t, &m.key.PublicKey, ServerURIPrefix+"go-mcp-template", x509.ExtKeyUsageServerAuth), ca2.pem, false); err == nil {
		t.Fatal("CA change accepted")
	}
}

func TestFromEnv(t *testing.T) {
	t.Setenv("GATEWAY_ENROLL_URL", "")
	if o, err := FromEnv("go-mcp-template", "v1", quiet()); o != nil || err != nil {
		t.Fatalf("unset: %v %v", o, err)
	}
	t.Setenv("GATEWAY_ENROLL_URL", "http://gateway-mcp-mcp-1:8090/")
	if _, err := FromEnv("go-mcp-template", "v1", quiet()); err == nil {
		t.Fatal("missing server name accepted")
	}
	t.Setenv("GATEWAY_SERVER_NAME", "go-mcp-template")
	o, err := FromEnv("go-mcp-template", "v1", quiet())
	if err != nil {
		t.Fatal(err)
	}
	if o.EnrollURL != "http://gateway-mcp-mcp-1:8090" || o.Listen != ":8443" || o.Dir != "/var/lib/go-mcp-template/gateway-tls" {
		t.Fatalf("defaults: %+v", o)
	}
	t.Setenv("GATEWAY_CA_FINGERPRINT", "nope")
	if _, err := FromEnv("go-mcp-template", "v1", quiet()); err == nil {
		t.Fatal("bad pin accepted")
	}
}

func waitListening(t *testing.T, addr string) {
	t.Helper()
	for range 50 {
		if c, err := net.Dial("tcp", addr); err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("listener did not start")
}
