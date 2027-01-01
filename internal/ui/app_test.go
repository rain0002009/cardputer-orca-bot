package ui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wuji/cardputer-orca-bot/internal/camera"
	"github.com/wuji/cardputer-orca-bot/internal/config"
	"github.com/wuji/cardputer-orca-bot/internal/input"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

func TestAppNavigationChatSendAndSettings(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	font := render.NewBuiltinFont()
	svc := orca.NewDemoClient(0)

	app := NewApp(svc, cfg, cfgPath, font)
	if err := app.LoadInitialSync(ctx); err != nil {
		t.Fatalf("LoadInitialSync: %v", err)
	}
	if len(app.items) < 2 {
		t.Fatalf("expected demo items >= 2, got %d", len(app.items))
	}

	// CP0_keys.md: 'x' acts as Down in non-text-input Home view
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyRune, Rune: 'x'}})
	if app.itemIdx != 1 {
		t.Fatalf("itemIdx after 'x' = %d, want 1", app.itemIdx)
	}
	// 'f' acts as Up
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyRune, Rune: 'f'}})
	if app.itemIdx != 0 {
		t.Fatalf("itemIdx after 'f' = %d, want 0", app.itemIdx)
	}

	// Enter opens chat view and loads messages asynchronously
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEnter}})
	if app.View() != ViewChat {
		t.Fatalf("view = %v, want ViewChat", app.View())
	}
	select {
	case res := <-app.Results():
		app.HandleAsyncResult(res)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for chat read")
	}
	initialCount := len(app.messages)
	if initialCount == 0 {
		t.Fatal("expected initial messages to load")
	}

	// Commit text via extensible EventTextCommit (future voice/IME path) and send
	app.HandleEvent(ctx, input.Event{Kind: input.EventTextCommit, Text: "测试发送"})
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEnter}})
	select {
	case res := <-app.Results():
		app.HandleAsyncResult(res)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for send_done")
	}
	if len(app.messages) < initialCount+2 {
		t.Fatalf("expected user + assistant messages appended, got %d (was %d)", len(app.messages), initialCount)
	}

	// F1 opens Settings/Help, Tab switches to Config, Right increments FontSize and persists config
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyF1}})
	if app.View() != ViewSettings || app.settingsTab != 1 {
		t.Fatalf("expected ViewSettings help tab, got view=%v tab=%d", app.View(), app.settingsTab)
	}
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyTab}})
	if app.settingsTab != 0 {
		t.Fatalf("expected config tab 0, got %d", app.settingsTab)
	}
	// Move to FontSize (index 3) and increment
	for i := 0; i < 3; i++ {
		app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyDown}})
	}
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyRight}})
	loadedCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loadedCfg.FontSize != 13 {
		t.Fatalf("saved FontSize = %d, want 13", loadedCfg.FontSize)
	}

	// ESC returns to Chat, ESC again returns to Home
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEscape}})
	if app.View() != ViewChat {
		t.Fatalf("expected ViewChat after closing settings, got %v", app.View())
	}
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEscape}})
	if app.View() != ViewHome {
		t.Fatalf("expected ViewHome after ESC from chat, got %v", app.View())
	}

	// Open Pair view with '5', enter name & code, submit
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyRune, Rune: '5'}})
	if app.View() != ViewPair {
		t.Fatalf("expected ViewPair, got %v", app.View())
	}
	app.HandleEvent(ctx, input.Event{Kind: input.EventTextCommit, Text: "new-node"})
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyTab}})
	app.HandleEvent(ctx, input.Event{Kind: input.EventTextCommit, Text: "orca://pair?code=demo"})
	app.HandleEvent(ctx, input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyEnter}})
	select {
	case res := <-app.Results():
		app.HandleAsyncResult(res)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pair result")
	}
	if app.View() != ViewHome || app.CurrentEnv() != "new-node" {
		t.Fatalf("expected Home on new-node after pairing, got view=%v env=%q", app.View(), app.CurrentEnv())
	}
}

func TestRenderScreenshotsProducesExact320x170PNGs(t *testing.T) {
	dir := t.TempDir()
	paths, err := RenderScreenshots(dir, "")
	if err != nil {
		t.Fatalf("RenderScreenshots failed: %v", err)
	}
	if len(paths) != 3 {
		t.Fatalf("got %d screenshots, want 3", len(paths))
	}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			t.Fatalf("open %s: %v", p, err)
		}
		cfg, err := png.DecodeConfig(f)
		f.Close()
		if err != nil {
			t.Fatalf("decode %s: %v", p, err)
		}
		if cfg.Width != 320 || cfg.Height != 170 {
			t.Errorf("%s dimensions = %dx%d, want 320x170", p, cfg.Width, cfg.Height)
		}
	}
}

// --- Fake seams for Managed Orca CLI UI behavior tests ---

type fakeProvisioner struct {
	mu           sync.Mutex
	resolveFn    func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error)
	installFn    func(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error)
	uninstallFn  func(ctx context.Context) error
	resolveCalls int
	installCalls int
	uninstCalls  int
	lastOpts     orca.InstallOptions
}

func (f *fakeProvisioner) Resolve(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
	f.mu.Lock()
	f.resolveCalls++
	fn := f.resolveFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, configuredBin, explicitOverride)
	}
	return orca.Resolution{Source: orca.SourceNone, CanAutoInstall: true}, nil
}

func (f *fakeProvisioner) Install(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error) {
	f.mu.Lock()
	f.installCalls++
	f.lastOpts = opts
	fn := f.installFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, opts, onProgress)
	}
	return orca.Resolution{}, errors.New("not configured")
}

func (f *fakeProvisioner) Uninstall(ctx context.Context) error {
	f.mu.Lock()
	f.uninstCalls++
	fn := f.uninstallFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

type fakeService struct {
	mu          sync.Mutex
	envs        []orca.Environment
	envErr      error
	botsByEn    map[string][]orca.Bot
	chats       map[string][]orca.Chat
	botErrEn    map[string]error
	calls       int
	lastAddName string
	lastAddCode string
}

func (s *fakeService) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *fakeService) ListEnvironments(ctx context.Context) ([]orca.Environment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	out := make([]orca.Environment, len(s.envs))
	copy(out, s.envs)
	return out, s.envErr
}

func (s *fakeService) AddEnvironment(ctx context.Context, name, pairingCode string) (*orca.Environment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.lastAddName = name
	s.lastAddCode = pairingCode
	env := orca.Environment{ID: name, Name: name, HostPlatform: "linux"}
	s.envs = append(s.envs, env)
	return &env, nil
}

func (s *fakeService) ListBots(ctx context.Context, env string) ([]orca.Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if err := s.botErrEn[env]; err != nil {
		return nil, err
	}
	return append([]orca.Bot(nil), s.botsByEn[env]...), nil
}

func (s *fakeService) ListChats(ctx context.Context, env, botName string) ([]orca.Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return append([]orca.Chat(nil), s.chats[env+"/"+botName]...), nil
}

func (s *fakeService) ReadMessages(ctx context.Context, env, sessionID string, limit int) (*orca.Transcript, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return &orca.Transcript{SessionID: sessionID}, nil
}

func (s *fakeService) SendMessage(ctx context.Context, env, sessionID, text string) (*orca.SendResult, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return &orca.SendResult{RequestID: "req-1", Accepted: true}, nil
}

func (s *fakeService) WaitRequest(ctx context.Context, env, requestID string, timeoutSec int) (*orca.WaitResult, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return &orca.WaitResult{Status: "done"}, nil
}

func waitAsyncKind(t *testing.T, app *App, wantKind string) asyncResult {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case res := <-app.Results():
			app.HandleAsyncResult(res)
			if res.kind == wantKind {
				return res
			}
		case <-deadline:
			t.Fatalf("timed out waiting for asyncResult kind=%q", wantKind)
		}
	}
}

func keyEvent(code input.KeyCode) input.Event {
	return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: code}}
}

func runeEvent(r rune) input.Event {
	return input.Event{Kind: input.EventKey, Key: input.KeyEvent{Code: input.KeyRune, Rune: r}}
}

func moveToSettingKey(t *testing.T, ctx context.Context, app *App, key string) {
	t.Helper()
	target := settingsIndexByKey(key)
	if settingsSchema[target].key != key {
		t.Fatalf("unknown settings key %q", key)
	}
	for app.settingsIdx < target {
		app.HandleEvent(ctx, keyEvent(input.KeyDown))
	}
	for app.settingsIdx > target {
		app.HandleEvent(ctx, keyEvent(input.KeyUp))
	}
	if app.settingsIdx != target {
		t.Fatalf("settingsIdx = %d, want %d (%s)", app.settingsIdx, target, key)
	}
}

func TestInstallFlowZeroRemoteEnvsRoutesToPairAndUnpairedHome(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	font := render.NewBuiltinFont()

	svc := &fakeService{
		envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
		botErrEn: map[string]error{
			"local": errors.New("local orca daemon not running"),
		},
	}

	const managedBin = "/home/user/.local/share/cardputer-orca-bot/orca/current/bin/orca-ide"
	var (
		mu       sync.Mutex
		boundBin string
	)
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			return orca.Resolution{
				Source:         orca.SourceNone,
				ManagedPath:    managedBin,
				CanAutoInstall: true,
			}, nil
		},
		installFn: func(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error) {
			onProgress(orca.InstallProgress{Stage: orca.StageChecksums, Message: "Fetching checksums", Total: -1})
			onProgress(orca.InstallProgress{Stage: orca.StageDownload, Message: "Downloading", Downloaded: 30 * 1024 * 1024, Total: 75 * 1024 * 1024})
			onProgress(orca.InstallProgress{Stage: orca.StageActivate, Message: "Activating", Downloaded: 75 * 1024 * 1024, Total: 75 * 1024 * 1024})
			return orca.Resolution{
				Source:           orca.SourceManaged,
				BinPath:          managedBin,
				Version:          "orca-ide 1.4.329",
				ManagedPath:      managedBin,
				ManagedInstalled: true,
				CanAutoInstall:   true,
			}, nil
		},
	}

	app := NewApp(svc, cfg, cfgPath, font)
	app.SetProvisioner(prov, false, func(bin string) {
		mu.Lock()
		boundBin = bin
		mu.Unlock()
	})

	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "resolve_missing")
	if app.View() != ViewInstall {
		t.Fatalf("view = %v, want ViewInstall", app.View())
	}

	// Press Enter to start installation
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if !app.installMode {
		t.Fatal("expected installMode=true after pressing Enter on ViewInstall")
	}

	var sawProgress bool
	deadline := time.After(3 * time.Second)
	for {
		select {
		case res := <-app.Results():
			app.HandleAsyncResult(res)
			if res.kind == "install_progress" {
				sawProgress = true
			}
			if res.kind == "install_done" {
				goto doneInstall
			}
		case <-deadline:
			t.Fatal("timed out waiting for install_done")
		}
	}
