package orca

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type funcRunner struct {
	mu    sync.Mutex
	calls []recordedCall
	fn    func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error)
}

func (f *funcRunner) Run(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{name: name, args: append([]string(nil), args...)})
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(ctx, name, args...)
	}
	return nil, nil, 1, errors.New("unexpected command invocation")
}

func (f *funcRunner) recordedCalls() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

type tarEntry struct {
	name     string
	body     []byte
	mode     int64
	typeflag byte
	linkname string
}

func buildTestTarGz(t *testing.T, entries []tarEntry) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		mode := e.mode
		if mode == 0 {
			if tf == tar.TypeDir {
				mode = 0o755
			} else {
				mode = 0o644
			}
		}
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     mode,
			Typeflag: tf,
			Linkname: e.linkname,
			Size:     int64(len(e.body)),
		}
		if tf != tar.TypeReg && tf != tar.TypeRegA {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", e.name, err)
		}
		if (tf == tar.TypeReg || tf == tar.TypeRegA) && len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatalf("write tar body %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func createFakeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func assertNoStagingDirs(t *testing.T, managedDir string) {
	t.Helper()
	entries, err := os.ReadDir(managedDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		t.Fatalf("ReadDir %s: %v", managedDir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".staging-") {
			t.Fatalf("leftover staging directory found: %s", e.Name())
		}
	}
}

func TestResolvePrecedenceAndManagedMetadata(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	pathDir := filepath.Join(root, "pathbin")
	customBin := filepath.Join(root, "custom", "orca-custom")
	globalPathBin := filepath.Join(pathDir, "orca-ide")
	globalLocalBin := filepath.Join(home, ".local", "bin", "orca-ide")
	managedDir := filepath.Join(home, ".local", "share", "cardputer-orca-bot", "orca")
	managedBin := filepath.Join(managedDir, "current", "bin", "orca-ide")

	createFakeExecutable(t, customBin, "#!/bin/sh\necho custom\n")
	createFakeExecutable(t, globalPathBin, "#!/bin/sh\necho global-path\n")
	createFakeExecutable(t, globalLocalBin, "#!/bin/sh\necho global-local\n")
	createFakeExecutable(t, managedBin, "#!/bin/sh\necho managed\n")

	runner := &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			switch filepath.Clean(name) {
			case filepath.Clean(customBin):
				return []byte("orca-ide 1.9.0-custom\n"), nil, 0, nil
			case filepath.Clean(globalPathBin):
				return []byte("orca-ide 1.5.0-path\n"), nil, 0, nil
			case filepath.Clean(globalLocalBin):
				return []byte("orca-ide 1.5.0-local\n"), nil, 0, nil
			case filepath.Clean(managedBin):
				return []byte("orca-ide 1.4.329-managed\n"), nil, 0, nil
			default:
				return nil, []byte("not found"), 127, nil
			}
		},
	}

	p := &DefaultProvisioner{
		GOOS:       "linux",
		GOARCH:     "arm64",
		HomeDir:    home,
		ManagedDir: managedDir,
		PathEnv:    pathDir,
		Runner:     runner,
	}

	// 1. Explicit override wins over global & managed, while still reporting ManagedInstalled=true.
	res, err := p.Resolve(ctx, customBin, true)
	if err != nil {
		t.Fatalf("Resolve explicit override failed: %v", err)
	}
	if res.Source != SourceCustom || res.BinPath != customBin || res.Version != "orca-ide 1.9.0-custom" {
		t.Fatalf("unexpected custom resolution: %+v", res)
	}
	if !res.ManagedInstalled || res.ManagedPath != managedBin || !res.CanAutoInstall {
		t.Fatalf("managed metadata missing on custom resolution: %+v", res)
	}

	// 2. Non-explicit custom path in config wins over global & managed.
	res, err = p.Resolve(ctx, customBin, false)
	if err != nil {
		t.Fatalf("Resolve custom config failed: %v", err)
	}
	if res.Source != SourceCustom || res.BinPath != customBin {
		t.Fatalf("expected SourceCustom, got %+v", res)
	}

	// 3. Auto-detect ("" or legacy "orca") prefers global orca-ide on PATH over ~/.local/bin and managed.
	for _, cfgBin := range []string{"", "orca"} {
		res, err = p.Resolve(ctx, cfgBin, false)
		if err != nil {
			t.Fatalf("Resolve(%q) failed: %v", cfgBin, err)
		}
		if res.Source != SourceGlobal || res.BinPath != globalPathBin || res.Version != "orca-ide 1.5.0-path" {
			t.Fatalf("Resolve(%q) = %+v, want global PATH", cfgBin, res)
		}
		if !res.ManagedInstalled || res.ManagedPath != managedBin {
			t.Fatalf("Resolve(%q) should still report ManagedInstalled=true: %+v", cfgBin, res)
		}
	}

	// 4. Without PATH global, falls back to $HOME/.local/bin/orca-ide before managed.
	p.PathEnv = ""
	res, err = p.Resolve(ctx, "", false)
	if err != nil {
		t.Fatalf("Resolve ~/.local/bin failed: %v", err)
	}
	if res.Source != SourceGlobal || res.BinPath != globalLocalBin {
		t.Fatalf("expected ~/.local/bin global, got %+v", res)
	}

	// 5. Remove ~/.local/bin/orca-ide -> resolves Managed Orca CLI.
	if err := os.Remove(globalLocalBin); err != nil {
		t.Fatal(err)
	}
	res, err = p.Resolve(ctx, "", false)
	if err != nil {
		t.Fatalf("Resolve managed failed: %v", err)
	}
	if res.Source != SourceManaged || res.BinPath != managedBin || res.Version != "orca-ide 1.4.329-managed" {
		t.Fatalf("expected SourceManaged, got %+v", res)
	}

	// 6. Explicit override that fails verification returns an error and SourceNone.
	res, err = p.Resolve(ctx, filepath.Join(root, "does-not-exist"), true)
	if err == nil {
		t.Fatalf("expected error for broken explicit override, got %+v", res)
	}
	if res.Source != SourceNone || !res.ManagedInstalled {
		t.Fatalf("expected SourceNone with ManagedInstalled=true, got %+v", res)
	}
}

