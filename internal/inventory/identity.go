/*
Copyright © 2026 Leslie Standifer
*/

package inventory

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

const (
	certFileName = "client.crt"
	keyFileName  = "client.key"
	certLifetime = 10 * 365 * 24 * time.Hour
	certSkew     = time.Hour
	serialBits   = 128
)

// Identity holds this MCP server's persistent mTLS client certificate and
// SPKI SHA-256 fingerprint ("sha256:<hex>").
type Identity struct {
	Cert        tls.Certificate
	CertPEM     string
	Fingerprint string
	Dir         string
	Created     bool
}

// LoadOrCreateIdentity loads an existing ECDSA P-256 client certificate from
// dir or generates and persists a new one on first run.
func LoadOrCreateIdentity(dir, serviceName string) (*Identity, error) {
	if dir == "" {
		dir = defaultIdentityDir(serviceName)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create identity directory %s: %w", dir, err)
	}

	certPath := filepath.Join(dir, certFileName)
	keyPath := filepath.Join(dir, keyFileName)

	_, certErr := os.Stat(certPath)
	_, keyErr := os.Stat(keyPath)
	if certErr == nil && keyErr == nil {
		return loadIdentity(certPath, keyPath, dir)
	}
	if !errors.Is(certErr, os.ErrNotExist) && certErr != nil {
		return nil, fmt.Errorf("stat %s: %w", certPath, certErr)
	}
	if !errors.Is(keyErr, os.ErrNotExist) && keyErr != nil {
		return nil, fmt.Errorf("stat %s: %w", keyPath, keyErr)
	}

	return generateIdentity(certPath, keyPath, dir, serviceName)
}

func defaultIdentityDir(serviceName string) string {
	if serviceName == "" {
		serviceName = "mcp-server"
	}
	containerDir := filepath.Join("/var/lib", serviceName, "identity")
	if info, err := os.Stat(containerDir); err == nil && info.IsDir() {
		return containerDir
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, serviceName, "identity")
	}
	return filepath.Join(os.TempDir(), serviceName, "identity")
}

func loadIdentity(certPath, keyPath, dir string) (*Identity, error) {
	certPEM, err := os.ReadFile(certPath) //nolint:gosec // G304: path is within configured identity dir
	if err != nil {
		return nil, fmt.Errorf("read client cert: %w", err)
	}
	keyPEM, err := os.ReadFile(keyPath) //nolint:gosec // G304: path is within configured identity dir
	if err != nil {
		return nil, fmt.Errorf("read client key: %w", err)
	}
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse client keypair: %w", err)
	}
	leaf, err := x509.ParseCertificate(tlsCert.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("parse leaf certificate: %w", err)
	}
	tlsCert.Leaf = leaf

	return &Identity{
		Cert:        tlsCert,
		CertPEM:     string(certPEM),
		Fingerprint: spkiFingerprint(leaf),
		Dir:         dir,
		Created:     false,
	}, nil
}

func generateIdentity(certPath, keyPath, dir, serviceName string) (*Identity, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate P-256 key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), serialBits))
	if err != nil {
		return nil, fmt.Errorf("generate serial: %w", err)
	}

	host, _ := os.Hostname()
	cn := serviceName
	if cn == "" {
		cn = host
	}
	if cn == "" {
		cn = "mcp-client"
	}

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   cn,
			Organization: []string{"mcp-server"},
		},
		NotBefore:             now.Add(-certSkew),
		NotAfter:              now.Add(certLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("self-sign certificate: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal private key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return nil, fmt.Errorf("write client key: %w", err)
	}
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return nil, fmt.Errorf("write client cert: %w", err)
	}

	id, err := loadIdentity(certPath, keyPath, dir)
	if err != nil {
		return nil, err
	}
	id.Created = true
	return id, nil
}

func spkiFingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return "sha256:" + hex.EncodeToString(sum[:])
}
