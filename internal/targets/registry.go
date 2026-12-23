/*
Copyright © 2026 Leslie Standifer
*/

// Package targets resolves which downstream targets go-mcp-template can reach and
// how to authenticate to each.
//
// Targets come from one of two sources:
//   - a standalone JSON config file (--config / GO_MCP_TEMPLATE_CONFIG), with each
//     password inline or referenced via password_env;
//   - the shared inventory API (--inventory-server / INVENTORY_API_SERVER),
//     which lists managed assets and releases credentials on demand.
//
// Passwords released by the inventory are cached in memory per caller key for
// five minutes. On client.ErrUnauthorized the cached secret is dropped and
// re-read once to pick up credential rotations transparently.
package targets

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lstandifer/go-mcp-template/internal/client"
	"github.com/lstandifer/go-mcp-template/internal/inventory"
)

// Entry is a target this server can reach, without its password.
type Entry struct {
	Name   string `json:"name"`
	Host   string `json:"host,omitempty"`
	Region string `json:"region,omitempty"`
	Group  string `json:"group,omitempty"`

	// Asset metadata from the inventory. Empty for config-file targets.
	Serial string `json:"serial,omitempty"`
	Rack   string `json:"rack,omitempty"`
	RU     string `json:"ru,omitempty"`
}

// Registry resolves target names to open client sessions.
type Registry interface {
	// List returns every target this server can reach. key is the caller's
	// inventory api key over http, or empty over stdio / static token.
	List(ctx context.Context, key string) ([]Entry, error)

	// Open opens a client session with one target.
	Open(ctx context.Context, name, key string) (*client.Session, error)

	// Source describes where the target list comes from.
	Source() string
}

// ---- config file ----

// FileTarget is one target entry in the standalone JSON config file.
type FileTarget struct {
	Name     string `json:"name"`
	Host     string `json:"host,omitempty"`
	Region   string `json:"region,omitempty"`
	Group    string `json:"group,omitempty"`
	Username string `json:"username"`

	// Password is the password itself. PasswordEnv names an environment
	// variable to read it from instead, keeping secrets out of the file.
	Password    string `json:"password,omitempty"`
	PasswordEnv string `json:"password_env,omitempty"`

	SkipVerify bool   `json:"skip_verify,omitempty"`
	LegacyTLS  bool   `json:"legacy_tls,omitempty"`
	CACertFile string `json:"ca_cert_file,omitempty"`
}

// File is a Registry backed by a standalone JSON config file.
type File struct {
	targets []client.Target
	entries []Entry
}