func TestResolveAvoidsLinuxGNOMEScreenReader(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	fakePathDir := filepath.Join(root, "bin")

	// Place bare "orca" on PATH (simulating GNOME screen reader) and NO orca-ide.
	createFakeExecutable(t, filepath.Join(fakePathDir, "orca"), "#!/usr/bin/python3\nimport orca.orca\n")

	runner := &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			t.Errorf("unexpected execution of %q %v", name, args)
			return nil, nil, 1, errors.New("should not execute")
		},
	}

	p := &DefaultProvisioner{
		GOOS:       "linux",
		GOARCH:     "arm64",
		HomeDir:    home,
		ManagedDir: filepath.Join(root, "managed"),
		PathEnv:    fakePathDir,
		Runner:     runner,
	}

	// Auto-detect with legacy "orca" or "" must NOT execute bare orca on Linux.
	for _, cfgBin := range []string{"", "orca"} {
		res, err := p.Resolve(ctx, cfgBin, false)
		if err != nil {
			t.Fatalf("Resolve(%q) returned unexpected err: %v", cfgBin, err)
		}
		if res.Source != SourceNone {
			t.Fatalf("Resolve(%q) = %+v, want SourceNone", cfgBin, res)
		}
	}
	// System GNOME paths (including non-canonical /usr/bin/./orca) must be rejected with error
	// and ZERO runner invocations.
	for _, sysPath := range []string{"/usr/bin/orca", "/usr/bin/./orca", "/usr/bin//orca/", "/bin/./orca", "/usr/local/../bin/orca"} {
		res, err := p.Resolve(ctx, sysPath, false)
		if err == nil {
			t.Fatalf("Resolve(%q) expected error, got nil (res=%+v)", sysPath, res)
		}
		if res.Source != SourceNone {
			t.Fatalf("Resolve(%q) = %+v, want SourceNone", sysPath, res)
		}
	}
	if len(runner.recordedCalls()) != 0 {
		t.Fatalf("expected zero runner calls for GNOME /usr/bin/orca safety, got %+v", runner.recordedCalls())
	}

	// If an orca-ide candidate outputs GNOME screen reader text, it must also be rejected.
	orcaIde := filepath.Join(fakePathDir, "orca-ide")
	createFakeExecutable(t, orcaIde, "#!/bin/sh\necho 'GNOME Orca screen reader 46.1'\n")
	gnomeRunner := &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			return []byte("GNOME Orca screen reader 46.1\n"), nil, 0, nil
		},
	}
	p.Runner = gnomeRunner
	res, err := p.Resolve(ctx, "", false)
	if err != nil {
		t.Fatalf("Resolve with GNOME output err: %v", err)
	}
	if res.Source != SourceNone {
		t.Fatalf("expected GNOME output candidate to be rejected, got %+v", res)
	}

	// Python GNOME script file is rejected before even invoking runner.
	gnomePyBin := filepath.Join(root, "custom-gnome-orca")
	createFakeExecutable(t, gnomePyBin, "#!/usr/bin/python3\nimport pyatspi\nfrom orca import orca\n")
	noCallRunner := &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			t.Errorf("should not execute python GNOME script %q", name)
			return nil, nil, 1, nil
		},
	}
	p.Runner = noCallRunner
	res, err = p.Resolve(ctx, gnomePyBin, true)
	if err == nil || res.Source != SourceNone {
		t.Fatalf("expected GNOME python script to be rejected, got res=%+v err=%v", res, err)
	}
	if len(noCallRunner.recordedCalls()) != 0 {
		t.Fatalf("expected zero runner calls for GNOME script, got %+v", noCallRunner.recordedCalls())
	}
}

func TestResolveWindowsAndUnsupportedPlatforms(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	winPath := filepath.Join(root, "winbin")
	winOrca := filepath.Join(winPath, "orca.exe")
	createFakeExecutable(t, winOrca, "fake-exe")

	runner := &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			if filepath.Clean(name) == filepath.Clean(winOrca) {
				return []byte("1.4.329\n"), nil, 0, nil
			}
			return nil, nil, 1, errors.New("not found")
		},
	}

	p := &DefaultProvisioner{
		GOOS:       "windows",
		GOARCH:     "amd64",
		HomeDir:    filepath.Join(root, "home"),
		ManagedDir: filepath.Join(root, "managed"),
		PathEnv:    winPath,
		Runner:     runner,
	}

	res, err := p.Resolve(ctx, "", false)
	if err != nil {
		t.Fatalf("Resolve on Windows failed: %v", err)
	}
	if res.Source != SourceGlobal || res.BinPath != winOrca {
		t.Fatalf("expected global orca.exe on Windows, got %+v", res)
	}
	if res.CanAutoInstall || res.UnsupportedReason == "" {
		t.Fatalf("expected CanAutoInstall=false with reason on Windows, got %+v", res)
	}

	// Missing CLI on Windows reports unsupported auto-install and Install fails without network call.
	p.PathEnv = ""
	res, err = p.Resolve(ctx, "", false)
	if err != nil || res.Source != SourceNone || res.CanAutoInstall {
		t.Fatalf("unexpected Windows missing resolution: res=%+v err=%v", res, err)
	}
	if _, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: "http://127.0.0.1:1"}, nil); err == nil {
		t.Fatal("expected Install to fail on unsupported Windows platform")
	}
}

