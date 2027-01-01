package orca

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/wuji/cardputer-orca-bot/internal/config"
)

const (
	// ChecksumsFilename is the upstream SHA-256 manifest published alongside release archives.
	ChecksumsFilename = "orca-server-sha256sums.txt"

	progressMinBytes       = 64 * 1024
	progressMinInterval    = 100 * time.Millisecond
	maxChecksumsBytes      = 1 << 20   // 1 MiB
	defaultMaxArchiveBytes = 512 << 20 // 512 MiB
)

// CLISource indicates where the resolved Orca CLI binary comes from.
type CLISource string

const (
	SourceNone    CLISource = "none"
	SourceCustom  CLISource = "custom"
	SourceGlobal  CLISource = "global"
	SourceManaged CLISource = "managed"
)

// InstallStage identifies the active phase of Managed Orca CLI provisioning.
type InstallStage string

const (
	StageChecksums InstallStage = "checksums"
	StageDownload  InstallStage = "download"
	StageVerify    InstallStage = "verify"
	StageExtract   InstallStage = "extract"
	StageSmokeTest InstallStage = "smoke_test"
	StageActivate  InstallStage = "activate"
)

// InstallProgress reports incremental provisioning status to callers.
type InstallProgress struct {
	Stage      InstallStage
	Message    string
	Downloaded int64
	Total      int64
}

// Resolution describes the active Orca CLI discovery result and platform capability.
type Resolution struct {
	Source            CLISource
	BinPath           string
	Version           string
	ManagedPath       string
	ManagedInstalled  bool
	CanAutoInstall    bool
	UnsupportedReason string
}

// InstallOptions configures Managed Orca CLI installation or update.
type InstallOptions struct {
	ReleaseBaseURL   string
	HTTPProxyEnabled bool
	HTTPProxy        string
}

// Provisioner resolves, installs, updates, and uninstalls Managed Orca CLI.
type Provisioner interface {
	Resolve(ctx context.Context, configuredBin string, explicitOverride bool) (Resolution, error)
	Install(ctx context.Context, opts InstallOptions, onProgress func(InstallProgress)) (Resolution, error)
	Uninstall(ctx context.Context) error
}

// DefaultProvisioner implements Provisioner using pure Go standard libraries.
type DefaultProvisioner struct {
	GOOS            string
	GOARCH          string
	HomeDir         string
	ManagedDir      string
	PathEnv         string
	HTTPClient      *http.Client
	Runner          CommandRunner
	LookPath        func(file string) (string, error)
	MaxArchiveBytes int64
}

// NewDefaultProvisioner constructs a DefaultProvisioner configured for the host environment.
func NewDefaultProvisioner() *DefaultProvisioner {
	home, _ := os.UserHomeDir()
	return &DefaultProvisioner{
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
		HomeDir:    home,
		ManagedDir: defaultManagedDir(home),
		PathEnv:    os.Getenv("PATH"),
		HTTPClient: newDefaultHTTPClient(),
		Runner:     ExecRunner{},
	}
}

func newDefaultHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = proxyFromEnvironment
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{
		Transport: transport,
	}
}

func defaultManagedDir(home string) string {
	home = strings.TrimSpace(home)
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", config.AppDirName, "orca")
}

func (p *DefaultProvisioner) goos() string {
	if strings.TrimSpace(p.GOOS) != "" {
		return strings.ToLower(strings.TrimSpace(p.GOOS))
	}
	return runtime.GOOS
}

func (p *DefaultProvisioner) goarch() string {
	if strings.TrimSpace(p.GOARCH) != "" {
		return strings.ToLower(strings.TrimSpace(p.GOARCH))
	}
	return runtime.GOARCH
}

func (p *DefaultProvisioner) homeDir() string {
	if strings.TrimSpace(p.HomeDir) != "" {
		return strings.TrimSpace(p.HomeDir)
	}
	home, _ := os.UserHomeDir()
	return home
}

func (p *DefaultProvisioner) managedDir() (string, error) {
	if strings.TrimSpace(p.ManagedDir) != "" {
		return filepath.Clean(strings.TrimSpace(p.ManagedDir)), nil
	}
	home := p.homeDir()
	if home == "" {
		return "", errors.New("could not resolve home directory for managed Orca CLI")
	}
	return defaultManagedDir(home), nil
}

func (p *DefaultProvisioner) runner() CommandRunner {
	if p.Runner != nil {
		return p.Runner
	}
	return ExecRunner{}
}

func (p *DefaultProvisioner) httpClient() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return newDefaultHTTPClient()
}

type installHTTPConfig struct {
	client      *http.Client
	rawProxy    string
	maskedProxy string
	noProxy     string
}

