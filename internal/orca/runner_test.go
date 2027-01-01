package orca

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
)

type helperEnvSnapshot struct {
	Environ []string          `json:"environ"`
	Present map[string]bool   `json:"present"`
	Values  map[string]string `json:"values"`
}

// TestHelperProcess is invoked as a child subprocess by ExecRunner tests to report
// the exact environment variables received by the child process.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	keys := []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
		"NO_PROXY", "no_proxy",
		"ORCA_TEST_SENTINEL",
	}
	snap := helperEnvSnapshot{
		Environ: os.Environ(),
		Present: make(map[string]bool, len(keys)),
		Values:  make(map[string]string, len(keys)),
	}
	for _, k := range keys {
		v, ok := os.LookupEnv(k)
		snap.Present[k] = ok
		snap.Values[k] = v
	}
	data, err := json.Marshal(snap)
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal env snapshot: %v\n", err)
		os.Exit(2)
	}
	_, _ = os.Stdout.Write(data)
	os.Exit(0)
}

func runHelperProcess(t *testing.T, runner CommandRunner) helperEnvSnapshot {
	t.Helper()
	stdout, stderr, exitCode, err := runner.Run(
		context.Background(),
		os.Args[0],
		"-test.run=^TestHelperProcess$",
	)
	if err != nil {
		t.Fatalf("runner.Run helper failed: err=%v exitCode=%d stderr=%q", err, exitCode, string(stderr))
	}
	if exitCode != 0 {
		t.Fatalf("helper exited with code %d: stdout=%q stderr=%q", exitCode, string(stdout), string(stderr))
	}
	raw := extractJSON(stdout)
	if len(raw) == 0 {
		t.Fatalf("helper produced no JSON output: stdout=%q stderr=%q", string(stdout), string(stderr))
	}
	var snap helperEnvSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal helper output %q: %v", string(raw), err)
	}
	return snap
}

func envSliceToExactMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			m[kv[:idx]] = kv[idx+1:]
		}
	}
	return m
}

func TestBuildProxyEnvPolicy(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"HTTP_PROXY=http://old-upper:1111",
		"http_proxy=http://old-lower:1111",
		"HTTPS_PROXY=http://old-https:2222",
		"https_proxy=http://old-https-lower:2222",
		"ALL_PROXY=socks5://old-all:1080",
		"all_proxy=socks5://old-all-lower:1080",
		"NO_PROXY=corp.local, 127.0.0.1",
		"no_proxy=internal.lan,LOCALHOST",
		"KEEP_ME=ok",
	}

	// Disabled returns nil (inherit unchanged).
	disabledEnv, err := buildProxyEnv(base, false, "http://127.0.0.1:7890")
	if err != nil || disabledEnv != nil {
		t.Fatalf("buildProxyEnv(disabled) = (%v, %v), want (nil, nil)", disabledEnv, err)
	}

	// Enabled overrides upper+lower HTTP/HTTPS, strips ALL_PROXY/all_proxy, merges loopback NO_PROXY.
	enabledEnv, err := buildProxyEnv(base, true, "192.168.1.2:7890")
	if err != nil {
		t.Fatalf("buildProxyEnv(enabled) error: %v", err)
	}
	m := envSliceToExactMap(enabledEnv)

	wantProxy := "http://192.168.1.2:7890"
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		if m[k] != wantProxy {
			t.Errorf("%s = %q, want %q", k, m[k], wantProxy)
		}
	}
	for _, k := range []string{"ALL_PROXY", "all_proxy"} {
		if _, exists := m[k]; exists {
			t.Errorf("%s should be stripped, found %q", k, m[k])
		}
	}
	wantNoProxy := "corp.local,127.0.0.1,internal.lan,LOCALHOST,::1"
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		if m[k] != wantNoProxy {
			t.Errorf("%s = %q, want %q", k, m[k], wantNoProxy)
		}
	}
	if m["KEEP_ME"] != "ok" || m["PATH"] != "/usr/bin" {
		t.Errorf("non-proxy env vars lost: KEEP_ME=%q PATH=%q", m["KEEP_ME"], m["PATH"])
	}
}

