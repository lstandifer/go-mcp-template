/*
Copyright © 2026 Leslie Standifer
*/

package inventory

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	enrollPath      = "/mcp-clients/enrollment"
	minPollInterval = 30 * time.Second
	maxPollInterval = 24 * time.Hour
	defaultPollWait = 60 * time.Second
)

// Options configures a Client, including optional mTLS auto-enrollment.
type Options struct {
	Server        string
	Port          int
	AssetPath     string
	Key           string
	SkipTLSVerify bool
	CAFile        string
	IdentityDir   string
	ServiceName   string
	Version       string
	MTLS          *bool
}

// EnrollmentStatus is the last state reported by inventory-api.
type EnrollmentStatus struct {
	Fingerprint      string `json:"fingerprint"`
	State            string `json:"state"`
	Since            string `json:"since,omitempty"`
	Reason           string `json:"reason,omitempty"`
	PollAfterSeconds int    `json:"poll_after_seconds"`
}

type enrollState struct {
	mu          sync.RWMutex
	identity    *Identity
	serviceName string
	version     string
	status      EnrollmentStatus
	wake        chan struct{}
}

// NewWithOptions creates a Client supporting bearer tokens and/or mTLS
// client-certificate auto-enrollment.
func NewWithOptions(opts Options) (*Client, error) {
	base, err := NormalizeWithPort(opts.Server, opts.Port)
	if err != nil {
		return nil, err
	}

	isHTTPS := strings.HasPrefix(base, "https://")
	useMTLS := false
	if opts.MTLS != nil {
		useMTLS = *opts.MTLS
	} else if isHTTPS && opts.Key == "" {
		useMTLS = true
	}

	if useMTLS && !isHTTPS {
		return nil, fmt.Errorf("inventory mTLS requires an https:// server URL (got %s); mutual TLS cannot run over plain http", base)
	}

	var id *Identity
	if useMTLS {
		id, err = LoadOrCreateIdentity(opts.IdentityDir, opts.ServiceName)
		if err != nil {
			return nil, fmt.Errorf("inventory mTLS identity: %w", err)
		}
	}

	tlsCfg, err := buildTLSConfig(id, opts.CAFile, opts.SkipTLSVerify)
	if err != nil {
		return nil, err
	}

	hc := &http.Client{Timeout: 30 * time.Second}
	if tlsCfg != nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = tlsCfg
		hc.Transport = transport
	}

	assetPath := opts.AssetPath
	if assetPath == "" {
		assetPath = DefaultAssetPath
	}

	c := &Client{
		BaseURL:   base,
		AssetPath: assetPath,
		key:       opts.Key,
		http:      hc,
	}
	if id != nil {
		c.mtls = &enrollState{
			identity:    id,
			serviceName: opts.ServiceName,
			version:     opts.Version,
			wake:        make(chan struct{}, 1),
		}
	}
	return c, nil
}

func buildTLSConfig(id *Identity, caFile string, skipVerify bool) (*tls.Config, error) {
	if id == nil && caFile == "" && !skipVerify {
		return nil, nil
	}

	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		//nolint:gosec // G402: opted into for an api behind a self-signed certificate.
		InsecureSkipVerify: skipVerify,
	}

	if caFile != "" {
		pemBytes, err := os.ReadFile(caFile) //nolint:gosec // G304: explicit CA bundle path from operator config
		if err != nil {
			return nil, fmt.Errorf("read inventory CA file %s: %w", caFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("parse inventory CA file %s: no certificates found", caFile)
		}
		cfg.RootCAs = pool
	}

	if id != nil {
		cert := id.Cert
		cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &cert, nil
		}
	}
	return cfg, nil
}

// UsingMTLS reports whether this client authenticates with an mTLS certificate.
func (c *Client) UsingMTLS() bool {
	return c != nil && c.mtls != nil
}

// Fingerprint returns this client's SPKI fingerprint when mTLS is active.
func (c *Client) Fingerprint() string {
	if !c.UsingMTLS() {
		return ""
	}
	return c.mtls.identity.Fingerprint
}