func (p *DefaultProvisioner) httpClientForInstall(opts InstallOptions) (installHTTPConfig, error) {
	base := p.httpClient()
	if !opts.HTTPProxyEnabled {
		return installHTTPConfig{client: base}, nil
	}

	normalized, parsedProxy, err := validateEnabledProxy(opts.HTTPProxy)
	if err != nil {
		return installHTTPConfig{}, err
	}

	mergedNoProxy := mergeLoopbackNoProxy(extractNoProxyFromEnv(os.Environ())...)
	proxyFn := makeProxyFunc(parsedProxy, mergedNoProxy)

	clientCopy := *base
	var transport *http.Transport
	switch tr := base.Transport.(type) {
	case nil:
		transport = http.DefaultTransport.(*http.Transport).Clone()
	case *http.Transport:
		transport = tr.Clone()
	default:
		transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	transport.Proxy = proxyFn
	clientCopy.Transport = transport

	return installHTTPConfig{
		client:      &clientCopy,
		rawProxy:    normalized,
		maskedProxy: config.MaskProxyURL(normalized),
		noProxy:     mergedNoProxy,
	}, nil
}

func (p *DefaultProvisioner) maxArchiveBytes() int64 {
	if p.MaxArchiveBytes > 0 {
		return p.MaxArchiveBytes
	}
	return defaultMaxArchiveBytes
}

func managedBinaryPath(managedDir string) string {
	if strings.TrimSpace(managedDir) == "" {
		return ""
	}
	return filepath.Join(managedDir, "current", "bin", "orca-ide")
}

// IsManagedPath reports whether binPath points to or resides inside the Managed Orca CLI root
// inferred from managedBinPath (<managedDir>/current/bin/orca-ide).
func IsManagedPath(binPath, managedBinPath string) bool {
	binPath = strings.TrimSpace(binPath)
	managedBinPath = strings.TrimSpace(managedBinPath)
	if binPath == "" || managedBinPath == "" {
		return false
	}
	managedRoot := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Clean(managedBinPath))))
	if managedRoot == "" || managedRoot == "." {
		return false
	}
	return isPathWithin(filepath.Clean(binPath), managedRoot)
}

func archiveNameForPlatform(goos, goarch string) (string, bool, string) {
	if goos != "linux" {
		return "", false, fmt.Sprintf("automatic install supports linux/arm64 and linux/amd64 only (current: %s/%s)", goos, goarch)
	}
	switch goarch {
	case "arm64":
		return "orca-server-linux-arm64.tar.gz", true, ""
	case "amd64":
		return "orca-server-linux-x64.tar.gz", true, ""
	default:
		return "", false, fmt.Sprintf("automatic install supports linux/arm64 and linux/amd64 only (current: %s/%s)", goos, goarch)
	}
}

// Resolve discovers the active Orca CLI according to precedence:
// 1. Explicit override or custom configured binary path
// 2. Global Orca CLI (Linux: orca-ide on PATH / $HOME/.local/bin/orca-ide; Windows: orca on PATH)
// 3. Managed Orca CLI (<ManagedDir>/current/bin/orca-ide)
func (p *DefaultProvisioner) Resolve(ctx context.Context, configuredBin string, explicitOverride bool) (Resolution, error) {
	goos := p.goos()
	goarch := p.goarch()
	_, canAuto, unsupportedReason := archiveNameForPlatform(goos, goarch)

	managedDir, _ := p.managedDir()
	managedBin := managedBinaryPath(managedDir)
	managedInstalled := managedBin != "" && isExecutableFile(managedBin)

	res := Resolution{
		Source:            SourceNone,
		ManagedPath:       managedBin,
		ManagedInstalled:  managedInstalled,
		CanAutoInstall:    canAuto,
		UnsupportedReason: unsupportedReason,
	}

	cfgBin := strings.TrimSpace(configuredBin)
	isCustom := false
	if explicitOverride {
		isCustom = cfgBin != ""
	} else if cfgBin != "" && cfgBin != "orca" {
		// Treat empty and legacy default "orca" as auto-detect when not explicitly overridden.
		// On Linux this prevents blindly executing GNOME's /usr/bin/orca.
		isCustom = true
	}

	// Step 1: explicit override or custom configured path.
	// Strict precedence: never silently fall through to global/managed CLI when a custom
	// binary is configured and fails resolution or verification.
	if isCustom {
		candidate := cfgBin
		if !hasPathSeparator(candidate) {
			found, ok := p.findOnPath(candidate, goos)
			if !ok {
				return res, fmt.Errorf("configured Orca CLI %q not found on PATH", cfgBin)
			}
			candidate = found
		}

		version, err := p.verifyBinary(ctx, candidate, goos, explicitOverride)
		if err != nil {
			return res, fmt.Errorf("configured Orca CLI %q failed verification: %w", cfgBin, err)
		}
		res.Source = SourceCustom
		res.BinPath = candidate
		res.Version = version
		return res, nil
	}

	// Step 2: global Orca CLI.
	for _, candidate := range p.globalCandidates(goos) {
		if managedDir != "" && isPathWithin(candidate, managedDir) {
			continue
		}
		version, err := p.verifyBinary(ctx, candidate, goos, false)
		if err == nil {
			res.Source = SourceGlobal
			res.BinPath = candidate
			res.Version = version
			return res, nil
		}
	}

	// Step 3: Managed Orca CLI.
	if managedInstalled {
		version, err := p.verifyBinary(ctx, managedBin, goos, false)
		if err == nil {
			res.Source = SourceManaged
			res.BinPath = managedBin
			res.Version = version
			return res, nil
		}
	}

	return res, nil
}