doneInstall:
	if !sawProgress {
		t.Error("expected at least one install_progress event during install")
	}
	mu.Lock()
	gotBin := boundBin
	mu.Unlock()
	if gotBin != managedBin {
		t.Fatalf("boundBin = %q, want %q", gotBin, managedBin)
	}
	if app.View() != ViewPair {
		t.Fatalf("view after install with 0 remote envs = %v, want ViewPair", app.View())
	}
	if app.statusError {
		t.Fatalf("expected non-error onboarding status in ViewPair, got error=%q", app.statusText)
	}

	// Press ESC from ViewPair -> calm unpaired Home view (not red connection error)
	app.HandleEvent(ctx, keyEvent(input.KeyEscape))
	if app.View() != ViewHome {
		t.Fatalf("view after ESC from ViewPair = %v, want ViewHome", app.View())
	}
	if app.statusError {
		t.Fatalf("expected non-error unpaired Home state, got error=%q", app.statusText)
	}
	if !app.isUnpairedHome() {
		t.Fatal("expected isUnpairedHome() == true when 0 remote envs and CLI is ready")
	}
	canvas := render.NewCanvas()
	app.Render(canvas)
}

func TestInstallFlowWithExistingRemoteEnvsSelectsFirstRemote(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	font := render.NewBuiltinFont()

	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "e1", Name: "my-server", HostPlatform: "linux"},
			{ID: "e2", Name: "office-mac", HostPlatform: "darwin"},
		},
		botErrEn: map[string]error{
			"local": errors.New("no local runtime"),
		},
		botsByEn: map[string][]orca.Bot{
			"my-server": {{Name: "ops-bot", Agent: "claude"}},
		},
		chats: map[string][]orca.Chat{
			"my-server/ops-bot": {{ID: "c1", Title: "Home", Home: true}},
		},
	}

	const managedBin = "/home/user/.local/share/cardputer-orca-bot/orca/current/bin/orca-ide"
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			return orca.Resolution{Source: orca.SourceNone, ManagedPath: managedBin, CanAutoInstall: true}, nil
		},
		installFn: func(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error) {
			return orca.Resolution{
				Source:           orca.SourceManaged,
				BinPath:          managedBin,
				Version:          "orca-ide 1.4.329",
				ManagedPath:      managedBin,
				ManagedInstalled: true,
				CanAutoInstall:   true,
			}, nil
		},
	}

	app := NewApp(svc, cfg, cfgPath, font)
	app.SetProvisioner(prov, false, nil)
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "resolve_missing")

	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "install_done")

	if app.View() != ViewHome {
		t.Fatalf("view = %v, want ViewHome", app.View())
	}
	if app.CurrentEnv() != "my-server" {
		t.Fatalf("CurrentEnv = %q, want my-server", app.CurrentEnv())
	}
	if len(app.items) != 1 || app.items[0].BotName != "ops-bot" {
		t.Fatalf("unexpected items loaded: %+v", app.items)
	}
	if app.statusError {
		t.Fatalf("unexpected statusError: %q", app.statusText)
	}
}

func TestStartupPrefersFirstRemoteWhenDefaultLocalUnavailable(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default() // DefaultEnvironment == "local"
	font := render.NewBuiltinFont()

	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "remote-pi", HostPlatform: "linux"},
		},
		botErrEn: map[string]error{
			"local": errors.New("connection refused"),
		},
		botsByEn: map[string][]orca.Bot{
			"remote-pi": {{Name: "dev-bot", Agent: "codex"}},
		},
		chats: map[string][]orca.Chat{
			"remote-pi/dev-bot": {{ID: "chat-1", Title: "Main", Home: true}},
		},
	}

	var bound string
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			return orca.Resolution{
				Source:         orca.SourceGlobal,
				BinPath:        "/usr/local/bin/orca-ide",
				Version:        "orca-ide 1.4.329",
				CanAutoInstall: true,
			}, nil
		},
	}

	app := NewApp(svc, cfg, "", font)
	app.SetProvisioner(prov, false, func(b string) { bound = b })
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	if bound != "/usr/local/bin/orca-ide" {
		t.Fatalf("bound = %q, want /usr/local/bin/orca-ide", bound)
	}
	if app.View() != ViewHome {
		t.Fatalf("view = %v, want ViewHome", app.View())
	}
	if app.CurrentEnv() != "remote-pi" {
		t.Fatalf("CurrentEnv = %q, want remote-pi", app.CurrentEnv())
	}
	if len(app.items) != 1 || app.statusError {
		t.Fatalf("expected 1 item without error, got items=%d err=%v (%q)", len(app.items), app.statusError, app.statusText)
	}
}

func TestInstallCancelRetryAndMirrorEditFromInstallView(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	font := render.NewBuiltinFont()

	svc := &fakeService{
		envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
	}

	startedCh := make(chan struct{}, 1)
	attempt := 0
	const managedBin = "/home/user/.local/share/cardputer-orca-bot/orca/current/bin/orca-ide"
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			return orca.Resolution{Source: orca.SourceNone, ManagedPath: managedBin, CanAutoInstall: true}, nil
		},
		installFn: func(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error) {
			attempt++
			switch attempt {
			case 1:
				// Block until cancelled by ESC
				startedCh <- struct{}{}
				<-ctx.Done()
				return orca.Resolution{}, ctx.Err()
			case 2:
				return orca.Resolution{}, errors.New("network timeout")
			default:
				return orca.Resolution{
					Source:           orca.SourceManaged,
					BinPath:          managedBin,
					Version:          "orca-ide 1.4.329",
					ManagedPath:      managedBin,
					ManagedInstalled: true,
					CanAutoInstall:   true,
				}, nil
			}
		},
	}

	app := NewApp(svc, cfg, cfgPath, font)
	app.SetProvisioner(prov, false, nil)
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "resolve_missing")

	// Open Settings directly from ViewInstall using '7' (auto-focuses HTTP proxy), then move to mirror URL
	app.HandleEvent(ctx, runeEvent('7'))
	if app.View() != ViewSettings || app.settingsTab != 0 {
		t.Fatalf("expected ViewSettings tab 0, got view=%v tab=%d", app.View(), app.settingsTab)
	}
	if settingsSchema[app.settingsIdx].key != "http_proxy_enabled" {
		t.Fatalf("expected 7 from ViewInstall to auto-focus http_proxy_enabled, got %q", settingsSchema[app.settingsIdx].key)
	}
	moveToSettingKey(t, ctx, app, "release_base_url")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if !app.settingsEditing {
		t.Fatal("expected settingsEditing=true on mirror URL item")
	}
	app.settingsInput.SetValue("https://mirror.example.com/orca/")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))

	loadedCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loadedCfg.OrcaReleaseBaseURL != "https://mirror.example.com/orca" {
		t.Fatalf("persisted OrcaReleaseBaseURL = %q, want normalized mirror URL", loadedCfg.OrcaReleaseBaseURL)
	}

	// ESC returns to ViewInstall
	app.HandleEvent(ctx, keyEvent(input.KeyEscape))
	if app.View() != ViewInstall {
		t.Fatalf("view after ESC from Settings = %v, want ViewInstall", app.View())
	}

	// Attempt 1: Start install and cancel mid-flight with ESC
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	select {
	case <-startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for install attempt 1 to start")
	}
	app.HandleEvent(ctx, keyEvent(input.KeyEscape))
	waitAsyncKind(t, app, "install_done")
	if !app.installCancelled || app.installMode || app.View() != ViewInstall {
		t.Fatalf("expected cancelled state on ViewInstall, got cancelled=%v mode=%v view=%v", app.installCancelled, app.installMode, app.View())
	}

	// Attempt 2: Retry -> fails with network error
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "install_done")
	if !app.statusError || !strings.Contains(app.installErr, "network timeout") || app.View() != ViewInstall {
		t.Fatalf("expected retryable error on ViewInstall, got statusError=%v installErr=%q view=%v", app.statusError, app.installErr, app.View())
	}

	// Attempt 3: Retry -> succeeds using configured mirror URL
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "install_done")
	if app.View() != ViewPair {
		t.Fatalf("expected ViewPair after successful retry with 0 remote envs, got %v", app.View())
	}
	prov.mu.Lock()
	gotURL := prov.lastOpts.ReleaseBaseURL
	prov.mu.Unlock()
	if gotURL != "https://mirror.example.com/orca" {
		t.Fatalf("Install received ReleaseBaseURL = %q, want https://mirror.example.com/orca", gotURL)
	}
}

func TestInstallUnsupportedPlatformNoticeAndCustomBinReprobe(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	font := render.NewBuiltinFont()

	svc := &fakeService{
		envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
	}

	var bound string
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			if configuredBin == `C:\tools\orca.exe` {
				return orca.Resolution{
					Source:            orca.SourceCustom,
					BinPath:           configuredBin,
					Version:           "orca 1.4.329",
					CanAutoInstall:    false,
					UnsupportedReason: "automatic install supports linux/arm64 and linux/amd64 only (current: windows/amd64)",
				}, nil
			}
			return orca.Resolution{
				Source:            orca.SourceNone,
				CanAutoInstall:    false,
				UnsupportedReason: "automatic install supports linux/arm64 and linux/amd64 only (current: windows/amd64)",
			}, nil
		},
	}

	app := NewApp(svc, cfg, cfgPath, font)
	app.SetProvisioner(prov, false, func(b string) { bound = b })
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "resolve_missing")

	if app.View() != ViewInstall || app.Resolution().CanAutoInstall {
		t.Fatalf("expected unsupported ViewInstall, got view=%v canAuto=%v", app.View(), app.Resolution().CanAutoInstall)
	}

	// Pressing Enter on unsupported platform must NOT start install
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	prov.mu.Lock()
	calls := prov.installCalls
	prov.mu.Unlock()
	if calls != 0 || app.installMode {
		t.Fatalf("expected 0 install calls on unsupported platform, got %d (mode=%v)", calls, app.installMode)
	}

	// Open Settings ('s'), move to custom Orca CLI (orca_bin), re-probe succeeds -> ESC goes to ViewHome
	app.HandleEvent(ctx, runeEvent('s'))
	if app.View() != ViewSettings {
		t.Fatalf("expected ViewSettings, got %v", app.View())
	}
	moveToSettingKey(t, ctx, app, "orca_bin")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	app.settingsInput.SetValue(`C:\tools\orca.exe`)
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "reprobe_done")

	if bound != `C:\tools\orca.exe` {
		t.Fatalf("bound = %q, want C:\\tools\\orca.exe", bound)
	}
	app.HandleEvent(ctx, keyEvent(input.KeyEscape))
	if app.View() != ViewHome {
		t.Fatalf("expected ViewHome after ESC once custom CLI resolved, got %v", app.View())
	}
}

