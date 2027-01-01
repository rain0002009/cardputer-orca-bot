package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultPathFollowsCP0Spec(t *testing.T) {
	p, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath error: %v", err)
	}
	wantSuffix := filepath.Join(".config", "cardputer-orca-bot", "config.json")
	if !strings.HasSuffix(p, wantSuffix) {
		t.Fatalf("DefaultPath = %q, want suffix %q", p, wantSuffix)
	}
}

func TestLoadMissingReturnsDefault(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatalf("Load missing failed: %v", err)
	}
	def := Default()
	if cfg != def {
		t.Fatalf("got %+v, want %+v", cfg, def)
	}
}

func TestSaveAndLoadRoundTripAndNormalize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.json")

	in := Config{
		OrcaBin:            "/usr/local/bin/orca",
		DefaultEnvironment: "easepi-ubuntu2",
		FontPath:           "/usr/share/fonts/noto/NotoSansCJK.ttc",
		FontSize:           8,   // clamped to 12
		WaitTimeoutSec:     999, // clamped to 600
		MessageLimit:       2,   // clamped to 5
		PreviewScale:       9,   // clamped to 6
		FBDevice:           "/dev/fb_lcd",
		InputMode:          "invalid", // reset to auto
	}

	if err := Save(path, in); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if out.OrcaBin != "/usr/local/bin/orca" {
		t.Errorf("OrcaBin = %q", out.OrcaBin)
	}
	if out.OrcaReleaseBaseURL != DefaultReleaseBaseURL {
		t.Errorf("OrcaReleaseBaseURL = %q, want %q", out.OrcaReleaseBaseURL, DefaultReleaseBaseURL)
	}
	if out.DefaultEnvironment != "easepi-ubuntu2" {
		t.Errorf("DefaultEnvironment = %q", out.DefaultEnvironment)
	}
	if out.FontSize != 12 {
		t.Errorf("FontSize = %d, want 12", out.FontSize)
	}
	if out.WaitTimeoutSec != 600 {
		t.Errorf("WaitTimeoutSec = %d, want 600", out.WaitTimeoutSec)
	}
	if out.MessageLimit != 5 {
		t.Errorf("MessageLimit = %d, want 5", out.MessageLimit)
	}
	if out.PreviewScale != 6 {
		t.Errorf("PreviewScale = %d, want 6", out.PreviewScale)
	}
	if out.InputMode != "auto" {
		t.Errorf("InputMode = %q, want auto", out.InputMode)
	}
}

func TestLoadInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for invalid json")
	}
}

func TestReleaseBaseURLNormalizationAndRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty uses default", in: "", want: DefaultReleaseBaseURL},
		{name: "whitespace uses default", in: "   \t  ", want: DefaultReleaseBaseURL},
		{name: "trims spaces and trailing slashes", in: "  https://mirror.example.com/orca/releases///  ", want: "https://mirror.example.com/orca/releases"},
		{name: "allows http mirror", in: "http://192.168.1.5:8080/orca/", want: "http://192.168.1.5:8080/orca"},
		{name: "rejects ftp scheme", in: "ftp://mirror.example.com/orca", want: DefaultReleaseBaseURL},
		{name: "rejects file scheme", in: "file:///tmp/orca", want: DefaultReleaseBaseURL},
		{name: "rejects missing host", in: "https:///", want: DefaultReleaseBaseURL},
		{name: "rejects plain string", in: "not-a-url", want: DefaultReleaseBaseURL},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeReleaseBaseURL(tc.in); got != tc.want {
				t.Fatalf("NormalizeReleaseBaseURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := Default()
	cfg.OrcaReleaseBaseURL = "  https://lan.mirror.local/orca/  "
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.OrcaReleaseBaseURL != "https://lan.mirror.local/orca" {
		t.Fatalf("loaded OrcaReleaseBaseURL = %q, want trimmed mirror URL", loaded.OrcaReleaseBaseURL)
	}
}

func TestLegacyConfigCompatibility(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.json")
	legacyJSON := `{"orca_bin":"orca","default_environment":"remote-box","font_size":14}`
	if err := os.WriteFile(path, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load legacy config failed: %v", err)
	}
	if loaded.OrcaBin != "orca" {
		t.Fatalf("legacy OrcaBin = %q, want %q", loaded.OrcaBin, "orca")
	}
	if loaded.OrcaReleaseBaseURL != DefaultReleaseBaseURL {
		t.Fatalf("legacy OrcaReleaseBaseURL = %q, want default %q", loaded.OrcaReleaseBaseURL, DefaultReleaseBaseURL)
	}

	// Clearing OrcaBin to auto-detect persists as empty string after Save/Load.
	loaded.OrcaBin = "   "
	if err := Save(path, loaded); err != nil {
		t.Fatalf("Save cleared OrcaBin failed: %v", err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load reloaded config failed: %v", err)
	}
	if reloaded.OrcaBin != "" {
		t.Fatalf("reloaded OrcaBin = %q, want empty auto-detect", reloaded.OrcaBin)
	}
}

func TestHTTPProxyDefaults(t *testing.T) {
	def := Default()
	if def.HTTPProxyEnabled {
		t.Fatalf("Default().HTTPProxyEnabled = true, want false")
	}
	if def.HTTPProxy != "" {
		t.Fatalf("Default().HTTPProxy = %q, want empty", def.HTTPProxy)
	}
}

func TestNormalizeHTTPProxy(t *testing.T) {
	validCases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: "  \t\r\n  ", want: ""},
		{name: "bare host:port", in: "192.168.1.2:7890", want: "http://192.168.1.2:7890"},
		{name: "bare host:port with surrounding spaces", in: "  proxy.local:8080  ", want: "http://proxy.local:8080"},
		{name: "bare ipv6 host:port", in: "[::1]:7890", want: "http://[::1]:7890"},
		{name: "bare user:pass@host:port", in: "alice:secret@192.168.1.2:7890", want: "http://alice:secret@192.168.1.2:7890"},
		{name: "bare user@host:port", in: "alice@192.168.1.2:7890", want: "http://alice@192.168.1.2:7890"},
		{name: "explicit http", in: "http://127.0.0.1:7890", want: "http://127.0.0.1:7890"},
		{name: "explicit https", in: "https://proxy.example.com:8443", want: "https://proxy.example.com:8443"},
		{name: "uppercase scheme and trailing slash", in: "HTTPS://proxy.example.com:8443/", want: "https://proxy.example.com:8443"},
		{name: "https with credentials", in: "https://alice:s3cr3t@proxy.example.com:8443", want: "https://alice:s3cr3t@proxy.example.com:8443"},
		{name: "http without explicit port", in: "http://proxy.example.com", want: "http://proxy.example.com"},
		{name: "https ipv6 without port", in: "https://[2001:db8::1]", want: "https://[2001:db8::1]"},
	}

	for _, tc := range validCases {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			got, err := NormalizeHTTPProxy(tc.in)
			if err != nil {
				t.Fatalf("NormalizeHTTPProxy(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeHTTPProxy(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	invalidCases := []struct {
		name       string
		in         string
		mustNotSee string
	}{
		{name: "socks5 scheme", in: "socks5://127.0.0.1:1080"},
		{name: "socks5h with secret", in: "socks5h://alice:topsecret123@127.0.0.1:1080", mustNotSee: "topsecret123"},
		{name: "ftp scheme", in: "ftp://proxy.example.com:21"},
		{name: "empty host with http", in: "http://"},
		{name: "empty host with slash", in: "https:///"},
		{name: "empty host with port", in: "http://:7890"},
		{name: "bare colon port", in: ":7890"},
		{name: "userinfo empty host", in: "http://alice:topsecret123@", mustNotSee: "topsecret123"},
		{name: "userinfo empty host with port", in: "http://alice:topsecret123@:7890", mustNotSee: "topsecret123"},
		{name: "internal space", in: "http://127.0.0.1 :7890"},
		{name: "internal space with secret", in: "http://alice:topsecret123@127.0.0.1 :7890", mustNotSee: "topsecret123"},
		{name: "control char", in: "http://127.0.0.1:7890\nfoo"},
		{name: "non-numeric port", in: "http://127.0.0.1:abc"},
		{name: "empty trailing colon port", in: "http://127.0.0.1:"},
		{name: "port zero", in: "http://127.0.0.1:0"},
		{name: "port too high", in: "127.0.0.1:65536"},
		{name: "missing scheme before colon slash slash", in: "://127.0.0.1:7890"},
		{name: "non-root path", in: "http://127.0.0.1:7890/proxy"},
		{name: "query string", in: "http://127.0.0.1:7890?a=1"},
		{name: "fragment", in: "http://127.0.0.1:7890#frag"},
		{name: "malformed ipv6 host", in: "http://[not-an-ip]:7890"},
		{name: "colon scheme without slashes", in: "socks5:127.0.0.1:1080"},
	}

	for _, tc := range invalidCases {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			got, err := NormalizeHTTPProxy(tc.in)
			if err == nil {
				t.Fatalf("NormalizeHTTPProxy(%q) = %q, want error", tc.in, got)
			}
			if tc.mustNotSee != "" && strings.Contains(err.Error(), tc.mustNotSee) {
				t.Fatalf("NormalizeHTTPProxy(%q) error leaked password: %v", tc.in, err)
			}
		})
	}
}

func TestMaskProxyURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace", in: "   ", want: ""},
		{name: "http without creds", in: "http://127.0.0.1:7890", want: "http://127.0.0.1:7890"},
		{name: "bare without creds", in: "192.168.1.2:7890", want: "192.168.1.2:7890"},
		{name: "http with user and password", in: "http://alice:s3cr3t@127.0.0.1:7890", want: "http://alice:***@127.0.0.1:7890"},
		{name: "https with user and password", in: "https://bob:p@ss!@proxy.example.com:8443", want: "https://bob:***@proxy.example.com:8443"},
		{name: "username only", in: "http://alice@127.0.0.1:7890", want: "http://alice@127.0.0.1:7890"},
		{name: "empty password", in: "http://alice:@127.0.0.1:7890", want: "http://alice:***@127.0.0.1:7890"},
		{name: "empty username with password", in: "http://:secret@127.0.0.1:7890", want: "http://:***@127.0.0.1:7890"},
		{name: "bare with credentials", in: "alice:secret@192.168.1.2:7890", want: "alice:***@192.168.1.2:7890"},
		{name: "unsupported scheme with credentials", in: "socks5://alice:secret@127.0.0.1:1080", want: "socks5://alice:***@127.0.0.1:1080"},
		{name: "unparseable bad port with credentials", in: "http://alice:secret@127.0.0.1:badport", want: "http://alice:***@127.0.0.1:badport"},
		{name: "unparseable space with credentials", in: "http://alice:secret@bad host:7890", want: "http://alice:***@bad host:7890"},
		{name: "non-userinfo at-sign in query preserved", in: "http://proxy:8080/p?e=a@b", want: "http://proxy:8080/p?e=a@b"},
		{name: "non-userinfo at-sign in path preserved", in: "http://proxy:8080/user@host", want: "http://proxy:8080/user@host"},
		{name: "non-userinfo at-sign in fragment preserved", in: "http://proxy:8080#a@b", want: "http://proxy:8080#a@b"},
		{name: "userinfo masked while query at-sign preserved", in: "http://alice:secret@proxy:8080/p?e=a@b", want: "http://alice:***@proxy:8080/p?e=a@b"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MaskProxyURL(tc.in); got != tc.want {
				t.Fatalf("MaskProxyURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestConfigNormalizeHTTPProxyAndRoundTrip(t *testing.T) {
	t.Run("empty proxy forces enabled false", func(t *testing.T) {
		cfg := Default()
		cfg.HTTPProxyEnabled = true
		cfg.HTTPProxy = "   "
		cfg.Normalize()
		if cfg.HTTPProxyEnabled {
			t.Fatalf("HTTPProxyEnabled = true, want false when HTTPProxy is empty")
		}
		if cfg.HTTPProxy != "" {
			t.Fatalf("HTTPProxy = %q, want empty", cfg.HTTPProxy)
		}
	})

	t.Run("valid bare proxy normalizes in place", func(t *testing.T) {
		cfg := Default()
		cfg.HTTPProxyEnabled = true
		cfg.HTTPProxy = "  192.168.1.2:7890  "
		cfg.Normalize()
		if !cfg.HTTPProxyEnabled {
			t.Fatalf("HTTPProxyEnabled = false, want true")
		}
		if cfg.HTTPProxy != "http://192.168.1.2:7890" {
			t.Fatalf("HTTPProxy = %q, want http://192.168.1.2:7890", cfg.HTTPProxy)
		}
	})

	t.Run("invalid non-empty proxy while enabled is preserved raw", func(t *testing.T) {
		cfg := Default()
		cfg.HTTPProxyEnabled = true
		cfg.HTTPProxy = "  socks5://127.0.0.1:1080  "
		cfg.Normalize()
		if !cfg.HTTPProxyEnabled {
			t.Fatalf("HTTPProxyEnabled = false, want true so runtime fails explicitly")
		}
		if cfg.HTTPProxy != "socks5://127.0.0.1:1080" {
			t.Fatalf("HTTPProxy = %q, want preserved trimmed raw value", cfg.HTTPProxy)
		}
	})

	t.Run("JSON save and load round-trip", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.json")

		in := Default()
		in.HTTPProxyEnabled = true
		in.HTTPProxy = "alice:pw123@192.168.1.50:7890"
		if err := Save(path, in); err != nil {
			t.Fatalf("Save failed: %v", err)
		}

		out, err := Load(path)
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		if !out.HTTPProxyEnabled {
			t.Fatalf("loaded HTTPProxyEnabled = false, want true")
		}
		if out.HTTPProxy != "http://alice:pw123@192.168.1.50:7890" {
			t.Fatalf("loaded HTTPProxy = %q, want normalized URL", out.HTTPProxy)
		}

		// Hand-edited config with invalid enabled proxy loads without silently clearing.
		rawInvalid := `{"http_proxy_enabled": true, "http_proxy": "socks5://bad:pass@127.0.0.1:1080"}`
		if err := os.WriteFile(path, []byte(rawInvalid), 0o600); err != nil {
			t.Fatal(err)
		}
		loadedInvalid, err := Load(path)
		if err != nil {
			t.Fatalf("Load hand-edited invalid proxy failed: %v", err)
		}
		if !loadedInvalid.HTTPProxyEnabled || loadedInvalid.HTTPProxy != "socks5://bad:pass@127.0.0.1:1080" {
			t.Fatalf("expected raw invalid enabled proxy preserved, got enabled=%v proxy=%q", loadedInvalid.HTTPProxyEnabled, loadedInvalid.HTTPProxy)
		}

		// Legacy config without proxy keys defaults to disabled and empty.
		legacyPath := filepath.Join(dir, "legacy.json")
		if err := os.WriteFile(legacyPath, []byte(`{"font_size":14}`), 0o600); err != nil {
			t.Fatal(err)
		}
		legacyCfg, err := Load(legacyPath)
		if err != nil {
			t.Fatalf("Load legacy config failed: %v", err)
		}
		if legacyCfg.HTTPProxyEnabled || legacyCfg.HTTPProxy != "" {
			t.Fatalf("legacy proxy config got enabled=%v proxy=%q, want false/empty", legacyCfg.HTTPProxyEnabled, legacyCfg.HTTPProxy)
		}
	})
}