func (p *DefaultProvisioner) globalCandidates(goos string) []string {
	var candidates []string
	seen := make(map[string]struct{})
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		candidates = append(candidates, clean)
	}

	switch goos {
	case "linux":
		// Prefer orca-ide exclusively on Linux to avoid GNOME /usr/bin/orca.
		if found, ok := p.findOnPath("orca-ide", goos); ok {
			add(found)
		}
		if home := p.homeDir(); home != "" {
			localBin := filepath.Join(home, ".local", "bin", "orca-ide")
			if isExecutableFile(localBin) {
				add(localBin)
			}
		}
	case "windows":
		for _, name := range []string{"orca", "orca-ide"} {
			if found, ok := p.findOnPath(name, goos); ok {
				add(found)
			}
		}
	default:
		for _, name := range []string{"orca-ide", "orca"} {
			if found, ok := p.findOnPath(name, goos); ok {
				add(found)
			}
		}
		if home := p.homeDir(); home != "" {
			localBin := filepath.Join(home, ".local", "bin", "orca-ide")
			if isExecutableFile(localBin) {
				add(localBin)
			}
		}
	}

	return candidates
}

func (p *DefaultProvisioner) findOnPath(name, goos string) (string, bool) {
	if p.LookPath != nil {
		found, err := p.LookPath(name)
		if err == nil && strings.TrimSpace(found) != "" {
			return found, true
		}
		return "", false
	}

	dirs := splitPathList(p.PathEnv, goos)
	if len(dirs) == 0 {
		return "", false
	}

	names := []string{name}
	if goos == "windows" && !strings.Contains(strings.ToLower(name), ".") {
		names = []string{name + ".exe", name + ".cmd", name}
	}

	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		for _, candidateName := range names {
			full := filepath.Join(dir, candidateName)
			if isExecutableFile(full) {
				return full, true
			}
		}
	}
	return "", false
}

func splitPathList(pathEnv, targetGOOS string) []string {
	pathEnv = strings.TrimSpace(pathEnv)
	if pathEnv == "" {
		return nil
	}
	if runtime.GOOS == "windows" {
		if strings.Contains(pathEnv, ";") {
			return filterNonEmpty(strings.Split(pathEnv, ";"))
		}
		if targetGOOS != "windows" && strings.Contains(pathEnv, ":") && !isWindowsDrivePath(pathEnv) {
			return filterNonEmpty(strings.Split(pathEnv, ":"))
		}
		return []string{pathEnv}
	}
	return filterNonEmpty(filepath.SplitList(pathEnv))
}

func isWindowsDrivePath(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	return len(p) == 2 || p[2] == '\\' || p[2] == '/'
}