func TestSettingsUpdateManagedSuccessAndFailureRollback(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	font := render.NewBuiltinFont()

	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "prod", HostPlatform: "linux"},
		},
		botsByEn: map[string][]orca.Bot{
			"prod": {{Name: "alpha", Agent: "claude"}},
		},
		chats: map[string][]orca.Chat{
			"prod/alpha": {{ID: "c1", Title: "Home", Home: true}},
		},
	}

	const managedBin = "/home/user/.local/share/cardputer-orca-bot/orca/current/bin/orca-ide"
	var (
		mu       sync.Mutex
		boundBin string
		failNext = true
	)
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			return orca.Resolution{
				Source:           orca.SourceManaged,
				BinPath:          managedBin,
				Version:          "orca-ide 1.0.0",
				ManagedPath:      managedBin,
				ManagedInstalled: true,
				CanAutoInstall:   true,
			}, nil
		},
		installFn: func(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error) {
			mu.Lock()
			shouldFail := failNext
			mu.Unlock()
			if shouldFail {
				return orca.Resolution{}, errors.New("checksum mismatch")
			}
			return orca.Resolution{
				Source:           orca.SourceManaged,
				BinPath:          managedBin,
				Version:          "orca-ide 2.0.0",
				ManagedPath:      managedBin,
				ManagedInstalled: true,
				CanAutoInstall:   true,
			}, nil
		},
	}

	app := NewApp(svc, cfg, cfgPath, font)
	app.SetProvisioner(prov, false, func(b string) {
		mu.Lock()
		boundBin = b
		mu.Unlock()
	})
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	// Open Settings and scroll to "更新托管 CLI"
	app.HandleEvent(ctx, runeEvent('7'))
	moveToSettingKey(t, ctx, app, "update_managed")
	if settingsSchema[app.settingsIdx].key != "update_managed" {
		t.Fatalf("settingsIdx = %d (%q), want update_managed", app.settingsIdx, settingsSchema[app.settingsIdx].key)
	}

	// Render scrolled Settings to ensure scroll offset updates cleanly
	canvas := render.NewCanvas()
	app.Render(canvas)
	if app.settingsScroll == 0 {
		t.Fatal("expected settingsScroll > 0 when selecting item 7")
	}

	// Failure preserves prior working version and ESC returns to Settings
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "install_done")
	if app.View() != ViewInstall || !app.statusError {
		t.Fatalf("expected error on ViewInstall after failed update, got view=%v err=%v", app.View(), app.statusError)
	}
	if app.Resolution().Version != "orca-ide 1.0.0" {
		t.Fatalf("prior working resolution version altered on failure: got %q", app.Resolution().Version)
	}
	app.HandleEvent(ctx, keyEvent(input.KeyEscape))
	if app.View() != ViewSettings {
		t.Fatalf("expected ESC from failed Settings update to return to ViewSettings, got %v", app.View())
	}

	// Now succeed on manual update
	mu.Lock()
	failNext = false
	boundBin = ""
	mu.Unlock()

	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "install_done")
	if app.View() != ViewSettings {
		t.Fatalf("expected return to ViewSettings after successful update, got %v", app.View())
	}
	if app.statusError {
		t.Fatalf("unexpected error status after successful update: %q", app.statusText)
	}
	if app.Resolution().Version != "orca-ide 2.0.0" {
		t.Fatalf("updated version = %q, want orca-ide 2.0.0", app.Resolution().Version)
	}
	mu.Lock()
	gotBound := boundBin
	mu.Unlock()
	if gotBound != managedBin {
		t.Fatalf("expected client rebind on update, got %q", gotBound)
	}
}

func TestSettingsUninstallGlobalNoOpConfirmAndReprobe(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()

	// Subtest 1: Global-only (no managed copy) -> no-op without confirm dialog
	t.Run("GlobalOnlyNoOp", func(t *testing.T) {
		svc := &fakeService{
			envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
		}
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				return orca.Resolution{
					Source:           orca.SourceGlobal,
					BinPath:          "/usr/local/bin/orca-ide",
					ManagedInstalled: false,
					CanAutoInstall:   true,
				}, nil
			},
		}
		app := NewApp(svc, config.Default(), "", font)
		app.SetProvisioner(prov, false, nil)
		app.StartInitialLoad(ctx)
		waitAsyncKind(t, app, "init")

		app.HandleEvent(ctx, runeEvent('7'))
		moveToSettingKey(t, ctx, app, "uninstall_managed")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if app.uninstallConfirm {
			t.Fatal("uninstallConfirm should NOT open when no managed copy is installed")
		}
		if prov.uninstCalls != 0 {
			t.Fatalf("expected 0 Uninstall calls, got %d", prov.uninstCalls)
		}
		if !strings.Contains(app.statusText, "未安装托管副本") {
			t.Fatalf("unexpected statusText = %q", app.statusText)
		}
	})

	// Subtest 2: Managed copy exists with stale managed orca_bin in config;
	// cancel with ESC, then confirm with Enter -> switches seamlessly to global orca-ide.
	t.Run("ConfirmSwitchesToGlobalAndResetsManagedConfigBin", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		managedBin := filepath.Join(t.TempDir(), "orca", "current", "bin", "orca-ide")
		cfg := config.Default()
		cfg.OrcaBin = managedBin
		if err := config.Save(cfgPath, cfg); err != nil {
			t.Fatalf("config.Save: %v", err)
		}

		svc := &fakeService{
			envs: []orca.Environment{
				{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
				{ID: "r1", Name: "prod", HostPlatform: "linux"},
			},
			botsByEn: map[string][]orca.Bot{
				"prod": {{Name: "ops", Agent: "claude"}},
			},
			chats: map[string][]orca.Chat{
				"prod/ops": {{ID: "c1", Title: "Home", Home: true}},
			},
		}

		uninstalled := false
		var bound string
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				if !uninstalled {
					return orca.Resolution{
						Source:           orca.SourceManaged,
						BinPath:          managedBin,
						ManagedPath:      managedBin,
						ManagedInstalled: true,
						CanAutoInstall:   true,
					}, nil
				}
				return orca.Resolution{
					Source:           orca.SourceGlobal,
					BinPath:          "/usr/local/bin/orca-ide",
					ManagedPath:      managedBin,
					ManagedInstalled: false,
					CanAutoInstall:   true,
				}, nil
			},
			uninstallFn: func(ctx context.Context) error {
				uninstalled = true
				return nil
			},
		}

		app := NewApp(svc, cfg, cfgPath, font)
		app.SetProvisioner(prov, false, func(b string) { bound = b })
		app.StartInitialLoad(ctx)
		waitAsyncKind(t, app, "init")

		app.HandleEvent(ctx, runeEvent('7'))
		moveToSettingKey(t, ctx, app, "uninstall_managed")

		// First Enter opens secondary confirmation
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if !app.uninstallConfirm {
			t.Fatal("expected uninstallConfirm=true after first Enter")
		}
		// ESC cancels confirmation cleanly
		app.HandleEvent(ctx, keyEvent(input.KeyEscape))
		if app.uninstallConfirm || prov.uninstCalls != 0 {
			t.Fatalf("ESC should cancel uninstall confirmation without calling Uninstall (confirm=%v calls=%d)", app.uninstallConfirm, prov.uninstCalls)
		}

		// Enter again, then Enter to confirm
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		waitAsyncKind(t, app, "uninstall_done")

		if prov.uninstCalls != 1 {
			t.Fatalf("expected 1 Uninstall call, got %d", prov.uninstCalls)
		}
		if bound != "/usr/local/bin/orca-ide" {
			t.Fatalf("bound = %q, want /usr/local/bin/orca-ide", bound)
		}
		if app.Resolution().Source != orca.SourceGlobal {
			t.Fatalf("resolution source = %v, want SourceGlobal", app.Resolution().Source)
		}
		if app.View() != ViewSettings {
			t.Fatalf("expected to remain in ViewSettings after switching to global CLI, got %v", app.View())
		}
		if !strings.Contains(app.statusText, "全局 Orca CLI") {
			t.Fatalf("unexpected statusText = %q", app.statusText)
		}
		loadedCfg, err := config.Load(cfgPath)
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		if loadedCfg.OrcaBin != "" {
			t.Fatalf("expected stale managed orca_bin to be reset to empty, got %q", loadedCfg.OrcaBin)
		}
	})

	// Subtest 3: Managed copy uninstalled and no global CLI exists -> transitions to ViewInstall
	t.Run("ConfirmRoutesToInstallWhenNoGlobalCLI", func(t *testing.T) {
		managedBin := filepath.Join(t.TempDir(), "orca", "current", "bin", "orca-ide")
		svc := &fakeService{
			envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
		}
		uninstalled := false
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				if !uninstalled {
					return orca.Resolution{
						Source:           orca.SourceManaged,
						BinPath:          managedBin,
						ManagedPath:      managedBin,
						ManagedInstalled: true,
						CanAutoInstall:   true,
					}, nil
				}
				return orca.Resolution{
					Source:           orca.SourceNone,
					ManagedPath:      managedBin,
					ManagedInstalled: false,
					CanAutoInstall:   true,
				}, nil
			},
			uninstallFn: func(ctx context.Context) error {
				uninstalled = true
				return nil
			},
		}

		app := NewApp(svc, config.Default(), "", font)
		app.SetProvisioner(prov, false, nil)
		app.StartInitialLoad(ctx)
		waitAsyncKind(t, app, "init")

		app.HandleEvent(ctx, runeEvent('7'))
		moveToSettingKey(t, ctx, app, "uninstall_managed")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		waitAsyncKind(t, app, "uninstall_done")

		if app.View() != ViewInstall {
			t.Fatalf("expected ViewInstall when no global CLI remains after uninstall, got %v", app.View())
		}
		if app.statusError {
			t.Fatalf("expected calm non-error status after uninstall, got error=%q", app.statusText)
		}
	})
}