func TestExecRunnerDisabledInheritsHostEnv(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("HTTP_PROXY", "http://host-proxy.local:3128")
	t.Setenv("HTTPS_PROXY", "http://host-https.local:3128")
	t.Setenv("ALL_PROXY", "socks5://host-all.local:1080")
	t.Setenv("NO_PROXY", "corp.internal")
	t.Setenv("ORCA_TEST_SENTINEL", "keep-value")

	// Zero-value &ExecRunner{} must work safely without panicking and inherit host env.
	var zeroRunner ExecRunner
	snapZero := runHelperProcess(t, &zeroRunner)
	if snapZero.Values["HTTP_PROXY"] != "http://host-proxy.local:3128" {
		t.Fatalf("zero ExecRunner HTTP_PROXY = %q, want host value", snapZero.Values["HTTP_PROXY"])
	}
	if snapZero.Values["ALL_PROXY"] != "socks5://host-all.local:1080" {
		t.Fatalf("zero ExecRunner ALL_PROXY = %q, want host value", snapZero.Values["ALL_PROXY"])
	}
	if snapZero.Values["NO_PROXY"] != "corp.internal" {
		t.Fatalf("zero ExecRunner NO_PROXY = %q, want host value", snapZero.Values["NO_PROXY"])
	}
	if snapZero.Values["ORCA_TEST_SENTINEL"] != "keep-value" {
		t.Fatalf("zero ExecRunner sentinel = %q, want keep-value", snapZero.Values["ORCA_TEST_SENTINEL"])
	}

	// NewExecRunner() with proxy disabled inherits host env identically.
	runner := NewExecRunner()
	snapDisabled := runHelperProcess(t, runner)
	if snapDisabled.Values["HTTP_PROXY"] != "http://host-proxy.local:3128" ||
		snapDisabled.Values["ALL_PROXY"] != "socks5://host-all.local:1080" ||
		snapDisabled.Values["NO_PROXY"] != "corp.internal" {
		t.Fatalf("disabled NewExecRunner did not inherit host env: %+v", snapDisabled.Values)
	}
}

func TestExecRunnerEnabledEnvInjectionAndLiveSetProxy(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("HTTP_PROXY", "http://host-proxy.local:3128")
	t.Setenv("HTTPS_PROXY", "http://host-https.local:3128")
	t.Setenv("ALL_PROXY", "socks5://host-all.local:1080")
	if runtime.GOOS != "windows" {
		t.Setenv("all_proxy", "socks5://host-all-lower.local:1080")
	}
	t.Setenv("NO_PROXY", "corp.internal,10.0.0.1")
	t.Setenv("ORCA_TEST_SENTINEL", "preserved-42")

	runner := NewExecRunner()

	// 1. Enable proxy with bare host:port -> overrides HTTP/HTTPS, strips ALL_PROXY, merges loopback NO_PROXY.
	runner.SetProxy(true, "192.168.1.9:7890")
	snap1 := runHelperProcess(t, runner)

	wantProxy1 := "http://192.168.1.9:7890"
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		if snap1.Values[k] != wantProxy1 {
			t.Errorf("child %s = %q, want %q", k, snap1.Values[k], wantProxy1)
		}
	}
	if snap1.Present["ALL_PROXY"] || snap1.Present["all_proxy"] {
		t.Errorf("ALL_PROXY/all_proxy must be stripped when proxy enabled: present=%+v values=%+v", snap1.Present, snap1.Values)
	}
	wantNoProxy := "corp.internal,10.0.0.1,localhost,127.0.0.1,::1"
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		if snap1.Values[k] != wantNoProxy {
			t.Errorf("child %s = %q, want %q", k, snap1.Values[k], wantNoProxy)
		}
	}
	if snap1.Values["ORCA_TEST_SENTINEL"] != "preserved-42" {
		t.Errorf("child ORCA_TEST_SENTINEL = %q, want preserved-42", snap1.Values["ORCA_TEST_SENTINEL"])
	}
	if runtime.GOOS != "windows" {
		exact := envSliceToExactMap(snap1.Environ)
		for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
			if _, ok := exact[k]; !ok {
				t.Errorf("unix child missing exact env key %q", k)
			}
		}
	}

	// 2. Live update to a different authenticated HTTPS proxy takes effect immediately on next Run.
	runner.SetProxy(true, "https://alice:pw@proxy.example.com:8443")
	snap2 := runHelperProcess(t, runner)
	if snap2.Values["HTTP_PROXY"] != "https://alice:pw@proxy.example.com:8443" ||
		snap2.Values["HTTPS_PROXY"] != "https://alice:pw@proxy.example.com:8443" {
		t.Fatalf("live SetProxy update did not take effect: %+v", snap2.Values)
	}

	// 3. Disable proxy live -> immediately reverts to inherited host environment.
	runner.SetProxy(false, "https://alice:pw@proxy.example.com:8443")
	snap3 := runHelperProcess(t, runner)
	if snap3.Values["HTTP_PROXY"] != "http://host-proxy.local:3128" ||
		snap3.Values["ALL_PROXY"] != "socks5://host-all.local:1080" ||
		snap3.Values["NO_PROXY"] != "corp.internal,10.0.0.1" {
		t.Fatalf("disabling proxy did not restore inherited host env: %+v", snap3.Values)
	}
}