func filterNonEmpty(items []string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func hasPathSeparator(p string) bool {
	return strings.Contains(p, "/") || strings.Contains(p, "\\")
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func isLinuxSystemOrcaPath(rawPath string) bool {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return false
	}
	normalized := path.Clean(strings.ReplaceAll(trimmed, "\\", "/"))
	if normalized == "/usr/bin/orca" || normalized == "/bin/orca" {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
		resNorm := path.Clean(strings.ReplaceAll(resolved, "\\", "/"))
		if resNorm == "/usr/bin/orca" || resNorm == "/bin/orca" {
			return true
		}
	}
	return false
}

func isBareOrcaBinaryName(binPath string) bool {
	trimmed := strings.TrimSpace(binPath)
	if trimmed == "" {
		return false
	}
	base := path.Base(path.Clean(strings.ReplaceAll(trimmed, "\\", "/")))
	return strings.EqualFold(base, "orca")
}

func isStablyOrcaHelpOutput(stdout, stderr string) bool {
	if isGNOMEOrcaOutput(stdout, stderr) {
		return false
	}
	combined := strings.ToLower(stdout + "\n" + stderr)
	return strings.Contains(combined, "orca") && strings.Contains(combined, "environment")
}

func isGNOMEOrcaScript(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	if n == 0 {
		return false
	}
	head := strings.ToLower(string(buf[:n]))
	if !strings.HasPrefix(head, "#!") {
		return false
	}
	return strings.Contains(head, "python") &&
		(strings.Contains(head, "orca") || strings.Contains(head, "pyatspi") || strings.Contains(head, "gnome"))
}

func isGNOMEOrcaOutput(stdout, stderr string) bool {
	combined := strings.ToLower(stdout + "\n" + stderr)
	markers := []string{
		"gnome",
		"screen reader",
		"at-spi",
		"pyatspi",
		"accessibility",
		"speech-dispatcher",
	}
	for _, m := range markers {
		if strings.Contains(combined, m) {
			return true
		}
	}
	return false
}

func (p *DefaultProvisioner) verifyBinary(ctx context.Context, binPath, goos string, explicitOverride bool) (string, error) {
	if goos == "linux" {
		if isLinuxSystemOrcaPath(binPath) {
			if !explicitOverride || isGNOMEOrcaScript(binPath) {
				return "", fmt.Errorf("refusing to invoke Linux system binary %q (possible GNOME Orca screen reader)", binPath)
			}
		}
		if isGNOMEOrcaScript(binPath) {
			return "", fmt.Errorf("refusing to invoke %q (detected GNOME Orca screen reader script)", binPath)
		}
	}

	stdout, stderr, exitCode, err := p.runner().Run(ctx, binPath, "--version")
	if err != nil {
		return "", err
	}
	if exitCode != 0 {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(stdout))
		}
		return "", fmt.Errorf("%s --version exited with code %d: %s", binPath, exitCode, msg)
	}
	if isGNOMEOrcaOutput(string(stdout), string(stderr)) {
		return "", fmt.Errorf("%s appears to be GNOME Orca screen reader, not Orca CLI", binPath)
	}

	version := firstNonEmptyLine(string(stdout))
	if version == "" {
		version = firstNonEmptyLine(string(stderr))
	}
	if version == "" {
		return "", fmt.Errorf("%s --version produced empty output", binPath)
	}

	// On Linux, GNOME's screen reader `orca --version` often prints a bare version (e.g. "46.1").
	// For bare `orca` binaries (not `orca-ide`), positively confirm Stably Orca CLI via `--help`.
	if goos == "linux" && isBareOrcaBinaryName(binPath) {
		helpOut, helpErr, helpCode, err := p.runner().Run(ctx, binPath, "--help")
		if err != nil {
			return "", fmt.Errorf("%s --help failed: %w", binPath, err)
		}
		if helpCode != 0 {
			msg := strings.TrimSpace(string(helpErr))
			if msg == "" {
				msg = strings.TrimSpace(string(helpOut))
			}
			return "", fmt.Errorf("%s --help exited with code %d: %s", binPath, helpCode, msg)
		}
		if !isStablyOrcaHelpOutput(string(helpOut), string(helpErr)) {
			return "", fmt.Errorf("%s --help did not confirm Stably Orca CLI (possible GNOME Orca screen reader)", binPath)
		}
	}
	return version, nil
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