func TestRenderInstallAndSettingsOverlaysSmoke(t *testing.T) {
	cfg := config.Default()
	font := render.NewBuiltinFont()
	svc := orca.NewDemoClient(0)
	app := NewApp(svc, cfg, "", font)
	canvas := render.NewCanvas()

	// 1. ViewInstall idle
	app.view = ViewInstall
	app.resolution = orca.Resolution{Source: orca.SourceNone, CanAutoInstall: true}
	app.Render(canvas)

	// 2. ViewInstall progress
	app.installMode = true
	app.installProgress = orca.InstallProgress{
		Stage:      orca.StageDownload,
		Message:    "Downloading...",
		Downloaded: 40 * 1024 * 1024,
		Total:      75 * 1024 * 1024,
	}
	app.Render(canvas)

	// 3. ViewInstall error
	app.installMode = false
	app.installErr = "SHA-256 mismatch for orca-server-linux-arm64.tar.gz"
	app.Render(canvas)

	// 4. ViewInstall cancelled
	app.installErr = ""
	app.installCancelled = true
	app.Render(canvas)

	// 5. ViewInstall unsupported platform
	app.installCancelled = false
	app.resolution = orca.Resolution{
		Source:            orca.SourceNone,
		CanAutoInstall:    false,
		UnsupportedReason: "automatic install supports linux/arm64 and linux/amd64 only (current: windows/amd64)",
	}
	app.Render(canvas)

	// 6. Settings scrolled to bottom + uninstall confirmation overlay
	app.view = ViewSettings
	app.settingsTab = 0
	app.settingsIdx = len(settingsSchema) - 1
	app.uninstallConfirm = true
	app.Render(canvas)

	if canvas.Bounds().Dx() != 320 || canvas.Bounds().Dy() != 170 {
		t.Fatalf("unexpected canvas bounds: %v", canvas.Bounds())
	}
}

func TestPreResolutionActionGatingPreventsServiceCalls(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()
	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "remote-1", HostPlatform: "linux"},
		},
	}

	releaseResolve := make(chan struct{})
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			<-releaseResolve
			return orca.Resolution{
				Source:         orca.SourceNone,
				CanAutoInstall: true,
			}, nil
		},
	}

	app := NewApp(svc, config.Default(), "", font)
	app.SetProvisioner(prov, false, nil)
	app.StartInitialLoad(ctx)

	// Before resolution finishes, pressing 6, r, F5, 5, p, 4, Enter MUST NOT call Service.
	for _, ev := range []input.Event{
		runeEvent('6'),
		runeEvent('r'),
		keyEvent(input.KeyF5),
		runeEvent('5'),
		runeEvent('p'),
		runeEvent('4'),
		keyEvent(input.KeyEnter),
	} {
		app.HandleEvent(ctx, ev)
	}
	// Give any erroneously spawned goroutines a chance to run.
	time.Sleep(30 * time.Millisecond)
	if calls := svc.callCount(); calls != 0 {
		t.Fatalf("expected 0 Service calls before resolution completes, got %d", calls)
	}
	if app.View() != ViewHome {
		t.Fatalf("expected to stay on ViewHome while resolving, got %v", app.View())
	}

	close(releaseResolve)
	waitAsyncKind(t, app, "resolve_missing")
	if app.View() != ViewInstall {
		t.Fatalf("expected ViewInstall after SourceNone resolution, got %v", app.View())
	}
	if calls := svc.callCount(); calls != 0 {
		t.Fatalf("expected 0 Service calls on SourceNone, got %d", calls)
	}
}

func TestStaleResolveGenDroppedAndClientBinStaysSynced(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	font := render.NewBuiltinFont()
	svc := &fakeService{
		envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
	}

	gen1Entered := make(chan struct{})
	gen1Release := make(chan struct{})
	var (
		mu       sync.Mutex
		boundBin string
	)

	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			if configuredBin == "" {
				// Gen 1 (initial load): block until released (deliberately ignoring ctx.Done to test stale gen drop).
				close(gen1Entered)
				<-gen1Release
				return orca.Resolution{
					Source:         orca.SourceGlobal,
					BinPath:        "/stale/global/orca-ide",
					Version:        "stale-0.1",
					CanAutoInstall: true,
				}, nil
			}
			// Gen 2 (Settings reprobe): fast custom binary.
			return orca.Resolution{
				Source:         orca.SourceCustom,
				BinPath:        configuredBin,
				Version:        "custom-2.0",
				CanAutoInstall: true,
			}, nil
		},
	}

	app := NewApp(svc, config.Default(), cfgPath, font)
	app.SetProvisioner(prov, false, func(b string) {
		mu.Lock()
		boundBin = b
		mu.Unlock()
	})

	// Start gen 1 initial load.
	app.StartInitialLoad(ctx)
	<-gen1Entered

	// User opens Settings and sets custom orca_bin -> starts gen 2 reprobe.
	app.HandleEvent(ctx, runeEvent('7'))
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	app.settingsInput.SetValue("/custom/bin/orca-ide")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "reprobe_done")

	// Release gen 1 and also inject a synthetic stale gen 1 result directly into HandleAsyncResult.
	close(gen1Release)
	app.HandleAsyncResult(asyncResult{
		kind:          "init",
		gen:           1,
		resolution:    orca.Resolution{Source: orca.SourceGlobal, BinPath: "/stale/global/orca-ide", Version: "stale-0.1"},
		hasResolution: true,
	})
	app.HandleAsyncResult(asyncResult{
		kind:          "resolve_missing",
		gen:           1,
		resolution:    orca.Resolution{Source: orca.SourceNone, CanAutoInstall: true},
		hasResolution: true,
	})

	if app.Resolution().BinPath != "/custom/bin/orca-ide" || app.Resolution().Source != orca.SourceCustom {
		t.Fatalf("stale gen overwrote resolution: %+v", app.Resolution())
	}
	mu.Lock()
	gotBound := boundBin
	mu.Unlock()
	if gotBound != "/custom/bin/orca-ide" {
		t.Fatalf("boundBin = %q, want /custom/bin/orca-ide", gotBound)
	}
	if app.View() != ViewSettings {
		t.Fatalf("stale resolve_missing hijacked view: got %v, want ViewSettings", app.View())
	}
}

func TestReprobeAndUninstallSurfaceLoadAndResolveErrors(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()

	t.Run("reprobe surfaces loadErr", func(t *testing.T) {
		svc := &fakeService{
			envs:   []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
			envErr: errors.New("daemon unreachable"),
		}
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				return orca.Resolution{
					Source:         orca.SourceCustom,
					BinPath:        "/custom/orca-ide",
					Version:        "1.4.329",
					CanAutoInstall: true,
				}, nil
			},
		}

		app := NewApp(svc, config.Default(), "", font)
		app.SetProvisioner(prov, false, nil)
		app.HandleEvent(ctx, runeEvent('7'))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.settingsInput.SetValue("/custom/orca-ide")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		waitAsyncKind(t, app, "reprobe_done")

		if !app.statusError || !strings.Contains(app.statusText, "daemon unreachable") {
			t.Fatalf("expected reprobe loadErr to be surfaced, got statusError=%v statusText=%q", app.statusError, app.statusText)
		}
	})

	t.Run("reprobe with invalid custom orca_bin surfaces failure and unbinds client", func(t *testing.T) {
		svc := &fakeService{
			envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
		}
		bound := "/usr/local/bin/orca-ide"
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				if configuredBin == "" {
					return orca.Resolution{Source: orca.SourceGlobal, BinPath: "/usr/local/bin/orca-ide", CanAutoInstall: true}, nil
				}
				return orca.Resolution{Source: orca.SourceNone, CanAutoInstall: true}, errors.New("configured Orca CLI not found on PATH")
			},
		}

		app := NewApp(svc, config.Default(), "", font)
		app.SetProvisioner(prov, false, func(b string) { bound = b })
		app.StartInitialLoad(ctx)
		waitAsyncKind(t, app, "init")

		app.HandleEvent(ctx, runeEvent('7'))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.settingsInput.SetValue("typo-nonexistent-orca")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		waitAsyncKind(t, app, "reprobe_done")

		if !app.statusError || !strings.Contains(app.statusText, "探测失败") {
			t.Fatalf("expected reprobe error status, got statusError=%v statusText=%q", app.statusError, app.statusText)
		}
		if strings.Contains(app.statusText, "已切换 Orca CLI") {
			t.Fatalf("must not claim switch succeeded on invalid orca_bin: %q", app.statusText)
		}
		if app.Resolution().Source != orca.SourceNone || bound != "" {
			t.Fatalf("expected SourceNone and unbound client, got res=%+v bound=%q", app.Resolution(), bound)
		}
	})

	t.Run("uninstall surfaces post-uninstall resolveErr", func(t *testing.T) {
		managedBin := filepath.Join(t.TempDir(), "orca", "current", "bin", "orca-ide")
		svc := &fakeService{
			envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
		}
		uninstalled := false
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				if !uninstalled {
					return orca.Resolution{
						Source:           orca.SourceManaged,
						BinPath:          managedBin,
						ManagedPath:      managedBin,
						ManagedInstalled: true,
						CanAutoInstall:   true,
					}, nil
				}
				return orca.Resolution{
					Source:           orca.SourceNone,
					ManagedPath:      managedBin,
					ManagedInstalled: false,
					CanAutoInstall:   true,
				}, errors.New("custom binary broken after uninstall")
			},
			uninstallFn: func(ctx context.Context) error {
				uninstalled = true
				return nil
			},
		}

		app := NewApp(svc, config.Default(), "", font)
		app.SetProvisioner(prov, false, nil)
		app.StartInitialLoad(ctx)
		waitAsyncKind(t, app, "init")

		app.HandleEvent(ctx, runeEvent('7'))
		moveToSettingKey(t, ctx, app, "uninstall_managed")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		waitAsyncKind(t, app, "uninstall_done")

		if !app.statusError || !strings.Contains(app.statusText, "custom binary broken after uninstall") {
			t.Fatalf("expected post-uninstall resolveErr to be surfaced, got statusError=%v statusText=%q", app.statusError, app.statusText)
		}
		if app.View() != ViewInstall || !strings.Contains(app.installErr, "custom binary broken after uninstall") {
			t.Fatalf("expected ViewInstall with installErr, got view=%v installErr=%q", app.View(), app.installErr)
		}
	})

	t.Run("uninstall surfaces post-uninstall loadErr", func(t *testing.T) {
		managedBin := filepath.Join(t.TempDir(), "orca", "current", "bin", "orca-ide")
		svc := &fakeService{
			envs: []orca.Environment{
				{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
				{ID: "r1", Name: "prod", HostPlatform: "linux"},
			},
		}
		uninstalled := false
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				if !uninstalled {
					return orca.Resolution{
						Source:           orca.SourceManaged,
						BinPath:          managedBin,
						ManagedPath:      managedBin,
						ManagedInstalled: true,
						CanAutoInstall:   true,
					}, nil
				}
				return orca.Resolution{
					Source:           orca.SourceGlobal,
					BinPath:          "/usr/local/bin/orca-ide",
					ManagedPath:      managedBin,
					ManagedInstalled: false,
					CanAutoInstall:   true,
				}, nil
			},
			uninstallFn: func(ctx context.Context) error {
				uninstalled = true
				svc.mu.Lock()
				svc.envErr = errors.New("env list failed")
				svc.mu.Unlock()
				return nil
			},
		}

		app := NewApp(svc, config.Default(), "", font)
		app.SetProvisioner(prov, false, nil)
		app.StartInitialLoad(ctx)
		waitAsyncKind(t, app, "init")

		app.HandleEvent(ctx, runeEvent('7'))
		moveToSettingKey(t, ctx, app, "uninstall_managed")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		waitAsyncKind(t, app, "uninstall_done")

		if !app.statusError || !strings.Contains(app.statusText, "env list failed") {
			t.Fatalf("expected post-uninstall loadErr to be surfaced, got statusError=%v statusText=%q", app.statusError, app.statusText)
		}
	})
}

