package orca

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestProxyFromEnvironmentLoopbackBypass(t *testing.T) {
	setEnvUpperClearLower(t, "HTTP_PROXY", "http://proxy.example.com:8080")
	setEnvUpperClearLower(t, "HTTPS_PROXY", "http://proxy.example.com:8080")
	setEnvUpperClearLower(t, "NO_PROXY", "")

	loopbackTargets := []string{
		"http://localhost:8080/test",
		"http://sub.localhost/test",
		"http://127.0.0.1:8080/test",
		"http://127.0.0.2/test",
		"http://127.255.255.254:9000/test",
		"http://[::1]:8080/test",
		"https://[::1]/test",
	}
	for _, target := range loopbackTargets {
		req, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			t.Fatalf("NewRequest(%q): %v", target, err)
		}
		got, err := proxyFromEnvironment(req)
		if err != nil {
			t.Fatalf("proxyFromEnvironment(%q) unexpected error: %v", target, err)
		}
		if got != nil {
			t.Errorf("proxyFromEnvironment(%q) = %q, want nil (loopback bypass)", target, got.String())
		}
	}

	nonLoopbackReq, err := http.NewRequest(http.MethodGet, "http://releases.example.com/file", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := proxyFromEnvironment(nonLoopbackReq)
	if err != nil {
		t.Fatalf("proxyFromEnvironment(non-loopback) error: %v", err)
	}
	if got == nil || got.String() != "http://proxy.example.com:8080" {
		t.Fatalf("proxyFromEnvironment(non-loopback) = %v, want http://proxy.example.com:8080", got)
	}
}

func TestShouldBypassNoProxyLeadingDotSemantics(t *testing.T) {
	cases := []struct {
		name    string
		noProxy string
		target  string
		want    bool
	}{
		{name: "leading dot matches subdomain", noProxy: ".example.com", target: "http://sub.example.com/a", want: true},
		{name: "leading dot matches nested subdomain", noProxy: ".example.com", target: "https://a.b.example.com/a", want: true},
		{name: "leading dot does NOT match bare domain", noProxy: ".example.com", target: "http://example.com/a", want: false},
		{name: "leading dot does NOT match suffix collision", noProxy: ".example.com", target: "http://notexample.com/a", want: false},
		{name: "bare domain matches exact domain", noProxy: "example.com", target: "http://example.com/a", want: true},
		{name: "bare domain matches subdomain", noProxy: "example.com", target: "http://sub.example.com/a", want: true},
		{name: "bare domain does NOT match suffix collision", noProxy: "example.com", target: "http://notexample.com/a", want: false},
		{name: "leading dot with port matches subdomain port", noProxy: ".example.com:8080", target: "http://sub.example.com:8080/a", want: true},
		{name: "leading dot with port does NOT match bare domain port", noProxy: ".example.com:8080", target: "http://example.com:8080/a", want: false},
		{name: "leading dot with port does NOT match different port", noProxy: ".example.com:8080", target: "http://sub.example.com:9090/a", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.target)
			if err != nil {
				t.Fatalf("url.Parse(%q): %v", tc.target, err)
			}
			if got := shouldBypassNoProxy(u, tc.noProxy); got != tc.want {
				t.Errorf("shouldBypassNoProxy(%q, %q) = %v, want %v", tc.target, tc.noProxy, got, tc.want)
			}
		})
	}
}

func TestProxyFromEnvironmentMasksPasswordOnParseErrorWhenToggleOff(t *testing.T) {
	const rawBadEnvProxy = "http://alice:envSecret99@127.0.0.1:badport"
	setEnvUpperClearLower(t, "HTTP_PROXY", rawBadEnvProxy)
	setEnvUpperClearLower(t, "NO_PROXY", "")

	// Direct unit check on proxyFromEnvironment.
	req, err := http.NewRequest(http.MethodGet, "http://releases.example.test/checksums.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = proxyFromEnvironment(req)
	if err == nil {
		t.Fatal("expected parse error for malformed HTTP_PROXY, got nil")
	}
	if strings.Contains(err.Error(), "envSecret99") {
		t.Fatalf("proxyFromEnvironment leaked password: %v", err)
	}
	if !strings.Contains(err.Error(), "http://alice:***@127.0.0.1:badport") {
		t.Fatalf("expected masked proxy URL in error, got: %v", err)
	}

	// End-to-end check through Provisioner.Install when global proxy toggle is OFF.
	root := t.TempDir()
	p := &DefaultProvisioner{
		GOOS:       "linux",
		GOARCH:     "arm64",
		HomeDir:    filepath.Join(root, "home"),
		ManagedDir: filepath.Join(root, "managed"),
		Runner:     newTestSmokeRunner(),
	}
	_, err = p.Install(context.Background(), InstallOptions{
		ReleaseBaseURL:   "http://releases.example.test",
		HTTPProxyEnabled: false,
	}, nil)
	if err == nil {
		t.Fatal("expected Install to fail on malformed env HTTP_PROXY, got nil")
	}
	if strings.Contains(err.Error(), "envSecret99") {
		t.Fatalf("Install (toggle off) leaked env HTTP_PROXY password: %v", err)
	}
	if !strings.Contains(err.Error(), "http://alice:***@127.0.0.1:badport") {
		t.Fatalf("expected masked env proxy URL in Install error, got: %v", err)
	}
}