// Install downloads, SHA-256 verifies, extracts, smoke-tests, and atomically activates
// Managed Orca CLI in the app-private managed directory.
func (p *DefaultProvisioner) Install(ctx context.Context, opts InstallOptions, onProgress func(InstallProgress)) (Resolution, error) {
	goos := p.goos()
	goarch := p.goarch()
	archiveName, canAuto, unsupportedReason := archiveNameForPlatform(goos, goarch)
	if !canAuto {
		return Resolution{
			Source:            SourceNone,
			CanAutoInstall:    false,
			UnsupportedReason: unsupportedReason,
		}, errors.New(unsupportedReason)
	}

	if err := ctx.Err(); err != nil {
		return Resolution{}, err
	}

	httpCfg, err := p.httpClientForInstall(opts)
	if err != nil {
		return Resolution{}, err
	}

	managedDir, err := p.managedDir()
	if err != nil {
		return Resolution{}, err
	}
	if err := validateManagedDir(managedDir, p.homeDir()); err != nil {
		return Resolution{}, err
	}

	baseURL := config.NormalizeReleaseBaseURL(opts.ReleaseBaseURL)
	report := func(stage InstallStage, msg string, downloaded, total int64) {
		if onProgress != nil {
			onProgress(InstallProgress{
				Stage:      stage,
				Message:    msg,
				Downloaded: downloaded,
				Total:      total,
			})
		}
	}

	if err := os.MkdirAll(managedDir, 0o755); err != nil {
		return Resolution{}, fmt.Errorf("create managed directory %s: %w", managedDir, err)
	}
	stagingDir, err := os.MkdirTemp(managedDir, ".staging-*")
	if err != nil {
		return Resolution{}, fmt.Errorf("create staging directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(stagingDir)
	}()

	// Stage 1: fetch and parse SHA-256 checksums.
	report(StageChecksums, "Fetching SHA-256 checksums...", 0, -1)
	checksumsURL := baseURL + "/" + ChecksumsFilename
	expectedSHA, err := p.fetchExpectedChecksum(ctx, httpCfg, checksumsURL, archiveName)
	if err != nil {
		return Resolution{}, err
	}

	// Stage 2: stream archive to staging file while computing SHA-256.
	archiveURL := baseURL + "/" + archiveName
	archivePath := filepath.Join(stagingDir, archiveName)
	report(StageDownload, fmt.Sprintf("Downloading %s...", archiveName), 0, -1)
	actualSHA, downloaded, total, err := p.downloadArchive(ctx, httpCfg, archiveURL, archivePath, func(dl, tot int64) {
		report(StageDownload, fmt.Sprintf("Downloading %s...", archiveName), dl, tot)
	})
	if err != nil {
		return Resolution{}, err
	}

	// Stage 3: verify SHA-256 digest.
	report(StageVerify, "Verifying SHA-256 checksum...", downloaded, total)
	if !strings.EqualFold(actualSHA, expectedSHA) {
		return Resolution{}, fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", archiveName, expectedSHA, actualSHA)
	}

	// Stage 4: safely extract archive into staging directory (--strip-components=1).
	report(StageExtract, "Extracting archive...", downloaded, total)
	extractDir := filepath.Join(stagingDir, "unpacked")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return Resolution{}, fmt.Errorf("create unpack directory: %w", err)
	}
	if err := extractTarGzStripOne(ctx, archivePath, extractDir); err != nil {
		return Resolution{}, fmt.Errorf("extract %s: %w", archiveName, err)
	}

	// Stage 5: smoke-test extracted bin/orca-ide before activation.
	stagedBin := filepath.Join(extractDir, "bin", "orca-ide")
	if !isExecutableFile(stagedBin) {
		return Resolution{}, errors.New("extracted archive does not contain executable bin/orca-ide")
	}
	report(StageSmokeTest, "Validating extracted Orca CLI...", downloaded, total)
	version, err := p.verifyBinary(ctx, stagedBin, goos, false)
	if err != nil {
		return Resolution{}, fmt.Errorf("smoke test failed for extracted Orca CLI: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return Resolution{}, err
	}

	// Stage 6: atomically promote extracted version into <ManagedDir>/current.
	report(StageActivate, "Activating Managed Orca CLI...", downloaded, total)
	if err := activateManagedVersion(managedDir, extractDir); err != nil {
		return Resolution{}, fmt.Errorf("activate Managed Orca CLI: %w", err)
	}

	managedBin := managedBinaryPath(managedDir)
	return Resolution{
		Source:           SourceManaged,
		BinPath:          managedBin,
		Version:          version,
		ManagedPath:      managedBin,
		ManagedInstalled: true,
		CanAutoInstall:   true,
	}, nil
}

func (p *DefaultProvisioner) fetchExpectedChecksum(ctx context.Context, httpCfg installHTTPConfig, checksumsURL, archiveName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return "", fmt.Errorf("build checksums request: %w", err)
	}
	usedProxy := httpCfg.maskedProxy != "" && !shouldBypassNoProxy(req.URL, httpCfg.noProxy)
	resp, err := httpCfg.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		err = sanitizeProxyError(err, httpCfg.rawProxy)
		if usedProxy {
			return "", fmt.Errorf("fetch checksums %s via proxy %s: %w", checksumsURL, httpCfg.maskedProxy, err)
		}
		return "", fmt.Errorf("fetch checksums %s: %w", checksumsURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if usedProxy {
			return "", fmt.Errorf("fetch checksums %s via proxy %s: unexpected HTTP status %d", checksumsURL, httpCfg.maskedProxy, resp.StatusCode)
		}
		return "", fmt.Errorf("fetch checksums %s: unexpected HTTP status %d", checksumsURL, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumsBytes))
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		err = sanitizeProxyError(err, httpCfg.rawProxy)
		return "", fmt.Errorf("read checksums %s: %w", checksumsURL, err)
	}

	digest, ok := parseSHA256Sums(string(body), archiveName)
	if !ok {
		return "", fmt.Errorf("checksum entry for %s not found in %s", archiveName, ChecksumsFilename)
	}
	return digest, nil
}