func TestExecRunnerInvalidEnabledProxyFailsBeforeSpawnWithMaskedError(t *testing.T) {
	runner := NewExecRunner()

	// Invalid scheme with password must fail BEFORE attempting to spawn the binary,
	// and must mask the password in the error message.
	runner.SetProxy(true, "socks5://alice:supersecret99@127.0.0.1:1080")
	_, _, exitCode, err := runner.Run(context.Background(), "/nonexistent/binary/should/never/spawn")
	if err == nil {
		t.Fatal("expected error for invalid enabled proxy, got nil")
	}
	if exitCode != -1 {
		t.Fatalf("exitCode = %d, want -1", exitCode)
	}
	if strings.Contains(err.Error(), "supersecret99") {
		t.Fatalf("error leaked proxy password: %v", err)
	}
	if !strings.Contains(err.Error(), "socks5://alice:***@127.0.0.1:1080") {
		t.Fatalf("error should include masked proxy URL, got: %v", err)
	}
	if strings.Contains(err.Error(), "nonexistent") {
		t.Fatalf("runner attempted to spawn binary despite invalid proxy: %v", err)
	}

	// Empty proxy while enabled must also fail before spawn.
	runner.SetProxy(true, "   ")
	_, _, exitCode, err = runner.Run(context.Background(), "/nonexistent/binary/should/never/spawn")
	if err == nil || exitCode != -1 {
		t.Fatalf("expected pre-spawn failure for empty enabled proxy, got exitCode=%d err=%v", exitCode, err)
	}
	if strings.Contains(err.Error(), "nonexistent") {
		t.Fatalf("runner attempted to spawn binary despite empty enabled proxy: %v", err)
	}
}

func TestExecRunnerProxyConcurrency(t *testing.T) {
	// Zero-value &ExecRunner{} must be completely race-free under concurrent SetProxy, ProxyConfig, and Run.
	var zeroRunner ExecRunner
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				zeroRunner.SetProxy(true, "socks5://invalid:secret@127.0.0.1:1080")
				zeroRunner.SetProxy(false, "")
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, _ = zeroRunner.ProxyConfig()
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				// Invalid proxy fails before spawn; disabled proxy attempts nonexistent path quickly.
				_, _, _, _ = zeroRunner.Run(ctx, "/nonexistent-orca-concurrency-check")
			}
		}()
	}
	wg.Wait()
}
