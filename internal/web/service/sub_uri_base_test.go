package service

import (
	"os"
	"path/filepath"
	"testing"
)

// BuildSubURIBase is the single source of truth for the scheme://host[:port]
// prefix shown both on the panel's Client Information page and on the
// subscription page. The cases pin scheme selection (sub TLS cert/key),
// Sub Domain preference, standard-port omission, and IPv6 bracketing.
func TestBuildSubURIBase(t *testing.T) {
	setupConflictDB(t)
	s := &SettingService{}

	set := func(subDomain, port, cert, key string) {
		if err := s.saveSetting("subDomain", subDomain); err != nil {
			t.Fatalf("set subDomain: %v", err)
		}
		if err := s.saveSetting("subPort", port); err != nil {
			t.Fatalf("set subPort: %v", err)
		}
		if err := s.saveSetting("subCertFile", cert); err != nil {
			t.Fatalf("set subCertFile: %v", err)
		}
		if err := s.saveSetting("subKeyFile", key); err != nil {
			t.Fatalf("set subKeyFile: %v", err)
		}
	}

	cases := []struct {
		name            string
		subDomain, port string
		cert, key       string
		host            string
		want            string
	}{
		{"no domain, plain, non-standard port", "", "2096", "", "", "panel.example.com", "http://panel.example.com:2096"},
		{"host carries a port — stripped, sub port applied", "", "2096", "", "", "panel.example.com:9999", "http://panel.example.com:2096"},
		{"sub domain preferred over host", "sub.cdn.com", "2096", "", "", "panel.example.com", "http://sub.cdn.com:2096"},
		{"tls + 443 omits the port", "sub.cdn.com", "443", "/c.crt", "/k.key", "panel.example.com", "https://sub.cdn.com"},
		{"plain + 80 omits the port", "", "80", "", "", "x.com", "http://x.com"},
		{"tls on a non-standard port keeps it", "", "2096", "/c.crt", "/k.key", "x.com", "https://x.com:2096"},
		{"ipv6 host is bracketed", "", "2096", "", "", "::1", "http://[::1]:2096"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			set(c.subDomain, c.port, c.cert, c.key)
			if got := s.BuildSubURIBase(c.host); got != c.want {
				t.Fatalf("BuildSubURIBase(%q) = %q, want %q", c.host, got, c.want)
			}
		})
	}
}

// The JSON and Clash links follow the raw subscription's reverse proxy until they get URIs of
// their own, on the panel's client page as on the subscription page.
func TestPanelLinksFollowTheSubscriptionProxy(t *testing.T) {
	setupConflictDB(t)
	s := &SettingService{}
	// GetDefaultSettings reads the core's config for what it reports about its logs.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "config.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XUI_BIN_FOLDER", bin)

	set := func(key, value string) {
		t.Helper()
		if err := s.saveSetting(key, value); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	for key, value := range map[string]string{
		"subEnable": "true", "subJsonEnable": "true", "subClashEnable": "true",
		"subPort": "2096", "subPath": "/s/", "subJsonPath": "/j/", "subClashPath": "/c/",
	} {
		set(key, value)
	}

	const raw = "http://panel.example.com:2096"
	cases := []struct {
		name, subURI, jsonURI, clashURI string
		wantSub, wantJSON, wantClash    string
	}{
		{
			name: "behind a proxy", subURI: "https://proxy.example.com/s/",
			wantSub: "https://proxy.example.com/s/", wantJSON: "https://proxy.example.com/j/", wantClash: "https://proxy.example.com/c/",
		},
		{
			name: "proxy on its own port", subURI: "https://proxy.example.com:8443/deep/s/",
			wantSub: "https://proxy.example.com:8443/deep/s/", wantJSON: "https://proxy.example.com:8443/j/", wantClash: "https://proxy.example.com:8443/c/",
		},
		{
			name: "own URIs win", subURI: "https://proxy.example.com/s/",
			jsonURI: "https://json.example.com/j/", clashURI: "https://clash.example.com/c/",
			wantSub: "https://proxy.example.com/s/", wantJSON: "https://json.example.com/j/", wantClash: "https://clash.example.com/c/",
		},
		{name: "no proxy", wantSub: raw + "/s/", wantJSON: raw + "/j/", wantClash: raw + "/c/"},
		{
			name: "a URI without a scheme names no proxy", subURI: "proxy.example.com/s/",
			wantSub: "proxy.example.com/s/", wantJSON: raw + "/j/", wantClash: raw + "/c/",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			set("subURI", c.subURI)
			set("subJsonURI", c.jsonURI)
			set("subClashURI", c.clashURI)

			defaults, err := s.GetDefaultSettings("panel.example.com")
			if err != nil {
				t.Fatalf("GetDefaultSettings: %v", err)
			}
			got := defaults.(map[string]any)
			for key, want := range map[string]string{"subURI": c.wantSub, "subJsonURI": c.wantJSON, "subClashURI": c.wantClash} {
				if got[key] != want {
					t.Errorf("%s = %v, want %q", key, got[key], want)
				}
			}
		})
	}
}