func parseSHA256Sums(content, targetFile string) (string, bool) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		if !isValidSHA256Hex(digest) {
			continue
		}
		// Reconstruct filename after the digest (preserving optional '*' prefix or './').
		rest := strings.TrimSpace(line[len(fields[0]):])
		rest = strings.TrimPrefix(rest, "*")
		rest = strings.TrimPrefix(rest, "./")
		if rest == targetFile {
			return digest, true
		}
	}
	return "", false
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (p *DefaultProvisioner) downloadArchive(
	ctx context.Context,
	httpCfg installHTTPConfig,
	archiveURL string,
	destPath string,
	onBytes func(downloaded, total int64),
) (shaHex string, downloaded int64, total int64, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return "", 0, -1, fmt.Errorf("build download request: %w", err)
	}
	usedProxy := httpCfg.maskedProxy != "" && !shouldBypassNoProxy(req.URL, httpCfg.noProxy)
	resp, err := httpCfg.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, -1, ctx.Err()
		}
		err = sanitizeProxyError(err, httpCfg.rawProxy)
		if usedProxy {
			return "", 0, -1, fmt.Errorf("download %s via proxy %s: %w", archiveURL, httpCfg.maskedProxy, err)
		}
		return "", 0, -1, fmt.Errorf("download %s: %w", archiveURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if usedProxy {
			return "", 0, -1, fmt.Errorf("download %s via proxy %s: unexpected HTTP status %d", archiveURL, httpCfg.maskedProxy, resp.StatusCode)
		}
		return "", 0, -1, fmt.Errorf("download %s: unexpected HTTP status %d", archiveURL, resp.StatusCode)
	}

	total = resp.ContentLength
	maxBytes := p.maxArchiveBytes()
	if total > maxBytes {
		return "", 0, total, fmt.Errorf("archive %s exceeds maximum allowed size (%d > %d bytes)", archiveURL, total, maxBytes)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, total, fmt.Errorf("create staging archive file: %w", err)
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()

	hasher := sha256.New()
	limitedBody := io.LimitReader(resp.Body, maxBytes+1)
	buf := make([]byte, 32*1024)
	lastReportBytes := int64(0)
	lastReportTime := time.Now()
	if onBytes != nil {
		onBytes(0, total)
	}

	for {
		if err := ctx.Err(); err != nil {
			return "", downloaded, total, err
		}

		n, readErr := limitedBody.Read(buf)
		if n > 0 {
			if downloaded+int64(n) > maxBytes {
				return "", downloaded, total, fmt.Errorf("archive %s exceeds maximum allowed size (%d bytes)", archiveURL, maxBytes)
			}
			chunk := buf[:n]
			if _, werr := f.Write(chunk); werr != nil {
				return "", downloaded, total, fmt.Errorf("write staging archive: %w", werr)
			}
			_, _ = hasher.Write(chunk)
			downloaded += int64(n)

			if onBytes != nil && (downloaded-lastReportBytes >= progressMinBytes || time.Since(lastReportTime) >= progressMinInterval) {
				onBytes(downloaded, total)
				lastReportBytes = downloaded
				lastReportTime = time.Now()
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if ctx.Err() != nil {
				return "", downloaded, total, ctx.Err()
			}
			return "", downloaded, total, fmt.Errorf("read download stream %s: %w", archiveURL, readErr)
		}
	}

	if err := f.Close(); err != nil {
		f = nil
		return "", downloaded, total, fmt.Errorf("close staging archive: %w", err)
	}
	f = nil

	if onBytes != nil && downloaded != lastReportBytes {
		onBytes(downloaded, total)
	}
	return hex.EncodeToString(hasher.Sum(nil)), downloaded, total, nil
}

func extractTarGzStripOne(ctx context.Context, archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("open gzip stream: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(destDir)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar entry: %w", err)
		}

		switch hdr.Typeflag {
		case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		}

		relPath, skip, err := stripAndValidateTarPath(hdr.Name)
		if err != nil {
			return err
		}
		if skip {
			continue
		}

		targetPath := filepath.Join(cleanDest, relPath)
		if !isPathWithin(targetPath, cleanDest) {
			return fmt.Errorf("unsafe tar path %q escapes destination", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := ensureNoSymlinkParentEscape(cleanDest, filepath.Dir(targetPath)); err != nil {
				return err
			}
			if err := os.MkdirAll(targetPath, sanitizeDirMode(hdr.Mode)); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			parent := filepath.Dir(targetPath)
			if err := ensureNoSymlinkParentEscape(cleanDest, parent); err != nil {
				return err
			}
			if err := os.MkdirAll(parent, 0o755); err != nil {
				return err
			}
			if info, statErr := os.Lstat(targetPath); statErr == nil {
				if info.IsDir() {
					return fmt.Errorf("cannot overwrite directory %q with regular file", relPath)
				}
				if err := os.Remove(targetPath); err != nil {
					return fmt.Errorf("remove existing entry %q: %w", relPath, err)
				}
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return statErr
			}
			mode := sanitizeFileMode(hdr.Mode)
			out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			if err := copyWithContext(ctx, out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			_ = os.Chmod(targetPath, mode)
		case tar.TypeSymlink:
			if err := validateSymlinkTarget(cleanDest, targetPath, hdr.Linkname); err != nil {
				return err
			}
			parent := filepath.Dir(targetPath)
			if err := ensureNoSymlinkParentEscape(cleanDest, parent); err != nil {
				return err
			}
			if err := os.MkdirAll(parent, 0o755); err != nil {
				return err
			}
			_ = os.Remove(targetPath)
			if err := os.Symlink(hdr.Linkname, targetPath); err != nil {
				return fmt.Errorf("create symlink %s -> %s: %w", relPath, hdr.Linkname, err)
			}
		case tar.TypeLink:
			linkRel, linkSkip, err := stripAndValidateTarPath(hdr.Linkname)
			if err != nil || linkSkip {
				return fmt.Errorf("unsafe hardlink target %q", hdr.Linkname)
			}
			linkTarget := filepath.Join(cleanDest, linkRel)
			if !isPathWithin(linkTarget, cleanDest) {
				return fmt.Errorf("unsafe hardlink target %q escapes destination", hdr.Linkname)
			}
			if err := ensureNoSymlinkParentEscape(cleanDest, filepath.Dir(linkTarget)); err != nil {
				return err
			}
			parent := filepath.Dir(targetPath)
			if err := ensureNoSymlinkParentEscape(cleanDest, parent); err != nil {
				return err
			}
			if err := os.MkdirAll(parent, 0o755); err != nil {
				return err
			}
			_ = os.Remove(targetPath)
			if err := os.Link(linkTarget, targetPath); err != nil {
				return fmt.Errorf("create hardlink %s -> %s: %w", relPath, linkRel, err)
			}
		default:
			return fmt.Errorf("unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
		}
	}
	return nil
}

func stripAndValidateTarPath(rawName string) (relPath string, skip bool, err error) {
	if rawName == "" || strings.ContainsRune(rawName, '\x00') {
		return "", false, fmt.Errorf("invalid tar entry path %q", rawName)
	}
	if strings.HasPrefix(rawName, "/") || strings.HasPrefix(rawName, "\\") {
		return "", false, fmt.Errorf("unsafe absolute tar path %q", rawName)
	}
	if strings.Contains(rawName, "\\") {
		return "", false, fmt.Errorf("unsafe backslash in tar path %q", rawName)
	}
	if len(rawName) >= 2 && rawName[1] == ':' {
		return "", false, fmt.Errorf("unsafe drive-prefixed tar path %q", rawName)
	}

	rawParts := strings.Split(rawName, "/")
	parts := make([]string, 0, len(rawParts))
	for _, seg := range rawParts {
		if seg == ".." {
			return "", false, fmt.Errorf("unsafe path traversal in tar entry %q", rawName)
		}
		if seg == "" || seg == "." {
			continue
		}
		parts = append(parts, seg)
	}

	// Strip top-level component (--strip-components=1).
	if len(parts) <= 1 {
		return "", true, nil
	}
	return filepath.Join(parts[1:]...), false, nil
}

func validateSymlinkTarget(destRoot, linkPath, linkTarget string) error {
	if linkTarget == "" || strings.ContainsRune(linkTarget, '\x00') {
		return fmt.Errorf("invalid symlink target %q", linkTarget)
	}
	if strings.HasPrefix(linkTarget, "/") || strings.HasPrefix(linkTarget, "\\") || filepath.IsAbs(linkTarget) {
		return fmt.Errorf("unsafe absolute symlink target %q", linkTarget)
	}
	if strings.Contains(linkTarget, "\\") {
		return fmt.Errorf("unsafe backslash in symlink target %q", linkTarget)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(linkTarget)))
	if !isPathWithin(resolved, destRoot) {
		return fmt.Errorf("unsafe symlink %q -> %q escapes destination", linkPath, linkTarget)
	}
	return nil
}

func ensureNoSymlinkParentEscape(destRoot, dir string) error {
	rel, err := filepath.Rel(destRoot, dir)
	if err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	cur := destRoot
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe symlink directory component %q during extraction", cur)
		}
	}
	return nil
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) error {
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return nil
			}
			return rerr
		}
	}
}