// LoadFile reads a config file of the form {"targets": [FileTarget...]}.
func LoadFile(path string) (*File, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: explicit config file path from CLI/env
	if err != nil {
		return nil, fmt.Errorf("read target config: %w", err)
	}

	var cfg struct {
		Targets []FileTarget `json:"targets"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(cfg.Targets) == 0 {
		return nil, fmt.Errorf("%s lists no targets", path)
	}

	f := &File{}
	seen := map[string]bool{}
	for _, t := range cfg.Targets {
		if t.Name == "" || t.Username == "" {
			return nil, fmt.Errorf("%s: every target needs a name and a username", path)
		}
		if seen[strings.ToLower(t.Name)] {
			return nil, fmt.Errorf("%s: %s is listed twice", path, t.Name)
		}
		seen[strings.ToLower(t.Name)] = true

		password := t.Password
		if t.PasswordEnv != "" {
			password = os.Getenv(t.PasswordEnv)
			if password == "" {
				return nil, fmt.Errorf("%s: %s reads its password from %s, which is not set", path, t.Name, t.PasswordEnv)
			}
		}
		if password == "" {
			return nil, fmt.Errorf("%s: %s has no password or password_env", path, t.Name)
		}

		var ca string
		if t.CACertFile != "" {
			pemBytes, err := os.ReadFile(t.CACertFile) //nolint:gosec // G304: explicit CA path from config file
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, t.Name, err)
			}
			ca = string(pemBytes)
		}

		f.targets = append(f.targets, client.Target{
			Name:       t.Name,
			Host:       t.Host,
			Username:   t.Username,
			Password:   password,
			SkipVerify: t.SkipVerify,
			LegacyTLS:  t.LegacyTLS,
			CACertPEM:  ca,
		})
		f.entries = append(f.entries, Entry{
			Name:   t.Name,
			Host:   t.Host,
			Region: t.Region,
			Group:  t.Group,
		})
	}
	return f, nil
}

// Source reports that targets came from a config file.
func (f *File) Source() string { return "config file" }

// List returns all targets declared in the file.
func (f *File) List(context.Context, string) ([]Entry, error) {
	return slices.Clone(f.entries), nil
}

// Open opens a client session with the named target.
func (f *File) Open(ctx context.Context, name, _ string) (*client.Session, error) {
	for _, t := range f.targets {
		if strings.EqualFold(t.Name, name) {
			return client.Open(ctx, t)
		}
	}
	return nil, fmt.Errorf("%s is not in the target config", name)
}

// ---- inventory ----

const (
	secretTTL = 5 * time.Minute
	listTTL   = 30 * time.Second
)

// Inventory is a Registry backed by the shared inventory API.
type Inventory struct {
	api *inventory.Client

	mu      sync.Mutex
	secrets map[string]cachedSecret
	lists   map[string]cachedList
	now     func() time.Time
}

type cachedList struct {
	assets  []inventory.Asset
	expires time.Time
}

type cachedSecret struct {
	secret  inventory.Secret
	expires time.Time
}

// NewInventory reads targets and credentials from the inventory api.
func NewInventory(api *inventory.Client) *Inventory {
	return &Inventory{
		api:     api,
		secrets: map[string]cachedSecret{},
		lists:   map[string]cachedList{},
		now:     time.Now,
	}
}

// Source reports the inventory API base URL.
func (i *Inventory) Source() string { return "inventory at " + i.api.BaseURL }

// List returns the managed assets from the inventory.
func (i *Inventory) List(ctx context.Context, key string) ([]Entry, error) {
	assets, err := i.assets(ctx, key)
	if err != nil {
		return nil, err
	}

	out := make([]Entry, 0, len(assets))
	for _, a := range assets {
		out = append(out, Entry{
			Name:   a.Name,
			Host:   a.Host,
			Region: a.Region,
			Group:  a.Group,
			Serial: a.Serial,
			Rack:   a.Rack,
			RU:     string(a.ULocation),
		})
	}
	return out, nil
}

// Open resolves the target from the inventory, fetches its credential, and
// opens a client session. If the target refuses the cached credential, it
// re-reads the secret once to pick up a rotation.
func (i *Inventory) Open(ctx context.Context, name, key string) (*client.Session, error) {
	assets, err := i.assets(ctx, key)
	if err != nil {
		return nil, err
	}

	idx := slices.IndexFunc(assets, func(a inventory.Asset) bool { return strings.EqualFold(a.Name, name) })
	if idx < 0 {
		return nil, fmt.Errorf("%s is not a managed target in the inventory", name)
	}
	asset := assets[idx]
	if asset.CredentialID == "" {
		return nil, fmt.Errorf("%s has no credential assigned in the inventory", asset.Name)
	}

	open := func(fresh bool) (*client.Session, error) {
		secret, err := i.secret(ctx, asset.CredentialID, key, fresh)
		if err != nil {
			return nil, err
		}
		return client.Open(ctx, client.Target{
			Name:       asset.Name,
			Host:       asset.Host,
			Username:   secret.Username,
			Password:   secret.Password,
			SkipVerify: secret.SkipVerify || asset.CACertBase64 == "",
			CACertPEM:  asset.CACertBase64,
		})
	}

	session, err := open(false)
	if errors.Is(err, client.ErrUnauthorized) {
		session, err = open(true)
	}
	return session, err
}

func (i *Inventory) assets(ctx context.Context, key string) ([]inventory.Asset, error) {
	cacheKey := keyHash(key)

	i.mu.Lock()
	cached, ok := i.lists[cacheKey]
	i.mu.Unlock()
	if ok && i.now().Before(cached.expires) {
		return cached.assets, nil
	}

	assets, err := i.api.Assets(ctx, key)
	if err != nil {
		return nil, err
	}

	i.mu.Lock()
	i.lists[cacheKey] = cachedList{assets: assets, expires: i.now().Add(listTTL)}
	i.mu.Unlock()
	return assets, nil
}

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("%x", sum[:8])
}

func (i *Inventory) secret(ctx context.Context, id, key string, fresh bool) (inventory.Secret, error) {
	cacheKey := keyHash(key) + "/" + id

	i.mu.Lock()
	cached, ok := i.secrets[cacheKey]
	i.mu.Unlock()
	if ok && !fresh && i.now().Before(cached.expires) {
		return cached.secret, nil
	}

	secret, err := i.api.Secret(ctx, id, key)
	if err != nil {
		return inventory.Secret{}, err
	}

	i.mu.Lock()
	i.secrets[cacheKey] = cachedSecret{secret: secret, expires: i.now().Add(secretTTL)}
	i.mu.Unlock()
	return secret, nil
}