func TestInstallSuccessProgressAndResolveForArm64AndAmd64(t *testing.T) {
	cases := []struct {
		goarch      string
		archiveName string
	}{
		{goarch: "arm64", archiveName: "orca-server-linux-arm64.tar.gz"},
		{goarch: "amd64", archiveName: "orca-server-linux-x64.tar.gz"},
	}

	for _, tc := range cases {
		t.Run(tc.goarch, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			managedDir := filepath.Join(root, "managed")

			payload := bytes.Repeat([]byte("A"), 150*1024)
			archiveBytes, archiveSHA := buildTestTarGz(t, []tarEntry{
				{name: "orca-server-top/", typeflag: tar.TypeDir, mode: 0o755},
				{name: "orca-server-top/bin/", typeflag: tar.TypeDir, mode: 0o755},
				{name: "orca-server-top/bin/orca-ide", body: []byte("#!/bin/sh\necho 1.4.329\n"), mode: 0o755},
				{name: "orca-server-top/lib/data.bin", body: payload, mode: 0o644},
			})

			checksums := fmt.Sprintf("# release checksums\r\n%s  *%s\r\n", strings.ToUpper(archiveSHA), tc.archiveName)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/" + ChecksumsFilename:
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(checksums))
				case "/" + tc.archiveName:
					w.Header().Set("Content-Length", fmt.Sprintf("%d", len(archiveBytes)))
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(archiveBytes)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			runner := &funcRunner{
				fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
					if len(args) == 1 && args[0] == "--version" && strings.HasSuffix(filepath.ToSlash(name), "/bin/orca-ide") {
						return []byte("orca-ide 1.4.329\n"), nil, 0, nil
					}
					return nil, []byte("unexpected"), 1, nil
				},
			}

			p := &DefaultProvisioner{
				GOOS:       "linux",
				GOARCH:     tc.goarch,
				HomeDir:    filepath.Join(root, "home"),
				ManagedDir: managedDir,
				HTTPClient: srv.Client(),
				Runner:     runner,
			}

			var stages []InstallStage
			var maxDownloaded int64
			var sawTotal int64
			res, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL + "/"}, func(pr InstallProgress) {
				stages = append(stages, pr.Stage)
				if pr.Downloaded > maxDownloaded {
					maxDownloaded = pr.Downloaded
				}
				if pr.Total > sawTotal {
					sawTotal = pr.Total
				}
			})
			if err != nil {
				t.Fatalf("Install(%s) failed: %v", tc.goarch, err)
			}

			wantBin := filepath.Join(managedDir, "current", "bin", "orca-ide")
			if res.Source != SourceManaged || res.BinPath != wantBin || res.Version != "orca-ide 1.4.329" || !res.ManagedInstalled {
				t.Fatalf("unexpected Install result: %+v", res)
			}
			if maxDownloaded != int64(len(archiveBytes)) || sawTotal != int64(len(archiveBytes)) {
				t.Fatalf("progress bytes got downloaded=%d total=%d, want %d", maxDownloaded, sawTotal, len(archiveBytes))
			}

			for _, wantStage := range []InstallStage{StageChecksums, StageDownload, StageVerify, StageExtract, StageSmokeTest, StageActivate} {
				found := false
				for _, s := range stages {
					if s == wantStage {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("missing progress stage %q (got %v)", wantStage, stages)
				}
			}

			// Verify extracted files exist and staging dir was cleaned up.
			if got, err := os.ReadFile(filepath.Join(managedDir, "current", "lib", "data.bin")); err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("extracted lib/data.bin mismatch: err=%v len=%d", err, len(got))
			}
			assertNoStagingDirs(t, managedDir)

			// Verify subsequent Resolve detects the newly installed Managed Orca CLI.
			resolved, err := p.Resolve(ctx, "", false)
			if err != nil {
				t.Fatalf("Resolve after Install failed: %v", err)
			}
			if resolved.Source != SourceManaged || resolved.BinPath != wantBin || !resolved.ManagedInstalled {
				t.Fatalf("unexpected post-install Resolve: %+v", resolved)
			}
		})
	}
}

func TestInstallChecksumMismatchAndHTTPErrors(t *testing.T) {
	ctx := context.Background()
	archiveBytes, _ := buildTestTarGz(t, []tarEntry{
		{name: "top/bin/orca-ide", body: []byte("bin"), mode: 0o755},
	})

	t.Run("checksum mismatch", func(t *testing.T) {
		root := t.TempDir()
		managedDir := filepath.Join(root, "managed")
		wrongHash := strings.Repeat("a", 64)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/" + ChecksumsFilename:
				_, _ = fmt.Fprintf(w, "%s  orca-server-linux-arm64.tar.gz\n", wrongHash)
			case "/orca-server-linux-arm64.tar.gz":
				_, _ = w.Write(archiveBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: managedDir,
			HTTPClient: srv.Client(),
			Runner:     &funcRunner{},
		}
		_, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL}, nil)
		if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
			t.Fatalf("expected SHA-256 mismatch error, got %v", err)
		}
		assertNoStagingDirs(t, managedDir)
		if _, err := os.Stat(filepath.Join(managedDir, "current")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("current should not exist after checksum mismatch")
		}
	})

	t.Run("checksums HTTP 500", func(t *testing.T) {
		root := t.TempDir()
		managedDir := filepath.Join(root, "managed")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()

		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: managedDir,
			HTTPClient: srv.Client(),
			Runner:     &funcRunner{},
		}
		if _, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL}, nil); err == nil || !strings.Contains(err.Error(), "500") {
			t.Fatalf("expected HTTP 500 error, got %v", err)
		}
		assertNoStagingDirs(t, managedDir)
	})

	t.Run("archive HTTP 404", func(t *testing.T) {
		root := t.TempDir()
		managedDir := filepath.Join(root, "managed")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/"+ChecksumsFilename {
				_, _ = fmt.Fprintf(w, "%s  orca-server-linux-arm64.tar.gz\n", strings.Repeat("b", 64))
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: managedDir,
			HTTPClient: srv.Client(),
			Runner:     &funcRunner{},
		}
		if _, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL}, nil); err == nil || !strings.Contains(err.Error(), "404") {
			t.Fatalf("expected HTTP 404 error, got %v", err)
		}
		assertNoStagingDirs(t, managedDir)
	})
}

func TestInstallMidDownloadCancelCleansUpStaging(t *testing.T) {
	root := t.TempDir()
	managedDir := filepath.Join(root, "managed")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	chunkSent := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + ChecksumsFilename:
			_, _ = fmt.Fprintf(w, "%s  orca-server-linux-arm64.tar.gz\n", strings.Repeat("c", 64))
		case "/orca-server-linux-arm64.tar.gz":
			w.Header().Set("Content-Length", "10485760")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("X"), 64*1024))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			select {
			case <-chunkSent:
			default:
				close(chunkSent)
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &DefaultProvisioner{
		GOOS:       "linux",
		GOARCH:     "arm64",
		HomeDir:    filepath.Join(root, "home"),
		ManagedDir: managedDir,
		HTTPClient: srv.Client(),
		Runner:     &funcRunner{},
	}

	go func() {
		<-chunkSent
		cancel()
	}()

	_, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	assertNoStagingDirs(t, managedDir)
}