func sanitizeDirMode(raw int64) os.FileMode {
	mode := os.FileMode(raw) & 0o777
	mode |= 0o700
	return mode
}

func sanitizeFileMode(raw int64) os.FileMode {
	mode := os.FileMode(raw) & 0o777
	mode |= 0o600
	return mode
}

func activateManagedVersion(managedDir, extractDir string) error {
	versionsDir := filepath.Join(managedDir, "versions")
	if err := os.MkdirAll(versionsDir, 0o755); err != nil {
		return fmt.Errorf("create versions dir: %w", err)
	}

	slot := fmt.Sprintf("v-%d", time.Now().UTC().UnixNano())
	versionDir := filepath.Join(versionsDir, slot)
	if err := os.Rename(extractDir, versionDir); err != nil {
		return fmt.Errorf("move staged version into place: %w", err)
	}

	currentPath := filepath.Join(managedDir, "current")
	if runtime.GOOS != "windows" {
		relTarget := filepath.Join("versions", slot)
		tmpLink := filepath.Join(managedDir, ".current-tmp-"+slot)
		_ = os.Remove(tmpLink)
		if err := os.Symlink(relTarget, tmpLink); err != nil {
			_ = os.RemoveAll(versionDir)
			return fmt.Errorf("create temp current symlink: %w", err)
		}
		if err := os.Rename(tmpLink, currentPath); err != nil {
			_ = os.Remove(tmpLink)
			_ = os.RemoveAll(versionDir)
			return fmt.Errorf("atomically swap current symlink: %w", err)
		}
		cleanupOldVersions(versionsDir, slot)
		return nil
	}

	// Windows fallback (unprivileged Windows may disallow os.Symlink):
	// swap directories with rollback to preserve any existing working version on failure.
	backupPath := filepath.Join(managedDir, ".current-prev-"+slot)
	hasBackup := false
	if _, err := os.Lstat(currentPath); err == nil {
		if err := os.Rename(currentPath, backupPath); err != nil {
			_ = os.RemoveAll(versionDir)
			return fmt.Errorf("backup previous current dir: %w", err)
		}
		hasBackup = true
	}

	if err := os.Rename(versionDir, currentPath); err != nil {
		if hasBackup {
			_ = os.Rename(backupPath, currentPath)
		}
		_ = os.RemoveAll(versionDir)
		return fmt.Errorf("promote new current dir: %w", err)
	}
	if hasBackup {
		_ = os.RemoveAll(backupPath)
	}
	cleanupOldVersions(versionsDir, "")
	return nil
}