func TestActiveLocalRuntimeWithZeroBotsStaysOnLocal(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default() // DefaultEnvironment == "local"
	font := render.NewBuiltinFont()

	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "remote-pi", HostPlatform: "linux"},
		},
		// local has NO error (active local runtime) and 0 bots.
		botsByEn: map[string][]orca.Bot{
			"local":     {},
			"remote-pi": {{Name: "dev-bot", Agent: "codex"}},
		},
		chats: map[string][]orca.Chat{
			"remote-pi/dev-bot": {{ID: "chat-1", Title: "Main", Home: true}},
		},
	}

	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			return orca.Resolution{
				Source:         orca.SourceGlobal,
				BinPath:        "/usr/local/bin/orca-ide",
				Version:        "orca-ide 1.4.329",
				CanAutoInstall: true,
			}, nil
		},
	}

	app := NewApp(svc, cfg, "", font)
	app.SetProvisioner(prov, false, nil)
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	if app.CurrentEnv() != "local" {
		t.Fatalf("CurrentEnv = %q, want local when local runtime is healthy with 0 bots", app.CurrentEnv())
	}
	if len(app.items) != 0 || app.statusError {
		t.Fatalf("expected 0 items without error on healthy local env, got items=%d statusError=%v status=%q", len(app.items), app.statusError, app.statusText)
	}
}

func TestHTTPProxySettingsInstallGuideAndLiveReload(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	font := render.NewBuiltinFont()

	svc := &fakeService{
		envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
	}
	const managedBin = "/home/user/.local/share/cardputer-orca-bot/orca/current/bin/orca-ide"
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			return orca.Resolution{
				Source:         orca.SourceNone,
				ManagedPath:    managedBin,
				CanAutoInstall: true,
			}, nil
		},
		installFn: func(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error) {
			return orca.Resolution{
				Source:           orca.SourceManaged,
				BinPath:          managedBin,
				Version:          "orca-ide 1.4.329",
				ManagedPath:      managedBin,
				ManagedInstalled: true,
				CanAutoInstall:   true,
			}, nil
		},
	}

	var (
		reloadMu     sync.Mutex
		reloadEvents []config.Config
	)
	app := NewApp(svc, cfg, cfgPath, font)
	app.SetProvisioner(prov, false, nil)
	app.SetConfigChangeCallback(func(updated config.Config) {
		reloadMu.Lock()
		reloadEvents = append(reloadEvents, updated)
		reloadMu.Unlock()
	})

	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "resolve_missing")
	if app.View() != ViewInstall {
		t.Fatalf("view = %v, want ViewInstall", app.View())
	}

	// ViewInstall initially reports proxy OFF and renders cleanly.
	if got := app.installProxySummary(); got != "代理: 关" {
		t.Fatalf("installProxySummary() = %q, want %q", got, "代理: 关")
	}
	canvas := render.NewCanvas()
	app.Render(canvas)

	// Pressing '7' from ViewInstall opens Settings and auto-focuses HTTP 代理 with scroll adjusted.
	app.HandleEvent(ctx, runeEvent('7'))
	if app.View() != ViewSettings || app.settingsTab != 0 {
		t.Fatalf("expected ViewSettings tab 0, got view=%v tab=%d", app.View(), app.settingsTab)
	}
	proxyToggleIdx := settingsIndexByKey("http_proxy_enabled")
	proxyAddrIdx := settingsIndexByKey("http_proxy")
	if app.settingsIdx != proxyToggleIdx {
		t.Fatalf("settingsIdx = %d, want %d (http_proxy_enabled)", app.settingsIdx, proxyToggleIdx)
	}
	if app.settingsIdx < app.settingsScroll || app.settingsIdx >= app.settingsScroll+settingsVisibleRows {
		t.Fatalf("focused proxy row %d is outside visible window [%d, %d)", app.settingsIdx, app.settingsScroll, app.settingsScroll+settingsVisibleRows)
	}
	if settingsSchema[proxyAddrIdx].display(app) != "(未设置)" {
		t.Fatalf("empty proxy display = %q, want (未设置)", settingsSchema[proxyAddrIdx].display(app))
	}

	// 1. Toggling HTTP 代理 ON with empty address fails safely, notifies user, moves to 代理地址, and enters edit mode.
	app.HandleEvent(ctx, keyEvent(input.KeyRight))
	if app.Config().HTTPProxyEnabled {
		t.Fatal("HTTPProxyEnabled must stay false when address is empty")
	}
	if app.statusText != "请先设置代理地址" || app.statusError {
		t.Fatalf("status = (%q, err=%v), want (\"请先设置代理地址\", err=false)", app.statusText, app.statusError)
	}
	if app.settingsIdx != proxyAddrIdx {
		t.Fatalf("settingsIdx = %d, want %d (http_proxy)", app.settingsIdx, proxyAddrIdx)
	}
	if !app.settingsEditing {
		t.Fatal("expected settingsEditing=true immediately after toggling empty proxy ON")
	}
	if len(reloadEvents) != 0 {
		t.Fatalf("expected 0 reload callbacks on rejected empty toggle, got %d", len(reloadEvents))
	}

	// 2. Enter valid bare host:port -> normalizes to http://192.168.1.2:7890, saves config.json, fires callback.
	app.settingsInput.SetValue("192.168.1.2:7890")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if app.settingsEditing {
		t.Fatal("expected settingsEditing=false after saving valid address")
	}
	if app.statusError {
		t.Fatalf("unexpected statusError after saving valid proxy: %q", app.statusText)
	}
	if app.Config().HTTPProxy != "http://192.168.1.2:7890" {
		t.Fatalf("HTTPProxy = %q, want http://192.168.1.2:7890", app.Config().HTTPProxy)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.HTTPProxy != "http://192.168.1.2:7890" || loaded.HTTPProxyEnabled {
		t.Fatalf("persisted config = (%v, %q), want (false, http://192.168.1.2:7890)", loaded.HTTPProxyEnabled, loaded.HTTPProxy)
	}
	if len(reloadEvents) != 1 || reloadEvents[0].HTTPProxy != "http://192.168.1.2:7890" {
		t.Fatalf("expected reload callback with normalized proxy, got %+v", reloadEvents)
	}

	// 3. Invalid proxy address (socks5://...) shows red error, preserves prior valid address, does not save or fire callback.
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if !app.settingsEditing {
		t.Fatal("expected settingsEditing=true on Enter")
	}
	app.settingsInput.SetValue("socks5://127.0.0.1:1080")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if !app.statusError {
		t.Fatalf("expected statusError=true for invalid socks5 proxy, got status=%q", app.statusText)
	}
	if app.Config().HTTPProxy != "http://192.168.1.2:7890" {
		t.Fatalf("prior valid HTTPProxy was overwritten: got %q", app.Config().HTTPProxy)
	}
	loaded, err = config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.HTTPProxy != "http://192.168.1.2:7890" {
		t.Fatalf("persisted HTTPProxy was overwritten by invalid value: got %q", loaded.HTTPProxy)
	}
	if len(reloadEvents) != 1 {
		t.Fatalf("expected no reload callback on invalid edit, got %d", len(reloadEvents))
	}

	// Also ensure invalid credentialed proxy masks password in footer error.
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	app.settingsInput.SetValue("socks5://alice:topsecret@127.0.0.1:1080")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if !app.statusError || strings.Contains(app.statusText, "topsecret") || !strings.Contains(app.statusText, "alice:***@") {
		t.Fatalf("expected masked red error, got err=%v text=%q", app.statusError, app.statusText)
	}

	// 4. Authenticated proxy masks password in non-editing display & ViewInstall while preserving raw value in config and edit buffer.
	const rawAuthProxy = "http://alice:s3cr3t@10.0.0.2:8080"
	const maskedAuthProxy = "http://alice:***@10.0.0.2:8080"
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	app.settingsInput.SetValue(rawAuthProxy)
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if app.statusError {
		t.Fatalf("unexpected error saving authenticated proxy: %q", app.statusText)
	}
	if app.Config().HTTPProxy != rawAuthProxy {
		t.Fatalf("raw HTTPProxy = %q, want %q", app.Config().HTTPProxy, rawAuthProxy)
	}
	if got := settingsSchema[proxyAddrIdx].display(app); got != maskedAuthProxy {
		t.Fatalf("masked display = %q, want %q", got, maskedAuthProxy)
	}
	if strings.Contains(app.statusText, "s3cr3t") {
		t.Fatalf("statusText leaked password: %q", app.statusText)
	}
	// Opening edit mode loads raw value into edit buffer.
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if got := app.settingsInput.Value(); got != rawAuthProxy {
		t.Fatalf("edit buffer = %q, want raw %q", got, rawAuthProxy)
	}
	app.HandleEvent(ctx, keyEvent(input.KeyEscape))

	// 5. Toggle HTTP 代理 ON via Enter, OFF via Left (preserving address), and ON again via Right.
	moveToSettingKey(t, ctx, app, "http_proxy_enabled")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if !app.Config().HTTPProxyEnabled {
		t.Fatal("expected HTTPProxyEnabled=true after Enter on HTTP 代理")
	}
	if got := settingsSchema[proxyToggleIdx].display(app); got != "开" {
		t.Fatalf("toggle display = %q, want 开", got)
	}
	// Left toggles OFF without clearing saved address.
	app.HandleEvent(ctx, keyEvent(input.KeyLeft))
	if app.Config().HTTPProxyEnabled || app.Config().HTTPProxy != rawAuthProxy {
		t.Fatalf("after Left toggle OFF: got (%v, %q), want (false, %q)", app.Config().HTTPProxyEnabled, app.Config().HTTPProxy, rawAuthProxy)
	}
	if app.settingsTab != 0 {
		t.Fatalf("Left on HTTP 代理 must toggle rather than switch tab, got tab=%d", app.settingsTab)
	}
	// Right toggles back ON.
	app.HandleEvent(ctx, keyEvent(input.KeyRight))
	if !app.Config().HTTPProxyEnabled {
		t.Fatal("expected HTTPProxyEnabled=true after Right on HTTP 代理")
	}
	loaded, err = config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if !loaded.HTTPProxyEnabled || loaded.HTTPProxy != rawAuthProxy {
		t.Fatalf("persisted config = (%v, %q), want (true, %q)", loaded.HTTPProxyEnabled, loaded.HTTPProxy, rawAuthProxy)
	}
	lastReload := reloadEvents[len(reloadEvents)-1]
	if !lastReload.HTTPProxyEnabled || lastReload.HTTPProxy != rawAuthProxy {
		t.Fatalf("last reload callback = (%v, %q), want (true, %q)", lastReload.HTTPProxyEnabled, lastReload.HTTPProxy, rawAuthProxy)
	}

	// Return to ViewInstall -> verify masked proxy summary & render across states.
	app.HandleEvent(ctx, keyEvent(input.KeyEscape))
	if app.View() != ViewInstall {
		t.Fatalf("view after ESC from Settings = %v, want ViewInstall", app.View())
	}
	if got := app.installProxySummary(); got != "代理: "+maskedAuthProxy {
		t.Fatalf("installProxySummary() = %q, want %q", got, "代理: "+maskedAuthProxy)
	}
	if strings.Contains(app.installProxySummary(), "s3cr3t") {
		t.Fatalf("installProxySummary leaked password: %q", app.installProxySummary())
	}
	app.Render(canvas)

	// 6. Triggering install propagates HTTPProxyEnabled and raw HTTPProxy via InstallOptions.
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "install_done")
	prov.mu.Lock()
	gotOpts := prov.lastOpts
	prov.mu.Unlock()
	if !gotOpts.HTTPProxyEnabled || gotOpts.HTTPProxy != rawAuthProxy {
		t.Fatalf("Provisioner.Install received opts=(%v, %q), want (true, %q)", gotOpts.HTTPProxyEnabled, gotOpts.HTTPProxy, rawAuthProxy)
	}

	// 7. Clearing 代理地址 while proxy is ON automatically turns HTTP 代理 OFF, persists, fires callback, and sets status.
	app.HandleEvent(ctx, keyEvent(input.KeyEscape)) // ViewPair -> ViewHome
	app.HandleEvent(ctx, runeEvent('7'))            // ViewHome -> ViewSettings
	moveToSettingKey(t, ctx, app, "http_proxy")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	app.settingsInput.SetValue("")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if app.Config().HTTPProxyEnabled || app.Config().HTTPProxy != "" {
		t.Fatalf("expected proxy cleared and disabled, got (%v, %q)", app.Config().HTTPProxyEnabled, app.Config().HTTPProxy)
	}
	if app.statusError || app.statusText != "已清空代理地址并关闭代理" {
		t.Fatalf("status = (%q, err=%v), want (\"已清空代理地址并关闭代理\", err=false)", app.statusText, app.statusError)
	}
	loaded, err = config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if loaded.HTTPProxyEnabled || loaded.HTTPProxy != "" {
		t.Fatalf("persisted config after clear = (%v, %q), want (false, \"\")", loaded.HTTPProxyEnabled, loaded.HTTPProxy)
	}
	lastReload = reloadEvents[len(reloadEvents)-1]
	if lastReload.HTTPProxyEnabled || lastReload.HTTPProxy != "" {
		t.Fatalf("last reload callback after clear = (%v, %q), want (false, \"\")", lastReload.HTTPProxyEnabled, lastReload.HTTPProxy)
	}
}