// Enroll registers this MCP server's certificate with inventory-api.
func (c *Client) Enroll(ctx context.Context) (EnrollmentStatus, error) {
	if !c.UsingMTLS() {
		return EnrollmentStatus{}, nil
	}
	host, _ := os.Hostname()
	payload, err := json.Marshal(map[string]string{
		"certificate_pem": c.mtls.identity.CertPEM,
		"fingerprint":     c.mtls.identity.Fingerprint,
		"service":         c.mtls.serviceName,
		"hostname":        host,
		"version":         c.mtls.version,
	})
	if err != nil {
		return EnrollmentStatus{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+enrollPath, bytes.NewReader(payload))
	if err != nil {
		return EnrollmentStatus{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return EnrollmentStatus{}, fmt.Errorf("enrolling with inventory: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return EnrollmentStatus{}, fmt.Errorf("reading enrollment response: %w", err)
	}

	var st EnrollmentStatus
	_ = json.Unmarshal(body, &st)
	if st.Fingerprint == "" {
		st.Fingerprint = c.mtls.identity.Fingerprint
	}

	if resp.StatusCode == http.StatusForbidden && st.State == "blacklisted" {
		c.setEnrollmentStatus(st)
		return st, nil
	}
	if resp.StatusCode >= 400 {
		return st, fmt.Errorf("inventory enrollment failed (status %d): %s", resp.StatusCode, apiMessage(body))
	}

	c.setEnrollmentStatus(st)
	return st, nil
}

// CheckEnrollment queries GET /mcp-clients/enrollment. If the server answers
// 404 (not_enrolled), it re-enrolls automatically.
func (c *Client) CheckEnrollment(ctx context.Context) (EnrollmentStatus, error) {
	if !c.UsingMTLS() {
		return EnrollmentStatus{}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+enrollPath, nil)
	if err != nil {
		return EnrollmentStatus{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return EnrollmentStatus{}, fmt.Errorf("checking enrollment with inventory: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return EnrollmentStatus{}, fmt.Errorf("reading enrollment state: %w", err)
	}

	if resp.StatusCode == http.StatusNotFound {
		return c.Enroll(ctx)
	}
	if resp.StatusCode >= 400 {
		return EnrollmentStatus{}, fmt.Errorf("checking inventory enrollment (status %d): %s", resp.StatusCode, apiMessage(body))
	}

	var st EnrollmentStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return EnrollmentStatus{}, fmt.Errorf("decoding enrollment state: %w", err)
	}
	c.setEnrollmentStatus(st)
	return st, nil
}

// StartEnrollment launches a background goroutine that enrolls immediately and
// polls until approved (or wakes up if a live call receives 403 not_approved /
// not_enrolled). It never exits the process over a server verdict.
func (c *Client) StartEnrollment(ctx context.Context) {
	if !c.UsingMTLS() {
		return
	}

	id := c.mtls.identity
	if id.Created {
		fmt.Fprintf(os.Stderr, "%s: generated mTLS identity %s in %s\n", c.mtls.serviceName, id.Fingerprint, id.Dir)
	} else {
		fmt.Fprintf(os.Stderr, "%s: loaded mTLS identity %s\n", c.mtls.serviceName, id.Fingerprint)
	}

	go func() {
		lastState := ""
		reEnroll := true

		for {
			var (
				st  EnrollmentStatus
				err error
			)
			if reEnroll {
				st, err = c.Enroll(ctx)
				if err == nil {
					reEnroll = false
				}
			} else {
				st, err = c.CheckEnrollment(ctx)
			}

			wait := defaultPollWait
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				fmt.Fprintf(os.Stderr, "%s: inventory mTLS enrollment error: %v (retrying in %s)\n", c.mtls.serviceName, err, wait)
			} else {
				if st.State != lastState {
					lastState = st.State
					switch st.State {
					case "approved":
						fmt.Fprintf(os.Stderr, "%s: inventory mTLS identity %s is approved\n", c.mtls.serviceName, id.Fingerprint)
					case "pending":
						fmt.Fprintf(os.Stderr, "%s: inventory mTLS identity %s is pending approval in Inventory Admin > MCP Clients\n", c.mtls.serviceName, id.Fingerprint)
					case "denied":
						fmt.Fprintf(os.Stderr, "%s: inventory mTLS identity %s was denied (%s)\n", c.mtls.serviceName, id.Fingerprint, st.Reason)
					case "blacklisted":
						fmt.Fprintf(os.Stderr, "%s: inventory mTLS identity %s is blacklisted (%s)\n", c.mtls.serviceName, id.Fingerprint, st.Reason)
					}
				}
				if st.State == "approved" {
					select {
					case <-ctx.Done():
						return
					case <-c.mtls.wake:
						reEnroll = true
						continue
					}
				}
				wait = clampPollInterval(st.PollAfterSeconds)
			}

			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-c.mtls.wake:
				timer.Stop()
				reEnroll = true
			case <-timer.C:
			}
		}
	}()
}

func (c *Client) setEnrollmentStatus(st EnrollmentStatus) {
	if !c.UsingMTLS() {
		return
	}
	c.mtls.mu.Lock()
	c.mtls.status = st
	c.mtls.mu.Unlock()
}

func (c *Client) triggerReenroll() {
	if !c.UsingMTLS() {
		return
	}
	select {
	case c.mtls.wake <- struct{}{}:
	default:
	}
}

func (c *Client) inspectForbidden(body []byte) {
	if !c.UsingMTLS() {
		return
	}
	var errResp struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &errResp) == nil && (errResp.Error == "not_enrolled" || errResp.Error == "not_approved") {
		c.triggerReenroll()
	}
}

func clampPollInterval(seconds int) time.Duration {
	if seconds <= 0 {
		return defaultPollWait
	}
	d := time.Duration(seconds) * time.Second
	if d < minPollInterval {
		return minPollInterval
	}
	if d > maxPollInterval {
		return maxPollInterval
	}
	return d
}
