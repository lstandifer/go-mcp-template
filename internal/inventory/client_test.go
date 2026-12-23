/*
Copyright © 2026 Leslie Standifer
*/

package inventory

import "testing"

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"inventory.example":              "https://inventory.example/api",
		"https://apps.example/inventory": "https://apps.example/inventory/api",
		"http://api:3000":                "http://api:3000/api",
		"localhost:3000":                 "http://localhost:3000/api",
		"https://inventory.example/api/": "https://inventory.example/api",
		"inventory-api-1":                "http://inventory-api-1/api",
	} {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}

	for _, bad := range []string{"", "ftp://x", "https://"} {
		if _, err := Normalize(bad); err == nil {
			t.Errorf("Normalize(%q) succeeded", bad)
		}
	}
}

func TestNormalizeWithPort(t *testing.T) {
	for _, c := range []struct {
		server string
		port   int
		want   string
	}{
		{"https://apps.example/inventory/api", 3000, "https://apps.example:3000/inventory/api"},
		{"http://inventory-api-1", 3000, "http://inventory-api-1:3000/api"},
		{"inventory-api-1", 3000, "http://inventory-api-1:3000/api"},
		{"inventory.example", 3000, "https://inventory.example:3000/api"},
		{"https://inventory.example:8443/api", 3000, "https://inventory.example:8443/api"},
		{"https://inventory.example/api", 0, "https://inventory.example/api"},
	} {
		got, err := NormalizeWithPort(c.server, c.port)
		if err != nil || got != c.want {
			t.Errorf("NormalizeWithPort(%q, %d) = %q, %v; want %q", c.server, c.port, got, err, c.want)
		}
	}
}