func TestInstallRejectsZipSlipAndSymlinkEscape(t *testing.T) {
	cases := []struct {
		name    string
		entries []tarEntry
	}{
		{
			name: "dotdot traversal",
			entries: []tarEntry{
				{name: "top/../../escaped.txt", body: []byte("evil"), mode: 0o644},
			},
		},
		{
			name: "absolute path",
			entries: []tarEntry{
				{name: "/etc/evil.txt", body: []byte("evil"), mode: 0o644},
			},
		},
		{
			name: "relative symlink escape",
			entries: []tarEntry{
				{name: "top/bin/evil", typeflag: tar.TypeSymlink, linkname: "../../../etc/passwd"},
			},
		},
		{
			name: "absolute symlink escape",
			entries: []tarEntry{
				{name: "top/bin/evil", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			managedDir := filepath.Join(root, "managed")
			archiveBytes, archiveSHA := buildTestTarGz(t, tc.entries)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/" + ChecksumsFilename:
					_, _ = fmt.Fprintf(w, "%s  orca-server-linux-arm64.tar.gz\n", archiveSHA)
				case "/orca-server-linux-arm64.tar.gz":
					_, _ = w.Write(archiveBytes)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			p := &DefaultProvisioner{
				GOOS:       "linux",
				GOARCH:     "arm64",
				HomeDir:    filepath.Join(root, "home"),
				ManagedDir: managedDir,
				HTTPClient: srv.Client(),
				Runner:     &funcRunner{},
			}
			_, err := p.Install(context.Background(), InstallOptions{ReleaseBaseURL: srv.URL}, nil)
			if err == nil {
				t.Fatalf("expected error for malicious archive (%s), got nil", tc.name)
			}
			assertNoStagingDirs(t, managedDir)
			if _, statErr := os.Stat(filepath.Join(root, "escaped.txt")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("zip-slip wrote escaped.txt outside staging!")
			}
		})
	}
}

func TestInstallUpdateSuccessAndRollbackOnSmokeFailure(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	managedDir := filepath.Join(root, "managed")

	v1Bytes, v1SHA := buildTestTarGz(t, []tarEntry{
		{name: "orca-v1/bin/orca-ide", body: []byte("v1-binary"), mode: 0o755},
	})
	v2BadBytes, v2BadSHA := buildTestTarGz(t, []tarEntry{
		{name: "orca-v2-bad/bin/orca-ide", body: []byte("v2-broken"), mode: 0o755},
	})
	v2GoodBytes, v2GoodSHA := buildTestTarGz(t, []tarEntry{
		{name: "orca-v2-good/bin/orca-ide", body: []byte("v2-good"), mode: 0o755},
	})

	var mu sync.Mutex
	curBytes, curSHA := v1Bytes, v1SHA

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		b, s := curBytes, curSHA
		mu.Unlock()
		switch r.URL.Path {
		case "/" + ChecksumsFilename:
			_, _ = fmt.Fprintf(w, "%s  orca-server-linux-arm64.tar.gz\n", s)
		case "/orca-server-linux-arm64.tar.gz":
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	runner := &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			content, err := os.ReadFile(name)
			if err != nil {
				return nil, []byte(err.Error()), 1, err
			}
			switch string(content) {
			case "v1-binary":
				return []byte("1.4.100\n"), nil, 0, nil
			case "v2-broken":
				return nil, []byte("segfault"), 139, nil
			case "v2-good":
				return []byte("1.5.0\n"), nil, 0, nil
			default:
				return nil, []byte("unknown"), 1, nil
			}
		},
	}

	p := &DefaultProvisioner{
		GOOS:       "linux",
		GOARCH:     "arm64",
		HomeDir:    filepath.Join(root, "home"),
		ManagedDir: managedDir,
		HTTPClient: srv.Client(),
		Runner:     runner,
	}

	// Step 1: Install v1.
	res1, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL}, nil)
	if err != nil {
		t.Fatalf("Install v1 failed: %v", err)
	}
	if res1.Version != "1.4.100" {
		t.Fatalf("v1 version = %q, want 1.4.100", res1.Version)
	}

	// Step 2: Attempt update to broken v2 -> smoke test fails, v1 MUST remain active and intact!
	mu.Lock()
	curBytes, curSHA = v2BadBytes, v2BadSHA
	mu.Unlock()

	if _, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL}, nil); err == nil {
		t.Fatal("expected smoke test failure for v2-broken")
	}
	assertNoStagingDirs(t, managedDir)

	stillV1, err := os.ReadFile(res1.BinPath)
	if err != nil || string(stillV1) != "v1-binary" {
		t.Fatalf("rollback failed: active binary = %q (err=%v), want v1-binary", string(stillV1), err)
	}
	resolved, err := p.Resolve(ctx, "", false)
	if err != nil || resolved.Source != SourceManaged || resolved.Version != "1.4.100" {
		t.Fatalf("Resolve after failed update = %+v (err=%v), want v1 1.4.100", resolved, err)
	}

	// Step 3: Update to good v2 -> succeeds and replaces v1 atomically.
	mu.Lock()
	curBytes, curSHA = v2GoodBytes, v2GoodSHA
	mu.Unlock()

	res2, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL}, nil)
	if err != nil {
		t.Fatalf("Install v2-good failed: %v", err)
	}
	if res2.Version != "1.5.0" {
		t.Fatalf("v2 version = %q, want 1.5.0", res2.Version)
	}
	gotV2, err := os.ReadFile(res2.BinPath)
	if err != nil || string(gotV2) != "v2-good" {
		t.Fatalf("active binary after update = %q (err=%v), want v2-good", string(gotV2), err)
	}
	assertNoStagingDirs(t, managedDir)
}

func TestUninstallIsolationIdempotencyAndGuardrails(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	managedDir := filepath.Join(home, ".local", "share", "cardputer-orca-bot", "orca")
	managedBin := filepath.Join(managedDir, "current", "bin", "orca-ide")
	globalBin := filepath.Join(home, ".local", "bin", "orca-ide")
	pairingFile := filepath.Join(home, ".orca", "environments.json")
	appConfigFile := filepath.Join(home, ".config", "cardputer-orca-bot", "config.json")

	createFakeExecutable(t, managedBin, "managed")
	createFakeExecutable(t, globalBin, "global")
	createFakeExecutable(t, pairingFile, `{"remote":"keep"}`)
	createFakeExecutable(t, appConfigFile, `{"orca_bin":""}`)

	runner := &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			return []byte("1.4.329\n"), nil, 0, nil
		},
	}

	p := &DefaultProvisioner{
		GOOS:       "linux",
		GOARCH:     "arm64",
		HomeDir:    home,
		ManagedDir: managedDir,
		Runner:     runner,
	}

	if err := p.Uninstall(ctx); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	// ManagedDir is gone.
	if _, err := os.Stat(managedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managedDir still exists after Uninstall: err=%v", err)
	}
	// Sibling global binary, Orca pairing data, and app config MUST be untouched!
	for _, keep := range []string{globalBin, pairingFile, appConfigFile} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("Uninstall unexpectedly touched %s: %v", keep, err)
		}
	}

	// Re-probe seamlessly switches to global orca-ide with ManagedInstalled=false.
	res, err := p.Resolve(ctx, "", false)
	if err != nil {
		t.Fatalf("Resolve after Uninstall failed: %v", err)
	}
	if res.Source != SourceGlobal || res.BinPath != globalBin || res.ManagedInstalled {
		t.Fatalf("expected switch to global with ManagedInstalled=false, got %+v", res)
	}

	// Second Uninstall is idempotent and returns nil.
	if err := p.Uninstall(ctx); err != nil {
		t.Fatalf("idempotent second Uninstall failed: %v", err)
	}

	// Guardrails refuse dangerous ManagedDir paths.
	for _, badDir := range []string{home, filepath.Dir(home), "relative/path"} {
		badP := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    home,
			ManagedDir: badDir,
		}
		if err := badP.Uninstall(ctx); err == nil {
			t.Errorf("expected guardrail error for ManagedDir=%q, got nil", badDir)
		}
	}
}

