package ui

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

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
