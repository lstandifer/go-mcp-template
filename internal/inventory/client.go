/*
Copyright © 2026 Leslie Standifer
*/

// Package inventory is the client for the shared inventory API: listing managed
// assets, releasing credentials (with credentials:use permission), verifying
// caller bearer tokens, and optional mTLS client-certificate auto-enrollment.
//
// Every call is made with an inventory api key — the caller's over http, the
// process's own over stdio, or mTLS client certificate authentication — so the
// inventory decides what each caller may read.
package inventory

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultAssetPath is the inventory endpoint queried by Assets when no custom
// path is given. Replace with your asset type's endpoint (e.g. "/inventory/brocade").
const DefaultAssetPath = "/inventory/targets"

// Client calls the inventory api at BaseURL.
type Client struct {
	// BaseURL is the api root, ending in /api.
	BaseURL string

	// AssetPath is the inventory endpoint for listing managed assets.
	// Defaults to DefaultAssetPath.
	AssetPath string

	// key is the process's own api key (INVENTORY_BEARER_TOKEN), used over
	// stdio and for http callers that presented the server's static token.
	// Callers that presented their own inventory api key use theirs instead.
	key string

	http *http.Client

	mtls *enrollState
}

// New returns a client for server, which may be a bare host, a URL with a
// path prefix, or the api root itself.
func New(server, key string, skipTLSVerify bool) (*Client, error) {
	return NewWithPort(server, 0, key, skipTLSVerify)
}

// NewWithPort is New with the api's port given separately (INVENTORY_API_PORT).
// A port of 0, or a server that already names one, leaves the port as it is.
func NewWithPort(server string, port int, key string, skipTLSVerify bool) (*Client, error) {
	base, err := NormalizeWithPort(server, port)
	if err != nil {
		return nil, err
	}

	hc := &http.Client{Timeout: 30 * time.Second}
	if skipTLSVerify {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		//nolint:gosec // G402: opted into for an api behind a self-signed certificate.
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		hc.Transport = transport
	}

	return &Client{BaseURL: base, AssetPath: DefaultAssetPath, key: key, http: hc}, nil
}

// Asset is a managed target as the inventory records it. Extend this struct
// with fields specific to your inventory asset type.
type Asset struct {
	Name         string `json:"name"`
	Serial       string `json:"serial"`
	Host         string `json:"ip_or_fqdn"`
	Region       string `json:"region"`
	Group        string `json:"group"`
	Rack         string `json:"rack"`
	ULocation    Text   `json:"u_location"`
	CredentialID string `json:"credential_id"`
	CACertBase64 string `json:"ca_cert_base64"`
}

// Text is a field the inventory may hold as a string or a number, such as a
// rack unit: 39, or "3-10".
type Text string

// UnmarshalJSON accepts either a JSON string or a JSON number.
func (t *Text) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*t = Text(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*t = Text(n.String())
	return nil
}

// Assets lists the active managed assets from AssetPath.
func (c *Client) Assets(ctx context.Context, key string) ([]Asset, error) {
	endpoint := c.AssetPath
	if endpoint == "" {
		endpoint = DefaultAssetPath
	}
	var r struct {
		Msg struct {
			Array []Asset `json:"array"`
		} `json:"msg"`
	}
	if err := c.get(ctx, endpoint, nil, key, &r); err != nil {
		return nil, err
	}
	return r.Msg.Array, nil
}

// Secret is a credential's username and password.
type Secret struct {
	Name       string `json:"name"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	SkipVerify bool   `json:"skip_verify"`
}

// Secret reads a credential's password. The api only answers an api key whose
// owner holds credentials:use, and records every read.
func (c *Client) Secret(ctx context.Context, credentialID, key string) (Secret, error) {
	var s Secret
	err := c.get(ctx, "/credentials/"+url.PathEscape(credentialID)+"/secret", nil, key, &s)
	return s, err
}

// Check reports whether the api accepts a key, for the http server's bearer
// check. It returns an error only when the api could not be asked.
func (c *Client) Check(ctx context.Context, key string) (bool, error) {
	status, _, err := c.send(ctx, c.BaseURL+"/auth/me", key)
	if err != nil {
		return false, err
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return false, nil
	case status >= 400:
		return false, fmt.Errorf("checking the key with the inventory: status %d", status)
	}
	return true, nil
}

func (c *Client) get(ctx context.Context, path string, params url.Values, key string, out any) error {
	target := c.BaseURL + path
	if len(params) > 0 {
		target += "?" + params.Encode()
	}

	status, body, err := c.send(ctx, target, key)
	if err != nil {
		return err
	}

	switch {
	case status == http.StatusUnauthorized:
		return fmt.Errorf("the inventory rejected the api key: %s", apiMessage(body))
	case status == http.StatusForbidden:
		c.inspectForbidden(body)
		return fmt.Errorf("the inventory refused %s: %s", path, apiMessage(body))
	case status >= 400:
		return fmt.Errorf("inventory %s: status %d: %s", path, status, apiMessage(body))
	}

	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("inventory %s: %w", path, err)
	}
	return nil
}

func (c *Client) send(ctx context.Context, target, key string) (int, []byte, error) {
	if key == "" {
		key = c.key
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("calling the inventory: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("reading the inventory's answer: %w", err)
	}
	return resp.StatusCode, body, nil
}

func apiMessage(body []byte) string {
	var r struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &r) == nil && r.Message != "" {
		return r.Message
	}
	return strings.TrimSpace(string(body))
}

// Normalize turns a configured server into an api root ending in /api:
//
//	inventory.example              -> https://inventory.example/api
//	https://apps.example/inventory -> https://apps.example/inventory/api
//	http://localhost:3000          -> http://localhost:3000/api
//	inventory-api-1                -> http://inventory-api-1/api
//
// A bare host without a dot, such as a docker service name, is reached over
// plain http.
func Normalize(server string) (string, error) {
	return NormalizeWithPort(server, 0)
}

// NormalizeWithPort is Normalize, then sets port on the result when it is
// above 0 and the server does not already name a port.
func NormalizeWithPort(server string, port int) (string, error) {
	server = strings.TrimSpace(server)
	if server == "" {
		return "", fmt.Errorf("inventory server is empty")
	}

	if !strings.Contains(server, "://") {
		host := server
		if i := strings.IndexByte(host, '/'); i != -1 {
			host = host[:i]
		}
		if h, _, ok := strings.Cut(host, ":"); ok {
			host = h
		}
		if host == "localhost" || host == "127.0.0.1" || !strings.Contains(host, ".") {
			server = "http://" + server
		} else {
			server = "https://" + server
		}
	}

	server = strings.TrimRight(server, "/")

	parsed, err := url.Parse(server)
	if err != nil {
		return "", fmt.Errorf("invalid inventory server %q: %w", server, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("invalid inventory server %q: scheme must be http or https", server)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("invalid inventory server %q: no host", server)
	}
	if port > 0 && parsed.Port() == "" {
		parsed.Host = net.JoinHostPort(parsed.Hostname(), strconv.Itoa(port))
	}
	if !strings.HasSuffix(parsed.Path, "/api") {
		parsed.Path += "/api"
	}
	return parsed.String(), nil
}