func TestIsManagedPath(t *testing.T) {
	managedBin := filepath.Join(t.TempDir(), "orca", "current", "bin", "orca-ide")
	if !IsManagedPath(managedBin, managedBin) {
		t.Fatalf("expected managedBin to be recognized as managed path")
	}
	oldVersionBin := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(managedBin))), "versions", "v-1", "bin", "orca-ide")
	if !IsManagedPath(oldVersionBin, managedBin) {
		t.Fatalf("expected versioned managed binary to be recognized as managed path")
	}
	if IsManagedPath("/usr/local/bin/orca-ide", managedBin) {
		t.Fatalf("global binary must not be recognized as managed path")
	}
	if IsManagedPath("", managedBin) {
		t.Fatalf("empty path must not be recognized as managed path")
	}
}

func TestIsLinuxSystemOrcaPathCanonicalization(t *testing.T) {
	blocked := []string{
		"/usr/bin/orca",
		"/usr/bin/./orca",
		"/usr/bin//orca",
		"/usr/bin/orca/",
		"/usr/local/../bin/orca",
		"/bin/orca",
		"/bin/./orca",
		`\usr\bin\.\orca`,
	}
	for _, p := range blocked {
		if !isLinuxSystemOrcaPath(p) {
			t.Errorf("isLinuxSystemOrcaPath(%q) = false, want true", p)
		}
	}

	allowed := []string{
		"/usr/bin/orca-ide",
		"/usr/local/bin/orca",
		"/home/user/.local/bin/orca-ide",
		"",
	}
	for _, p := range allowed {
		if isLinuxSystemOrcaPath(p) {
			t.Errorf("isLinuxSystemOrcaPath(%q) = true, want false", p)
		}
	}
}

func TestResolveBareOrcaOnLinuxRequiresPositiveHelpCheck(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	bareOrca := filepath.Join(root, "opt", "orca")
	orcaIde := filepath.Join(root, "opt", "orca-ide")
	createFakeExecutable(t, bareOrca, "fake-elf")
	createFakeExecutable(t, orcaIde, "fake-elf")

	t.Run("bare orca with GNOME-style version 46.1 rejected when help lacks Stably markers", func(t *testing.T) {
		runner := &funcRunner{
			fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
				if len(args) == 1 && args[0] == "--version" {
					return []byte("46.1\n"), nil, 0, nil
				}
				if len(args) == 1 && args[0] == "--help" {
					return []byte("Usage: orca [OPTION...]\n  -r, --replace\n"), nil, 0, nil
				}
				return nil, nil, 1, errors.New("unexpected args")
			},
		}
		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: filepath.Join(root, "managed"),
			Runner:     runner,
		}
		res, err := p.Resolve(ctx, bareOrca, false)
		if err == nil || res.Source != SourceNone {
			t.Fatalf("expected bare orca with non-Stably --help to be rejected, got res=%+v err=%v", res, err)
		}
		calls := runner.recordedCalls()
		if len(calls) != 2 || calls[0].args[0] != "--version" || calls[1].args[0] != "--help" {
			t.Fatalf("expected --version followed by --help, got %+v", calls)
		}
	})

	t.Run("bare orca accepted when help confirms Stably Orca CLI", func(t *testing.T) {
		runner := &funcRunner{
			fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
				if len(args) == 1 && args[0] == "--version" {
					return []byte("1.4.329\n"), nil, 0, nil
				}
				if len(args) == 1 && args[0] == "--help" {
					return []byte("Usage: orca <command>\nCommands:\n  environment  Manage remote environments\n  bot          Manage bots\n"), nil, 0, nil
				}
				return nil, nil, 1, errors.New("unexpected args")
			},
		}
		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: filepath.Join(root, "managed"),
			Runner:     runner,
		}
		res, err := p.Resolve(ctx, bareOrca, false)
		if err != nil || res.Source != SourceCustom || res.BinPath != bareOrca || res.Version != "1.4.329" {
			t.Fatalf("expected bare Stably orca to be accepted, got res=%+v err=%v", res, err)
		}
		calls := runner.recordedCalls()
		if len(calls) != 2 || calls[0].args[0] != "--version" || calls[1].args[0] != "--help" {
			t.Fatalf("expected --version followed by --help, got %+v", calls)
		}
	})

	t.Run("orca-ide stays fast with --version only", func(t *testing.T) {
		runner := &funcRunner{
			fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
				if len(args) == 1 && args[0] == "--version" {
					return []byte("orca-ide 1.4.329\n"), nil, 0, nil
				}
				t.Errorf("unexpected extra invocation for orca-ide: %v", args)
				return nil, nil, 1, errors.New("unexpected")
			},
		}
		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: filepath.Join(root, "managed"),
			Runner:     runner,
		}
		res, err := p.Resolve(ctx, orcaIde, false)
		if err != nil || res.Source != SourceCustom {
			t.Fatalf("expected orca-ide to succeed, got res=%+v err=%v", res, err)
		}
		if len(runner.recordedCalls()) != 1 {
			t.Fatalf("expected 1 runner call (--version only) for orca-ide, got %+v", runner.recordedCalls())
		}
	})
}

func TestResolveStrictCustomPrecedenceNoSilentFallback(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	pathDir := filepath.Join(root, "pathbin")
	globalBin := filepath.Join(pathDir, "orca-ide")
	managedDir := filepath.Join(home, ".local", "share", "cardputer-orca-bot", "orca")
	managedBin := filepath.Join(managedDir, "current", "bin", "orca-ide")
	createFakeExecutable(t, globalBin, "global")
	createFakeExecutable(t, managedBin, "managed")

	runner := &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			if filepath.Clean(name) == filepath.Clean(globalBin) {
				return []byte("orca-ide 1.5.0\n"), nil, 0, nil
			}
			if filepath.Clean(name) == filepath.Clean(managedBin) {
				return []byte("orca-ide 1.4.0\n"), nil, 0, nil
			}
			return nil, []byte("no such file"), 127, errors.New("exec failed")
		},
	}

	p := &DefaultProvisioner{
		GOOS:       "linux",
		GOARCH:     "arm64",
		HomeDir:    home,
		ManagedDir: managedDir,
		PathEnv:    pathDir,
		Runner:     runner,
	}

	// Non-explicit custom path in config.json / Settings that fails MUST return SourceNone + error,
	// NEVER silently fall back to global or managed CLI, while preserving managed metadata.
	for _, badBin := range []string{filepath.Join(root, "missing", "orca-ide"), "typo-orca-cli"} {
		res, err := p.Resolve(ctx, badBin, false)
		if err == nil {
			t.Fatalf("Resolve(%q, false) expected error, got nil (res=%+v)", badBin, res)
		}
		if res.Source != SourceNone || res.BinPath != "" {
			t.Fatalf("Resolve(%q, false) must return SourceNone with empty BinPath, got %+v", badBin, res)
		}
		if !res.ManagedInstalled || res.ManagedPath != managedBin || !res.CanAutoInstall {
			t.Fatalf("Resolve(%q, false) lost metadata: %+v", badBin, res)
		}
	}

	// Clearing orca_bin to "" restores auto-detect (global -> managed).
	res, err := p.Resolve(ctx, "", false)
	if err != nil || res.Source != SourceGlobal || res.BinPath != globalBin {
		t.Fatalf("Resolve(\"\", false) = %+v (err=%v), want SourceGlobal", res, err)
	}
}