func TestInstallFromSettings7SFocusesHTTPProxy(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()
	svc := &fakeService{
		envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
	}
	prov := &fakeProvisioner{
		resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
			return orca.Resolution{
				Source:           orca.SourceManaged,
				BinPath:          "/managed/orca-ide",
				ManagedPath:      "/managed/orca-ide",
				ManagedInstalled: true,
				CanAutoInstall:   true,
			}, nil
		},
		installFn: func(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error) {
			return orca.Resolution{}, errors.New("proxy timeout")
		},
	}

	app := NewApp(svc, config.Default(), "", font)
	app.SetProvisioner(prov, false, nil)
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	// Trigger failed update from Settings -> lands on ViewInstall with installFromSettings=true.
	app.HandleEvent(ctx, runeEvent('7'))
	moveToSettingKey(t, ctx, app, "update_managed")
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "install_done")
	if app.View() != ViewInstall || !app.installFromSettings {
		t.Fatalf("expected ViewInstall (fromSettings=true), got view=%v fromSettings=%v", app.View(), app.installFromSettings)
	}

	// Press 's' from ViewInstall -> returns to ViewSettings focused on HTTP 代理.
	app.HandleEvent(ctx, runeEvent('s'))
	if app.View() != ViewSettings || app.settingsTab != 0 {
		t.Fatalf("expected ViewSettings tab 0, got view=%v tab=%d", app.View(), app.settingsTab)
	}
	wantIdx := settingsIndexByKey("http_proxy_enabled")
	if app.settingsIdx != wantIdx {
		t.Fatalf("settingsIdx = %d, want %d (http_proxy_enabled)", app.settingsIdx, wantIdx)
	}
	if app.settingsIdx < app.settingsScroll || app.settingsIdx >= app.settingsScroll+settingsVisibleRows {
		t.Fatalf("focused proxy row %d outside visible window [%d, %d)", app.settingsIdx, app.settingsScroll, app.settingsScroll+settingsVisibleRows)
	}
}

func TestExitingSettingsClearsStaleValidationError(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()

	t.Run("ESC from Settings back to ViewInstall clears rejected proxy error", func(t *testing.T) {
		svc := &fakeService{
			envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
		}
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				return orca.Resolution{
					Source:         orca.SourceNone,
					CanAutoInstall: true,
				}, nil
			},
		}

		app := NewApp(svc, config.Default(), "", font)
		app.SetProvisioner(prov, false, nil)
		app.StartInitialLoad(ctx)
		waitAsyncKind(t, app, "resolve_missing")
		if app.View() != ViewInstall {
			t.Fatalf("view = %v, want ViewInstall", app.View())
		}

		// Open Settings from ViewInstall and trigger a rejected proxy edit.
		app.HandleEvent(ctx, runeEvent('7'))
		moveToSettingKey(t, ctx, app, "http_proxy")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.settingsInput.SetValue("socks5://127.0.0.1:1080")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if !app.statusError || app.statusText == "" {
			t.Fatalf("expected statusError after invalid proxy edit, got err=%v text=%q", app.statusError, app.statusText)
		}

		// Press ESC to return to ViewInstall -> stale Settings error must be cleared.
		app.HandleEvent(ctx, keyEvent(input.KeyEscape))
		if app.View() != ViewInstall {
			t.Fatalf("view after ESC = %v, want ViewInstall", app.View())
		}
		if app.statusError || app.statusText != "" {
			t.Fatalf("stale Settings error leaked to ViewInstall: err=%v text=%q", app.statusError, app.statusText)
		}
	})

	t.Run("ESC and toggleSettings from Settings back to ViewHome clear rejected proxy error", func(t *testing.T) {
		svc := orca.NewDemoClient(0)
		app := NewApp(svc, config.Default(), "", font)
		if err := app.LoadInitialSync(ctx); err != nil {
			t.Fatalf("LoadInitialSync: %v", err)
		}
		if app.View() != ViewHome {
			t.Fatalf("view = %v, want ViewHome", app.View())
		}

		// 1. Trigger rejected proxy edit and close via ESC.
		app.HandleEvent(ctx, runeEvent('7'))
		moveToSettingKey(t, ctx, app, "http_proxy")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.settingsInput.SetValue("ftp://127.0.0.1:21")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if !app.statusError {
			t.Fatalf("expected statusError after invalid proxy edit, got %q", app.statusText)
		}
		app.HandleEvent(ctx, keyEvent(input.KeyEscape))
		if app.View() != ViewHome || app.statusError || app.statusText != "" {
			t.Fatalf("after ESC to ViewHome: view=%v err=%v text=%q", app.View(), app.statusError, app.statusText)
		}

		// 2. Trigger rejected proxy edit and close via toggleSettings (same tab).
		app.HandleEvent(ctx, runeEvent('7'))
		moveToSettingKey(t, ctx, app, "http_proxy")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		app.settingsInput.SetValue("ftp://127.0.0.1:21")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if !app.statusError {
			t.Fatalf("expected statusError after invalid proxy edit, got %q", app.statusText)
		}
		app.toggleSettings(0)
		if app.View() != ViewHome || app.statusError || app.statusText != "" {
			t.Fatalf("after toggleSettings(0) to ViewHome: view=%v err=%v text=%q", app.View(), app.statusError, app.statusText)
		}
	})
}

// --- Fake camera scanner and QR pairing UI acceptance tests ---

type fakeScanner struct {
	mu         sync.Mutex
	avail      bool
	reason     string
	startErr   error
	startCalls int
	lastCtx    context.Context
	eventsCh   chan camera.ScanEvent
}

func newFakeScanner(avail bool, reason string) *fakeScanner {
	return &fakeScanner{
		avail:  avail,
		reason: reason,
	}
}

func (f *fakeScanner) Available() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.avail, f.reason
}