func cleanupOldVersions(versionsDir, keepSlot string) {
	entries, err := os.ReadDir(versionsDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if keepSlot != "" && entry.Name() == keepSlot {
			continue
		}
		_ = os.RemoveAll(filepath.Join(versionsDir, entry.Name()))
	}
}

// Uninstall deletes only the app-private Managed Orca CLI directory.
// It is idempotent when the directory is already absent and never touches
// global binaries or Orca pairing/config directories.
func (p *DefaultProvisioner) Uninstall(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	managedDir, err := p.managedDir()
	if err != nil {
		return err
	}
	if err := validateManagedDir(managedDir, p.homeDir()); err != nil {
		return err
	}
	if _, err := os.Lstat(managedDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat managed directory %s: %w", managedDir, err)
	}
	if err := os.RemoveAll(managedDir); err != nil {
		return fmt.Errorf("remove managed directory %s: %w", managedDir, err)
	}
	return nil
}

func validateManagedDir(managedDir, homeDir string) error {
	managedDir = strings.TrimSpace(managedDir)
	if managedDir == "" {
		return errors.New("managed directory path is empty")
	}
	clean := filepath.Clean(managedDir)
	if !filepath.IsAbs(clean) {
		return fmt.Errorf("managed directory %q must be an absolute path", managedDir)
	}
	if filepath.Dir(clean) == clean {
		return fmt.Errorf("refusing to operate on root directory %q", clean)
	}
	if strings.TrimSpace(homeDir) != "" {
		cleanHome := filepath.Clean(strings.TrimSpace(homeDir))
		if pathsEqual(clean, cleanHome) || isPathWithin(cleanHome, clean) {
			return fmt.Errorf("refusing to operate on home directory or ancestor %q", clean)
		}
	}
	return nil
}

func isPathWithin(target, base string) bool {
	cleanBase := filepath.Clean(base)
	cleanTarget := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		cleanBase = strings.ToLower(cleanBase)
		cleanTarget = strings.ToLower(cleanTarget)
	}
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

func pathsEqual(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}