func TestInstallEnforcesMaxArchiveSizeCap(t *testing.T) {
	ctx := context.Background()
	payload := bytes.Repeat([]byte("Z"), 8*1024)
	archiveBytes, archiveSHA := buildTestTarGz(t, []tarEntry{
		{name: "top/bin/orca-ide", body: payload, mode: 0o755},
	})
	limit := int64(len(archiveBytes) - 1)
	if limit < 1 {
		t.Fatalf("unexpected tiny archive size: %d", len(archiveBytes))
	}

	for _, tc := range []struct {
		name              string
		sendContentLength bool
	}{
		{name: "with Content-Length header", sendContentLength: true},
		{name: "chunked without Content-Length", sendContentLength: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			managedDir := filepath.Join(root, "managed")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/" + ChecksumsFilename:
					_, _ = fmt.Fprintf(w, "%s  orca-server-linux-arm64.tar.gz\n", archiveSHA)
				case "/orca-server-linux-arm64.tar.gz":
					if tc.sendContentLength {
						w.Header().Set("Content-Length", fmt.Sprintf("%d", len(archiveBytes)))
					} else {
						w.Header().Set("Transfer-Encoding", "chunked")
					}
					w.WriteHeader(http.StatusOK)
					if fl, ok := w.(http.Flusher); ok && !tc.sendContentLength {
						fl.Flush()
					}
					_, _ = w.Write(archiveBytes)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			p := &DefaultProvisioner{
				GOOS:            "linux",
				GOARCH:          "arm64",
				HomeDir:         filepath.Join(root, "home"),
				ManagedDir:      managedDir,
				HTTPClient:      srv.Client(),
				Runner:          &funcRunner{},
				MaxArchiveBytes: limit,
			}

			_, err := p.Install(ctx, InstallOptions{ReleaseBaseURL: srv.URL}, nil)
			if err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed size") {
				t.Fatalf("expected max archive size error, got %v", err)
			}
			assertNoStagingDirs(t, managedDir)
		})
	}
}

func TestExtractTarGzTypeRegPreExistingSymlinkAndHardlinkParentSafety(t *testing.T) {
	ctx := context.Background()

	t.Run("TypeReg removes pre-existing symlink instead of writing through it", func(t *testing.T) {
		root := t.TempDir()
		destDir := filepath.Join(root, "dest")
		if err := os.MkdirAll(filepath.Join(destDir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		victimFile := filepath.Join(root, "victim.txt")
		if err := os.WriteFile(victimFile, []byte("original-secret"), 0o644); err != nil {
			t.Fatal(err)
		}
		symlinkPath := filepath.Join(destDir, "bin", "orca-ide")
		if err := os.Symlink(victimFile, symlinkPath); err != nil {
			t.Skipf("os.Symlink unavailable on this platform/privilege level: %v", err)
		}

		archiveBytes, _ := buildTestTarGz(t, []tarEntry{
			{name: "top/bin/orca-ide", body: []byte("new-binary"), mode: 0o755},
		})
		archivePath := filepath.Join(root, "test.tar.gz")
		if err := os.WriteFile(archivePath, archiveBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		if err := extractTarGzStripOne(ctx, archivePath, destDir); err != nil {
			t.Fatalf("extractTarGzStripOne failed: %v", err)
		}

		// Victim file outside destDir MUST remain untouched.
		gotVictim, err := os.ReadFile(victimFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotVictim) != "original-secret" {
			t.Fatalf("pre-existing symlink target was overwritten: got %q", string(gotVictim))
		}
		// Extracted path must now be a regular file, not a symlink.
		info, err := os.Lstat(symlinkPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("extracted entry is still a symlink")
		}
		gotBin, err := os.ReadFile(symlinkPath)
		if err != nil || string(gotBin) != "new-binary" {
			t.Fatalf("extracted file content = %q (err=%v), want new-binary", string(gotBin), err)
		}
	})

	t.Run("TypeLink rejects hardlink target with symlink parent directory", func(t *testing.T) {
		root := t.TempDir()
		destDir := filepath.Join(root, "dest")
		outsideDir := filepath.Join(root, "outside")
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("secret"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, filepath.Join(destDir, "linkdir")); err != nil {
			t.Skipf("os.Symlink unavailable on this platform/privilege level: %v", err)
		}

		archiveBytes, _ := buildTestTarGz(t, []tarEntry{
			{name: "top/stolen.txt", typeflag: tar.TypeLink, linkname: "top/linkdir/secret.txt"},
		})
		archivePath := filepath.Join(root, "hardlink.tar.gz")
		if err := os.WriteFile(archivePath, archiveBytes, 0o600); err != nil {
			t.Fatal(err)
		}

		err := extractTarGzStripOne(ctx, archivePath, destDir)
		if err == nil || !strings.Contains(err.Error(), "unsafe symlink directory") {
			t.Fatalf("expected symlink parent escape error for hardlink, got %v", err)
		}
	})

	t.Run("TypeReg replaces existing regular file and refuses overwriting existing directory", func(t *testing.T) {
		root := t.TempDir()
		destDir := filepath.Join(root, "dest")
		if err := os.MkdirAll(filepath.Join(destDir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		existingFile := filepath.Join(destDir, "bin", "orca-ide")
		if err := os.WriteFile(existingFile, []byte("old"), 0o444); err != nil {
			t.Fatal(err)
		}

		archiveBytes, _ := buildTestTarGz(t, []tarEntry{
			{name: "top/bin/orca-ide", body: []byte("fresh"), mode: 0o755},
		})
		archivePath := filepath.Join(root, "replace.tar.gz")
		if err := os.WriteFile(archivePath, archiveBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := extractTarGzStripOne(ctx, archivePath, destDir); err != nil {
			t.Fatalf("extractTarGzStripOne replacing existing file failed: %v", err)
		}
		got, err := os.ReadFile(existingFile)
		if err != nil || string(got) != "fresh" {
			t.Fatalf("got %q (err=%v), want fresh", string(got), err)
		}

		// Attempting to overwrite an existing directory with a regular file must fail.
		dirConflictArchive, _ := buildTestTarGz(t, []tarEntry{
			{name: "top/bin", body: []byte("not-a-dir"), mode: 0o644},
		})
		dirConflictPath := filepath.Join(root, "dirconflict.tar.gz")
		if err := os.WriteFile(dirConflictPath, dirConflictArchive, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := extractTarGzStripOne(ctx, dirConflictPath, destDir); err == nil || !strings.Contains(err.Error(), "cannot overwrite directory") {
			t.Fatalf("expected directory overwrite error, got %v", err)
		}
	})
}

func newDualProxyOriginServers(t *testing.T, archiveName string, archiveBytes []byte, archiveSHA string, requiredAuth string) (originSrv *httptest.Server, proxySrv *httptest.Server, proxyPaths func() []string, originHits *atomic.Int32) {
	t.Helper()

	originHits = &atomic.Int32{}
	originSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originHits.Add(1)
		switch r.URL.Path {
		case "/" + ChecksumsFilename:
			_, _ = fmt.Fprintf(w, "%s  %s\n", archiveSHA, archiveName)
		case "/" + archiveName:
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(archiveBytes)))
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))

	var mu sync.Mutex
	var recorded []string

	proxySrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requiredAuth != "" {
			wantHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(requiredAuth))
			if r.Header.Get("Proxy-Authorization") != wantHeader {
				w.Header().Set("Proxy-Authenticate", `Basic realm="test-proxy"`)
				http.Error(w, "proxy auth required", http.StatusProxyAuthRequired)
				return
			}
		}

		mu.Lock()
		recorded = append(recorded, r.URL.Path)
		mu.Unlock()

		// Forward the proxied HTTP request to the real origin release httptest server.
		forwardReq, err := http.NewRequestWithContext(r.Context(), r.Method, originSrv.URL+r.URL.Path, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		resp, err := originSrv.Client().Do(forwardReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))

	proxyPaths = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), recorded...)
	}
	return originSrv, proxySrv, proxyPaths, originHits
}

