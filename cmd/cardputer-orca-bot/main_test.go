package main

import (
	"strings"
	"testing"

	"github.com/wuji/cardputer-orca-bot/internal/config"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
)

func TestApplyStartupFlagsHTTPProxy(t *testing.T) {
	t.Run("valid bare host:port normalizes and auto-enables proxy", func(t *testing.T) {
		cfg := config.Default()
		err := applyStartupFlags(&cfg, startupFlagOptions{
			HTTPProxy: "192.168.1.2:7890",
		})
		if err != nil {
			t.Fatalf("applyStartupFlags returned unexpected error: %v", err)
		}
		if !cfg.HTTPProxyEnabled {
			t.Fatal("expected HTTPProxyEnabled=true when --http-proxy is set")
		}
		if cfg.HTTPProxy != "http://192.168.1.2:7890" {
			t.Fatalf("HTTPProxy = %q, want %q", cfg.HTTPProxy, "http://192.168.1.2:7890")
		}
	})

	t.Run("valid https authenticated proxy normalizes and auto-enables", func(t *testing.T) {
		cfg := config.Default()
		err := applyStartupFlags(&cfg, startupFlagOptions{
			HTTPProxy: "  HTTPS://alice:s3cr3t@proxy.example.com:8443/  ",
		})
		if err != nil {
			t.Fatalf("applyStartupFlags returned unexpected error: %v", err)
		}
		if !cfg.HTTPProxyEnabled {
			t.Fatal("expected HTTPProxyEnabled=true")
		}
		if cfg.HTTPProxy != "https://alice:s3cr3t@proxy.example.com:8443" {
			t.Fatalf("HTTPProxy = %q, want %q", cfg.HTTPProxy, "https://alice:s3cr3t@proxy.example.com:8443")
		}
	})

	t.Run("invalid scheme returns error without mutating config", func(t *testing.T) {
		cfg := config.Default()
		cfg.HTTPProxy = "http://saved.example.com:8080"
		cfg.HTTPProxyEnabled = false

		err := applyStartupFlags(&cfg, startupFlagOptions{
			HTTPProxy: "socks5://127.0.0.1:1080",
		})
		if err == nil {
			t.Fatal("expected error for unsupported socks5 scheme, got nil")
		}
		if cfg.HTTPProxyEnabled {
			t.Fatal("HTTPProxyEnabled should remain false on invalid --http-proxy")
		}
		if cfg.HTTPProxy != "http://saved.example.com:8080" {
			t.Fatalf("HTTPProxy mutated on error: got %q", cfg.HTTPProxy)
		}
	})

	t.Run("invalid credentialed proxy masks password in error", func(t *testing.T) {
		cfg := config.Default()
		err := applyStartupFlags(&cfg, startupFlagOptions{
			HTTPProxy: "socks5://alice:topsecret@127.0.0.1:1080",
		})
		if err == nil {
			t.Fatal("expected error for invalid proxy, got nil")
		}
		if strings.Contains(err.Error(), "topsecret") {
			t.Fatalf("error leaked password: %v", err)
		}
		if !strings.Contains(err.Error(), "alice:***@") {
			t.Fatalf("expected masked credentials in error, got: %v", err)
		}
	})

	t.Run("whitespace-only --http-proxy returns error", func(t *testing.T) {
		cfg := config.Default()
		if err := applyStartupFlags(&cfg, startupFlagOptions{HTTPProxy: "   "}); err == nil {
			t.Fatal("expected error for whitespace-only --http-proxy, got nil")
		}
	})

	t.Run("omitted --http-proxy preserves existing config and applies other flags", func(t *testing.T) {
		cfg := config.Default()
		cfg.HTTPProxyEnabled = true
		cfg.HTTPProxy = "http://10.0.0.2:8080"

		err := applyStartupFlags(&cfg, startupFlagOptions{
			OrcaBin:   "/custom/orca-ide",
			Env:       "remote-host",
			Scale:     4,
			InputMode: "tty",
		})
		if err != nil {
			t.Fatalf("applyStartupFlags returned unexpected error: %v", err)
		}
		if !cfg.HTTPProxyEnabled || cfg.HTTPProxy != "http://10.0.0.2:8080" {
			t.Fatalf("expected existing proxy preserved, got enabled=%v proxy=%q", cfg.HTTPProxyEnabled, cfg.HTTPProxy)
		}
		if cfg.OrcaBin != "/custom/orca-ide" || cfg.DefaultEnvironment != "remote-host" || cfg.PreviewScale != 4 || cfg.InputMode != "tty" {
			t.Fatalf("unexpected startup flags applied: %+v", cfg)
		}

		runner := orca.NewExecRunner()
		runner.SetProxy(cfg.HTTPProxyEnabled, cfg.HTTPProxy)
		enabled, proxyURL := runner.ProxyConfig()
		if !enabled || proxyURL != "http://10.0.0.2:8080" {
			t.Fatalf("runner.ProxyConfig() = (%v, %q), want (true, %q)", enabled, proxyURL, "http://10.0.0.2:8080")
		}
	})
}
