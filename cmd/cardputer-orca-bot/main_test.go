package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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

	t.Run("explicit empty --http-proxy fails fast without mutating config", func(t *testing.T) {
		cfg := config.Default()
		cfg.HTTPProxy = "http://saved.example.com:8080"
		cfg.HTTPProxyEnabled = true

		err := applyStartupFlags(&cfg, startupFlagOptions{
			HTTPProxySet: true,
			HTTPProxy:    "",
		})
		if err == nil {
			t.Fatal("expected error for explicit --http-proxy \"\", got nil")
		}
		if !strings.Contains(err.Error(), "--http-proxy cannot be empty") {
			t.Fatalf("unexpected error = %v, want '--http-proxy cannot be empty'", err)
		}
		if !cfg.HTTPProxyEnabled || cfg.HTTPProxy != "http://saved.example.com:8080" {
			t.Fatalf("config mutated on empty --http-proxy error: enabled=%v proxy=%q", cfg.HTTPProxyEnabled, cfg.HTTPProxy)
		}
	})

	t.Run("whitespace-only --http-proxy returns error", func(t *testing.T) {
		cfg := config.Default()
		err := applyStartupFlags(&cfg, startupFlagOptions{
			HTTPProxySet: true,
			HTTPProxy:    "   ",
		})
		if err == nil || !strings.Contains(err.Error(), "--http-proxy cannot be empty") {
			t.Fatalf("expected '--http-proxy cannot be empty' error, got %v", err)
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

func TestInvalidEnabledProxyDoesNotBreakProvisionerResolve(t *testing.T) {
	dir := t.TempDir()
	var binPath string
	if runtime.GOOS == "windows" {
		binPath = filepath.Join(dir, "orca-ide.cmd")
		if err := os.WriteFile(binPath, []byte("@echo orca-ide 1.4.329\r\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		binPath = filepath.Join(dir, "orca-ide")
		if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho \"orca-ide 1.4.329\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Default()
	cfg.HTTPProxyEnabled = true
	cfg.HTTPProxy = "socks5://alice:handEditedSecret@127.0.0.1:1080"

	cli, prov, _ := newLiveServices(cfg)
	prov.PathEnv = dir
	prov.HomeDir = filepath.Join(dir, "home")
	prov.ManagedDir = filepath.Join(dir, "managed")

	ctx := context.Background()
	res, err := prov.Resolve(ctx, "", false)
	if err != nil {
		t.Fatalf("Provisioner.Resolve failed with invalid enabled proxy: %v", err)
	}
	if res.Source != orca.SourceGlobal || res.BinPath != binPath {
		t.Fatalf("Resolve = %+v, want SourceGlobal with BinPath=%q", res, binPath)
	}

	// Subsequent Orca CLI network call through the proxy-configured Client must fail
	// with the clear, password-masked proxy validation error.
	cli.SetBin(res.BinPath)
	_, err = cli.ListEnvironments(ctx)
	if err == nil {
		t.Fatal("expected Client.ListEnvironments to fail with invalid proxy error, got nil")
	}
	if strings.Contains(err.Error(), "handEditedSecret") {
		t.Fatalf("Client error leaked proxy password: %v", err)
	}
	if !strings.Contains(err.Error(), "socks5://alice:***@127.0.0.1:1080") {
		t.Fatalf("expected masked proxy validation error from Client, got: %v", err)
	}
}