func (f *fakeScanner) Start(ctx context.Context) (<-chan camera.ScanEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCalls++
	f.lastCtx = ctx
	if f.startErr != nil {
		return nil, f.startErr
	}
	ch := make(chan camera.ScanEvent, 64)
	f.eventsCh = ch
	go func() {
		<-ctx.Done()
		// Mirror real StreamScanner: stop producing when context is canceled.
	}()
	return ch, nil
}

func (f *fakeScanner) events() chan camera.ScanEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.eventsCh
}

func (f *fakeScanner) ctx() context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastCtx
}

func makeTestPairingURL(t *testing.T, endpoint, scope string) string {
	t.Helper()
	payload := map[string]any{
		"v":            2,
		"endpoint":     endpoint,
		"deviceToken":  "tok-1234567890abcdef",
		"publicKeyB64": "ZmFrZS1wdWJsaWMta2V5LWJhc2U2NA==",
		"scope":        scope,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal offer: %v", err)
	}
	return "orca://pair?code=" + base64.RawURLEncoding.EncodeToString(raw)
}

func TestViewPairDefaultFocusAndFourStopNavigation(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()

	t.Run("nil or unavailable scanner defaults focus to node name", func(t *testing.T) {
		svc := orca.NewDemoClient(0)
		app := NewApp(svc, config.Default(), "", font)
		if err := app.LoadInitialSync(ctx); err != nil {
			t.Fatal(err)
		}
		app.HandleEvent(ctx, runeEvent('5'))
		if app.View() != ViewPair || app.pairFocus != pairFocusName {
			t.Fatalf("with nil scanner: view=%v pairFocus=%d, want ViewPair/%d", app.View(), app.pairFocus, pairFocusName)
		}

		// Cycle all 4 stops with Tab and back with Up
		for _, want := range []int{pairFocusCode, pairFocusScan, pairFocusSubmit, pairFocusName} {
			app.HandleEvent(ctx, keyEvent(input.KeyTab))
			if app.pairFocus != want {
				t.Fatalf("after Tab: pairFocus=%d, want %d", app.pairFocus, want)
			}
		}
		app.HandleEvent(ctx, keyEvent(input.KeyUp))
		if app.pairFocus != pairFocusSubmit {
			t.Fatalf("after Up from %d: pairFocus=%d, want %d", pairFocusName, app.pairFocus, pairFocusSubmit)
		}

		// Unavailable scanner also defaults to pairFocusName and keeps ViewPair with friendly message when triggered
		app.SetScanner(newFakeScanner(false, "未检测到可用摄像头"))
		app.HandleEvent(ctx, keyEvent(input.KeyEscape))
		app.HandleEvent(ctx, runeEvent('p'))
		if app.View() != ViewPair || app.pairFocus != pairFocusName {
			t.Fatalf("with unavailable scanner: view=%v pairFocus=%d, want ViewPair/%d", app.View(), app.pairFocus, pairFocusName)
		}
		app.HandleEvent(ctx, keyEvent(input.KeyF2))
		if app.View() != ViewPair || !app.statusError || !strings.Contains(app.statusText, "摄像头") {
			t.Fatalf("triggering F2 with unavailable scanner: view=%v err=%v text=%q", app.View(), app.statusError, app.statusText)
		}
	})

	t.Run("available scanner defaults focus to scan QR on openPairView and post-install autoOpenPair", func(t *testing.T) {
		svc := &fakeService{
			envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
		}
		const managedBin = "/home/user/.local/share/cardputer-orca-bot/orca/current/bin/orca-ide"
		prov := &fakeProvisioner{
			resolveFn: func(ctx context.Context, configuredBin string, explicitOverride bool) (orca.Resolution, error) {
				return orca.Resolution{Source: orca.SourceNone, ManagedPath: managedBin, CanAutoInstall: true}, nil
			},
			installFn: func(ctx context.Context, opts orca.InstallOptions, onProgress func(orca.InstallProgress)) (orca.Resolution, error) {
				return orca.Resolution{
					Source:           orca.SourceManaged,
					BinPath:          managedBin,
					Version:          "orca-ide 1.4.329",
					ManagedPath:      managedBin,
					ManagedInstalled: true,
					CanAutoInstall:   true,
				}, nil
			},
		}
		app := NewApp(svc, config.Default(), "", font)
		app.SetProvisioner(prov, false, nil)
		app.SetScanner(newFakeScanner(true, ""))

		app.StartInitialLoad(ctx)
		waitAsyncKind(t, app, "resolve_missing")
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		waitAsyncKind(t, app, "install_done")
		if app.View() != ViewPair || app.pairFocus != pairFocusScan {
			t.Fatalf("post-install autoOpenPair: view=%v pairFocus=%d, want ViewPair/%d", app.View(), app.pairFocus, pairFocusScan)
		}

		// Close and reopen manually via '5' -> still defaults to pairFocusScan
		app.HandleEvent(ctx, keyEvent(input.KeyEscape))
		app.HandleEvent(ctx, runeEvent('5'))
		if app.View() != ViewPair || app.pairFocus != pairFocusScan {
			t.Fatalf("manual openPairView: view=%v pairFocus=%d, want ViewPair/%d", app.View(), app.pairFocus, pairFocusScan)
		}
	})
}

func TestViewScanQRLivePreviewInvalidAndValidCodesAndSubmit(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()
	svc := &fakeService{
		envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
	}
	scanner := newFakeScanner(true, "")

	app := NewApp(svc, config.Default(), "", font)
	app.SetScanner(scanner)
	if err := app.LoadInitialSync(ctx); err != nil {
		t.Fatal(err)
	}

	// Open ViewPair (defaults focus=pairFocusScan) and press Enter to launch ViewScanQR
	app.HandleEvent(ctx, runeEvent('5'))
	if app.View() != ViewPair || app.pairFocus != pairFocusScan {
		t.Fatalf("expected ViewPair focus=%d, got view=%v focus=%d", pairFocusScan, app.View(), app.pairFocus)
	}
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	if app.View() != ViewScanQR {
		t.Fatalf("expected ViewScanQR after Enter on scan button, got %v", app.View())
	}

	// Render placeholder before first frame (no panic)
	canvas := render.NewCanvas()
	app.Render(canvas)

	// F1 must not hijack ViewScanQR while camera is active
	app.HandleEvent(ctx, keyEvent(input.KeyF1))
	if app.View() != ViewScanQR {
		t.Fatalf("F1 hijacked ViewScanQR: view=%v", app.View())
	}

	// Send live 320x132 preview frame and render cleanly
	frameRGBA := make([]byte, camera.DefaultPreviewWidth*camera.DefaultPreviewHeight*4)
	for i := 0; i < len(frameRGBA); i += 4 {
		frameRGBA[i] = 40
		frameRGBA[i+1] = 120
		frameRGBA[i+2] = 180
		frameRGBA[i+3] = 255
	}
	scanner.events() <- camera.ScanEvent{
		Frame: &camera.Frame{
			Width:  camera.DefaultPreviewWidth,
			Height: camera.DefaultPreviewHeight,
			RGBA:   frameRGBA,
		},
	}
	waitAsyncKind(t, app, "scan_frame")
	app.Render(canvas)
	if got := canvas.Img.RGBAAt(20, 40); got.R != 40 || got.G != 120 || got.B != 180 {
		t.Fatalf("preview frame pixel (20,40) = %+v, want (40,120,180)", got)
	}

	// Scan mobile-only QR -> stays in ViewScanQR with specific Chinese guidance
	mobileCode := makeTestPairingURL(t, "wss://relay.example.com", "mobile")
	scanner.events() <- camera.ScanEvent{Code: mobileCode}
	waitAsyncKind(t, app, "scan_code")
	if app.View() != ViewScanQR {
		t.Fatalf("expected ViewScanQR to stay open on mobile QR, got %v", app.View())
	}
	if !app.statusError || app.statusText != "手机端码不支持，请用 orca pair 链接转二维码" {
		t.Fatalf("unexpected mobile QR error: err=%v text=%q", app.statusError, app.statusText)
	}
	if scanner.ctx().Err() != nil {
		t.Fatal("scanner context should stay active after mobile QR")
	}

	// Scan unrelated QR -> stays in ViewScanQR with invalid-code message
	scanner.events() <- camera.ScanEvent{Code: "https://example.com/not-orca"}
	waitAsyncKind(t, app, "scan_code")
	if app.View() != ViewScanQR {
		t.Fatalf("expected ViewScanQR to stay open on unrelated QR, got %v", app.View())
	}
	if !app.statusError || app.statusText != "非有效 Orca 配对码，请重新对准" {
		t.Fatalf("unexpected invalid QR error: err=%v text=%q", app.statusError, app.statusText)
	}

	// Flood preview frames and then emit valid Runtime Pairing Code -> headroom prevents deadlock
	validCode := makeTestPairingURL(t, "ws://192.168.1.42:8787", "runtime")
	for i := 0; i < 40; i++ {
		scanner.events() <- camera.ScanEvent{
			Frame: &camera.Frame{
				Width:  camera.DefaultPreviewWidth,
				Height: camera.DefaultPreviewHeight,
				RGBA:   frameRGBA,
			},
		}
	}
	scanner.events() <- camera.ScanEvent{Code: validCode}
	waitAsyncKind(t, app, "scan_code")

	if scanner.ctx().Err() == nil {
		t.Fatal("expected scanner context to be canceled immediately on valid QR decode")
	}
	if app.View() != ViewPair {
		t.Fatalf("expected ViewPair after valid QR decode, got %v", app.View())
	}
	if app.pairFocus != pairFocusSubmit {
		t.Fatalf("expected pairFocus=%d (确认配对), got %d", pairFocusSubmit, app.pairFocus)
	}
	if app.pairCode.Value() != validCode {
		t.Fatalf("pairCode = %q, want %q", app.pairCode.Value(), validCode)
	}
	if app.pairName.Value() != "192.168.1.42" {
		t.Fatalf("suggested pairName = %q, want 192.168.1.42", app.pairName.Value())
	}
	if app.statusError || app.statusText != "扫码成功，按 Enter 确认配对" {
		t.Fatalf("unexpected status after valid scan: err=%v text=%q", app.statusError, app.statusText)
	}

	// Pressing Enter submits pairing via Service.AddEnvironment
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "pair")
	svc.mu.Lock()
	gotName, gotCode := svc.lastAddName, svc.lastAddCode
	svc.mu.Unlock()
	if gotName != "192.168.1.42" || gotCode != validCode {
		t.Fatalf("AddEnvironment(%q, %q), want (%q, %q)", gotName, gotCode, "192.168.1.42", validCode)
	}
	if app.View() != ViewHome || app.CurrentEnv() != "192.168.1.42" {
		t.Fatalf("after submit: view=%v env=%q, want ViewHome/192.168.1.42", app.View(), app.CurrentEnv())
	}
}