func newTestSmokeRunner() *funcRunner {
	return &funcRunner{
		fn: func(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
			if len(args) == 1 && args[0] == "--version" && strings.HasSuffix(filepath.ToSlash(name), "/bin/orca-ide") {
				return []byte("orca-ide 1.6.0-proxy\n"), nil, 0, nil
			}
			return nil, []byte("unexpected"), 1, nil
		},
	}
}

func setEnvUpperClearLower(t *testing.T, upperKey, value string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Setenv(strings.ToLower(upperKey), "")
	}
	t.Setenv(upperKey, value)
}

func TestInstallGlobalHTTPProxyPolicy(t *testing.T) {
	ctx := context.Background()
	archiveName := "orca-server-linux-arm64.tar.gz"
	archiveBytes, archiveSHA := buildTestTarGz(t, []tarEntry{
		{name: "orca-top/bin/orca-ide", body: []byte("#!/bin/sh\necho 1.6.0-proxy\n"), mode: 0o755},
	})

	t.Run("disabled proxy follows environment HTTP_PROXY", func(t *testing.T) {
		originSrv, proxySrv, proxyPaths, originHits := newDualProxyOriginServers(t, archiveName, archiveBytes, archiveSHA, "")
		defer originSrv.Close()
		defer proxySrv.Close()

		setEnvUpperClearLower(t, "HTTP_PROXY", proxySrv.URL)
		setEnvUpperClearLower(t, "NO_PROXY", "")

		root := t.TempDir()
		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: filepath.Join(root, "managed"),
			Runner:     newTestSmokeRunner(),
		}

		res, err := p.Install(ctx, InstallOptions{
			ReleaseBaseURL:   "http://releases.example.test",
			HTTPProxyEnabled: false,
			HTTPProxy:        "http://127.0.0.1:1", // ignored because disabled
		}, nil)
		if err != nil {
			t.Fatalf("Install with disabled proxy following env HTTP_PROXY failed: %v", err)
		}
		if res.Source != SourceManaged || res.Version != "orca-ide 1.6.0-proxy" {
			t.Fatalf("unexpected resolution: %+v", res)
		}
		gotPaths := proxyPaths()
		if len(gotPaths) != 2 || gotPaths[0] != "/"+ChecksumsFilename || gotPaths[1] != "/"+archiveName {
			t.Fatalf("expected checksums + archive via env proxy, got %v", gotPaths)
		}
		if originHits.Load() != 2 {
			t.Fatalf("origin hits = %d, want 2", originHits.Load())
		}
	})

	t.Run("enabled proxy routes checksums and archive with Basic Auth and bare host:port", func(t *testing.T) {
		originSrv, proxySrv, proxyPaths, originHits := newDualProxyOriginServers(t, archiveName, archiveBytes, archiveSHA, "alice:s3cr3tPass")
		defer originSrv.Close()
		defer proxySrv.Close()

		// Clear env proxy to prove routing comes strictly from InstallOptions.
		setEnvUpperClearLower(t, "HTTP_PROXY", "")
		setEnvUpperClearLower(t, "NO_PROXY", "")

		parsedProxy, err := url.Parse(proxySrv.URL)
		if err != nil {
			t.Fatal(err)
		}
		// Pass bare user:pass@host:port to verify normalization too.
		bareAuthProxy := "alice:s3cr3tPass@" + parsedProxy.Host

		root := t.TempDir()
		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: filepath.Join(root, "managed"),
			Runner:     newTestSmokeRunner(),
		}

		res, err := p.Install(ctx, InstallOptions{
			ReleaseBaseURL:   "http://releases.example.test",
			HTTPProxyEnabled: true,
			HTTPProxy:        bareAuthProxy,
		}, nil)
		if err != nil {
			t.Fatalf("Install via authenticated proxy failed: %v", err)
		}
		if res.Source != SourceManaged || res.Version != "orca-ide 1.6.0-proxy" {
			t.Fatalf("unexpected resolution: %+v", res)
		}
		gotPaths := proxyPaths()
		if len(gotPaths) != 2 || gotPaths[0] != "/"+ChecksumsFilename || gotPaths[1] != "/"+archiveName {
			t.Fatalf("expected checksums + archive via authenticated proxy, got %v", gotPaths)
		}
		if originHits.Load() != 2 {
			t.Fatalf("origin hits = %d, want 2", originHits.Load())
		}
	})

	t.Run("enabled proxy automatically bypasses loopback NO_PROXY hosts", func(t *testing.T) {
		originSrv, proxySrv, proxyPaths, originHits := newDualProxyOriginServers(t, archiveName, archiveBytes, archiveSHA, "")
		defer originSrv.Close()
		defer proxySrv.Close()

		setEnvUpperClearLower(t, "NO_PROXY", "internal.corp")

		root := t.TempDir()
		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: filepath.Join(root, "managed"),
			Runner:     newTestSmokeRunner(),
		}

		// originSrv.URL is http://127.0.0.1:<port>, which must bypass the enabled proxy.
		res, err := p.Install(ctx, InstallOptions{
			ReleaseBaseURL:   originSrv.URL,
			HTTPProxyEnabled: true,
			HTTPProxy:        proxySrv.URL,
		}, nil)
		if err != nil {
			t.Fatalf("Install against loopback origin with enabled proxy failed: %v", err)
		}
		if res.Source != SourceManaged {
			t.Fatalf("unexpected resolution: %+v", res)
		}
		if got := proxyPaths(); len(got) != 0 {
			t.Fatalf("loopback origin should bypass proxy, but proxy received: %v", got)
		}
		if originHits.Load() != 2 {
			t.Fatalf("origin hits = %d, want 2 direct hits", originHits.Load())
		}
	})

	t.Run("unreachable proxy fails explicitly without falling back to direct and masks password", func(t *testing.T) {
		originSrv, _, _, originHits := newDualProxyOriginServers(t, archiveName, archiveBytes, archiveSHA, "")
		defer originSrv.Close()

		// Reserve and immediately close a local TCP port to guarantee an unreachable proxy address.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		originParsed, err := url.Parse(originSrv.URL)
		if err != nil {
			t.Fatal(err)
		}

		// Custom transport whose DialContext would successfully route releases.example.test
		// to originSrv if direct fallback ever happened, and verifies custom transport preservation.
		var dialedAddrs []string
		var dialMu sync.Mutex
		customTransport := &http.Transport{
			ResponseHeaderTimeout: 5 * time.Second,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialMu.Lock()
				dialedAddrs = append(dialedAddrs, addr)
				dialMu.Unlock()
				if strings.HasPrefix(addr, "releases.example.test:") {
					return (&net.Dialer{}).DialContext(ctx, network, originParsed.Host)
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		}
		customClient := &http.Client{Transport: customTransport}

		setEnvUpperClearLower(t, "NO_PROXY", "")

		root := t.TempDir()
		managedDir := filepath.Join(root, "managed")
		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: managedDir,
			HTTPClient: customClient,
			Runner:     newTestSmokeRunner(),
		}

		_, err = p.Install(ctx, InstallOptions{
			ReleaseBaseURL:   "http://releases.example.test",
			HTTPProxyEnabled: true,
			HTTPProxy:        "http://bob:verySecretPw99@" + closedAddr,
		}, nil)
		if err == nil {
			t.Fatal("expected error when proxy is unreachable, got nil (possible silent direct fallback!)")
		}
		if originHits.Load() != 0 {
			t.Fatalf("unreachable proxy fell back to direct origin (%d hits)", originHits.Load())
		}
		if strings.Contains(err.Error(), "verySecretPw99") {
			t.Fatalf("unreachable proxy error leaked password: %v", err)
		}
		if !strings.Contains(err.Error(), "http://bob:***@"+closedAddr) {
			t.Fatalf("expected error to mention masked proxy URL, got: %v", err)
		}
		// Custom DialContext must have been preserved on the cloned transport and dialed closedAddr.
		dialMu.Lock()
		dialedCopy := append([]string(nil), dialedAddrs...)
		dialMu.Unlock()
		if len(dialedCopy) == 0 || dialedCopy[0] != closedAddr {
			t.Fatalf("expected cloned custom transport DialContext to dial %s, got %v", closedAddr, dialedCopy)
		}
		// Original customTransport.Proxy must remain unmutated (nil).
		if customTransport.Proxy != nil {
			t.Fatalf("Install mutated caller's original HTTPClient Transport.Proxy")
		}
		assertNoStagingDirs(t, managedDir)
	})

	t.Run("invalid enabled proxy fails fast with masked password before staging or network", func(t *testing.T) {
		root := t.TempDir()
		managedDir := filepath.Join(root, "managed")
		p := &DefaultProvisioner{
			GOOS:       "linux",
			GOARCH:     "arm64",
			HomeDir:    filepath.Join(root, "home"),
			ManagedDir: managedDir,
			Runner:     newTestSmokeRunner(),
		}

		_, err := p.Install(ctx, InstallOptions{
			ReleaseBaseURL:   "http://releases.example.test",
			HTTPProxyEnabled: true,
			HTTPProxy:        "socks5://alice:hiddenSecret42@127.0.0.1:1080",
		}, nil)
		if err == nil {
			t.Fatal("expected error for invalid socks5 proxy, got nil")
		}
		if strings.Contains(err.Error(), "hiddenSecret42") {
			t.Fatalf("invalid proxy error leaked password: %v", err)
		}
		if !strings.Contains(err.Error(), "socks5://alice:***@127.0.0.1:1080") {
			t.Fatalf("invalid proxy error should contain masked proxy URL, got: %v", err)
		}
		if _, statErr := os.Stat(managedDir); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("invalid proxy should fail before creating managedDir, statErr=%v", statErr)
		}

		// Empty enabled proxy also fails fast.
		_, err = p.Install(ctx, InstallOptions{
			ReleaseBaseURL:   "http://releases.example.test",
			HTTPProxyEnabled: true,
			HTTPProxy:        "   ",
		}, nil)
		if err == nil {
			t.Fatal("expected error for empty enabled proxy, got nil")
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type errReadCloser struct {
	err error
}

func (e errReadCloser) Read([]byte) (int, error) { return 0, e.err }
func (e errReadCloser) Close() error             { return nil }

func TestDownloadArchiveSanitizesStreamReadErrors(t *testing.T) {
	const rawProxy = "http://alice:streamSecret77@10.0.0.5:8080"
	const maskedProxy = "http://alice:***@10.0.0.5:8080"

	httpCfg := installHTTPConfig{
		client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: 1024,
					Body: errReadCloser{
						err: errors.New("proxy tunnel reset via " + rawProxy + ": unexpected EOF"),
					},
				}, nil
			}),
		},
		rawProxy:    rawProxy,
		maskedProxy: maskedProxy,
	}

	p := &DefaultProvisioner{
		GOOS:       "linux",
		GOARCH:     "arm64",
		HomeDir:    t.TempDir(),
		ManagedDir: filepath.Join(t.TempDir(), "managed"),
	}
	dest := filepath.Join(t.TempDir(), "archive.tar.gz")
	_, _, _, err := p.downloadArchive(context.Background(), httpCfg, "http://releases.example.test/orca.tar.gz", dest, nil)
	if err == nil {
		t.Fatal("expected stream read error, got nil")
	}
	if strings.Contains(err.Error(), "streamSecret77") {
		t.Fatalf("downloadArchive leaked proxy password on stream read error: %v", err)
	}
	if !strings.Contains(err.Error(), maskedProxy) {
		t.Fatalf("expected masked proxy URL in stream read error, got: %v", err)
	}
}