func TestViewScanQRPreservesCustomNodeNameAndF2Shortcut(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()
	svc := &fakeService{
		envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}},
	}
	scanner := newFakeScanner(true, "")

	app := NewApp(svc, config.Default(), "", font)
	app.SetScanner(scanner)
	if err := app.LoadInitialSync(ctx); err != nil {
		t.Fatal(err)
	}

	app.HandleEvent(ctx, runeEvent('5'))
	// Move from pairFocusScan to pairFocusName (节点名称) and type custom name
	app.HandleEvent(ctx, keyEvent(input.KeyUp))
	app.HandleEvent(ctx, keyEvent(input.KeyUp))
	if app.pairFocus != pairFocusName {
		t.Fatalf("pairFocus = %d, want %d", app.pairFocus, pairFocusName)
	}
	app.HandleEvent(ctx, input.Event{Kind: input.EventTextCommit, Text: "office-box"})

	// Press F2 directly from node name field -> enters ViewScanQR
	app.HandleEvent(ctx, keyEvent(input.KeyF2))
	if app.View() != ViewScanQR {
		t.Fatalf("expected ViewScanQR on F2, got %v", app.View())
	}

	validCode := makeTestPairingURL(t, "ws://10.0.0.8:8787", "runtime")
	scanner.events() <- camera.ScanEvent{Code: validCode}
	waitAsyncKind(t, app, "scan_code")

	if app.View() != ViewPair || app.pairFocus != pairFocusSubmit {
		t.Fatalf("after valid scan: view=%v focus=%d, want ViewPair/%d", app.View(), app.pairFocus, pairFocusSubmit)
	}
	if app.pairName.Value() != "office-box" {
		t.Fatalf("custom pairName was overwritten: got %q, want office-box", app.pairName.Value())
	}
	if app.pairCode.Value() != validCode {
		t.Fatalf("pairCode = %q, want %q", app.pairCode.Value(), validCode)
	}
}

func TestViewScanQREscTimeoutErrorQuitAndStaleGeneration(t *testing.T) {
	ctx := context.Background()
	font := render.NewBuiltinFont()

	t.Run("ESC cancels scanner, clears scan error, returns to ViewPair, and ignores stale results", func(t *testing.T) {
		svc := &fakeService{envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}}
		scanner := newFakeScanner(true, "")
		app := NewApp(svc, config.Default(), "", font)
		app.SetScanner(scanner)
		_ = app.LoadInitialSync(ctx)

		app.HandleEvent(ctx, runeEvent('5'))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if app.View() != ViewScanQR {
			t.Fatalf("expected ViewScanQR, got %v", app.View())
		}
		staleGen := app.currentScanGen()

		// Trigger a transient invalid-QR error first
		scanner.events() <- camera.ScanEvent{Code: "not-orca"}
		waitAsyncKind(t, app, "scan_code")
		if !app.statusError {
			t.Fatal("expected statusError from invalid QR")
		}

		// Press ESC
		app.HandleEvent(ctx, keyEvent(input.KeyEscape))
		if scanner.ctx().Err() == nil {
			t.Fatal("expected scanner context canceled on ESC")
		}
		if app.View() != ViewPair {
			t.Fatalf("view after ESC = %v, want ViewPair", app.View())
		}
		if app.statusError || app.statusText != "" {
			t.Fatalf("expected transient scan error cleared on ESC, got err=%v text=%q", app.statusError, app.statusText)
		}

		// Injecting a stale valid code from the canceled generation must be ignored
		app.HandleAsyncResult(asyncResult{
			kind:     "scan_code",
			gen:      staleGen,
			scanCode: makeTestPairingURL(t, "ws://10.0.0.9:8787", "runtime"),
		})
		if app.pairCode.Value() != "" || app.pairName.Value() != "" {
			t.Fatalf("stale scan_code mutated pair form: name=%q code=%q", app.pairName.Value(), app.pairCode.Value())
		}
	})

	t.Run("timeout cancels scanner and returns to ViewPair with timeout notice", func(t *testing.T) {
		svc := &fakeService{envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}}
		scanner := newFakeScanner(true, "")
		app := NewApp(svc, config.Default(), "", font)
		app.SetScanner(scanner)
		app.SetScanTimeout(40 * time.Millisecond)
		_ = app.LoadInitialSync(ctx)

		app.HandleEvent(ctx, runeEvent('5'))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if app.View() != ViewScanQR {
			t.Fatalf("expected ViewScanQR, got %v", app.View())
		}

		waitAsyncKind(t, app, "scan_timeout")
		if scanner.ctx().Err() == nil {
			t.Fatal("expected scanner context canceled after timeout")
		}
		if app.View() != ViewPair || app.pairFocus != pairFocusScan {
			t.Fatalf("after timeout: view=%v focus=%d, want ViewPair/%d", app.View(), app.pairFocus, pairFocusScan)
		}
		if app.statusError || app.statusText != "扫码已超时，按 Enter 可重试" {
			t.Fatalf("unexpected timeout status: err=%v text=%q", app.statusError, app.statusText)
		}
	})

	t.Run("fatal camera error returns to ViewPair with error message", func(t *testing.T) {
		svc := &fakeService{envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}}
		scanner := newFakeScanner(true, "")
		app := NewApp(svc, config.Default(), "", font)
		app.SetScanner(scanner)
		_ = app.LoadInitialSync(ctx)

		app.HandleEvent(ctx, runeEvent('5'))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		scanner.events() <- camera.ScanEvent{Err: errors.New("rpicam-vid crashed")}
		waitAsyncKind(t, app, "scan_err")

		if scanner.ctx().Err() == nil {
			t.Fatal("expected scanner context canceled on fatal camera error")
		}
		if app.View() != ViewPair || !app.statusError || !strings.Contains(app.statusText, "摄像头异常") {
			t.Fatalf("unexpected state after camera error: view=%v err=%v text=%q", app.View(), app.statusError, app.statusText)
		}
	})

	t.Run("Ctrl+Q while in ViewScanQR cancels scanner context cleanly", func(t *testing.T) {
		svc := &fakeService{envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}}
		scanner := newFakeScanner(true, "")
		app := NewApp(svc, config.Default(), "", font)
		app.SetScanner(scanner)
		_ = app.LoadInitialSync(ctx)

		app.HandleEvent(ctx, runeEvent('5'))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if app.View() != ViewScanQR {
			t.Fatalf("expected ViewScanQR, got %v", app.View())
		}

		app.HandleEvent(ctx, input.Event{
			Kind: input.EventKey,
			Key:  input.KeyEvent{Code: input.KeyRune, Rune: 'q', Mods: input.ModCtrl},
		})
		if !app.ShouldQuit() {
			t.Fatal("expected ShouldQuit() == true after Ctrl+Q")
		}
		if scanner.ctx().Err() == nil {
			t.Fatal("expected scanner context canceled on Ctrl+Q")
		}
	})

	t.Run("ESC from ViewPair clears scan_err and camera-unavailable error before returning to ViewHome", func(t *testing.T) {
		svc := &fakeService{envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}}

		// Case 1: scan_err on ViewPair -> ESC clears error on ViewHome.
		scanner := newFakeScanner(true, "")
		app := NewApp(svc, config.Default(), "", font)
		app.SetScanner(scanner)
		_ = app.LoadInitialSync(ctx)

		app.HandleEvent(ctx, runeEvent('5'))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		scanner.events() <- camera.ScanEvent{Err: errors.New("rpicam-vid crashed")}
		waitAsyncKind(t, app, "scan_err")
		if app.View() != ViewPair || !app.statusError {
			t.Fatalf("expected ViewPair with statusError, got view=%v err=%v", app.View(), app.statusError)
		}

		app.HandleEvent(ctx, keyEvent(input.KeyEscape))
		if app.View() != ViewHome || app.statusError || app.statusText != "" {
			t.Fatalf("scan_err leaked onto ViewHome: view=%v err=%v text=%q", app.View(), app.statusError, app.statusText)
		}

		// Case 2: camera-unavailable error via F2 on ViewPair -> ESC clears error on ViewHome.
		app.SetScanner(newFakeScanner(false, "未检测到可用摄像头"))
		app.HandleEvent(ctx, runeEvent('5'))
		app.HandleEvent(ctx, keyEvent(input.KeyF2))
		if app.View() != ViewPair || !app.statusError {
			t.Fatalf("expected camera-unavailable error on ViewPair, got view=%v err=%v", app.View(), app.statusError)
		}
		app.HandleEvent(ctx, keyEvent(input.KeyEscape))
		if app.View() != ViewHome || app.statusError || app.statusText != "" {
			t.Fatalf("camera-unavailable error leaked onto ViewHome: view=%v err=%v text=%q", app.View(), app.statusError, app.statusText)
		}
	})

	t.Run("Shutdown cancels active camera scan and waits for stream cleanup", func(t *testing.T) {
		svc := &fakeService{envs: []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}}
		var streamClosed atomic.Bool

		streamScanner := camera.NewStreamScanner(
			camera.StreamConfig{},
			func(_ context.Context) (io.ReadCloser, error) {
				pr, pw := io.Pipe()
				return &delayedCloseReadCloser{
					ReadCloser: pr,
					onClose: func() {
						time.Sleep(60 * time.Millisecond)
						_ = pw.Close()
						streamClosed.Store(true)
					},
				}, nil
			},
			func() (bool, string) { return true, "" },
		)

		app := NewApp(svc, config.Default(), "", font)
		app.SetScanner(streamScanner)
		_ = app.LoadInitialSync(ctx)

		app.HandleEvent(ctx, runeEvent('5'))
		app.HandleEvent(ctx, keyEvent(input.KeyEnter))
		if app.View() != ViewScanQR {
			t.Fatalf("expected ViewScanQR, got %v", app.View())
		}

		app.Shutdown()
		if !streamClosed.Load() {
			t.Fatal("expected Shutdown() to wait for camera stream Close() cleanup to finish before returning")
		}
	})
}

type delayedCloseReadCloser struct {
	io.ReadCloser
	onClose func()
}

func (d *delayedCloseReadCloser) Close() error {
	if d.onClose != nil {
		d.onClose()
	}
	return d.ReadCloser.Close()
}
