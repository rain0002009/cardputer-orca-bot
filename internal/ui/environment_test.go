package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wuji/cardputer-orca-bot/internal/config"
	"github.com/wuji/cardputer-orca-bot/internal/input"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

func TestHomeDeleteRemoteConfirmsReloadsAndClearsDefault(t *testing.T) {
	ctx := context.Background()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	cfg.DefaultEnvironment = "remote-pi"
	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "remote-pi", HostPlatform: "linux"},
			{ID: "r2", Name: "remote-two", HostPlatform: "linux"},
		},
		botsByEn: map[string][]orca.Bot{
			"remote-pi":  {{Name: "one-bot", Agent: "codex"}},
			"remote-two": {{Name: "two-bot", Agent: "codex"}},
		},
		chats: map[string][]orca.Chat{
			"remote-pi/one-bot":  {{ID: "chat-one", Title: "One", Home: true}},
			"remote-two/two-bot": {{ID: "chat-two", Title: "Two", Home: true}},
		},
	}
	app := NewApp(svc, cfg, cfgPath, render.NewBuiltinFont())
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	app.HandleEvent(ctx, keyEvent(input.KeyDelete))
	if !app.deleteConfirm || app.deleteTarget != "remote-pi" {
		t.Fatalf("delete confirmation not opened: confirm=%v target=%q", app.deleteConfirm, app.deleteTarget)
	}
	app.HandleEvent(ctx, keyEvent(input.KeyEscape))
	if app.deleteConfirm || svc.removeCalls != 0 {
		t.Fatalf("ESC did not cancel deletion: confirm=%v calls=%d", app.deleteConfirm, svc.removeCalls)
	}

	app.HandleEvent(ctx, runeEvent('d'))
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "remove_env")

	if svc.removeCalls != 1 || svc.lastRemove != "remote-pi" {
		t.Fatalf("remove calls = %d selector=%q", svc.removeCalls, svc.lastRemove)
	}
	if app.CurrentEnv() != "remote-two" {
		t.Fatalf("CurrentEnv = %q, want remote-two", app.CurrentEnv())
	}
	if len(app.items) != 1 || app.items[0].BotName != "two-bot" {
		t.Fatalf("fallback items = %+v", app.items)
	}
	if app.Config().DefaultEnvironment != "" {
		t.Fatalf("DefaultEnvironment = %q, want cleared", app.Config().DefaultEnvironment)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(raw), `"default_environment": ""`) {
		t.Fatalf("config did not persist cleared default: %s", raw)
	}
	if app.statusError {
		t.Fatalf("unexpected deletion error: %q", app.statusText)
	}
}

func TestHomeRejectsDeletingBuiltInLocalWithoutCallingRemove(t *testing.T) {
	ctx := context.Background()
	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "remote-pi", HostPlatform: "linux"},
		},
		botsByEn: map[string][]orca.Bot{
			"local":     {{Name: "local-bot", Agent: "codex"}},
			"remote-pi": {{Name: "remote-bot", Agent: "codex"}},
		},
		chats: map[string][]orca.Chat{},
	}
	app := NewApp(svc, config.Default(), "", render.NewBuiltinFont())
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	app.HandleEvent(ctx, runeEvent('d'))
	app.HandleEvent(ctx, keyEvent(input.KeyDelete))

	if app.deleteConfirm || svc.removeCalls != 0 {
		t.Fatalf("local deletion was not rejected early: confirm=%v calls=%d", app.deleteConfirm, svc.removeCalls)
	}
	if app.CurrentEnv() != "local" || !app.statusError == false {
		t.Fatalf("local state changed unexpectedly: env=%q error=%v status=%q", app.CurrentEnv(), app.statusError, app.statusText)
	}
	if !strings.Contains(app.statusText, "不可删除") {
		t.Fatalf("friendly local deletion status missing: %q", app.statusText)
	}
}

func TestInvalidLocalHiddenAndFirstRemoteLoaded(t *testing.T) {
	ctx := context.Background()
	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "remote-pi", HostPlatform: "linux"},
		},
		botErrEn: map[string]error{"local": errors.New("connection refused")},
		botsByEn: map[string][]orca.Bot{
			"remote-pi": {{Name: "dev-bot", Agent: "codex"}},
		},
		chats: map[string][]orca.Chat{
			"remote-pi/dev-bot": {{ID: "chat-1", Title: "Main", Home: true}},
		},
	}
	app := NewApp(svc, config.Default(), "", render.NewBuiltinFont())
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	if app.CurrentEnv() != "remote-pi" {
		t.Fatalf("CurrentEnv = %q, want remote-pi", app.CurrentEnv())
	}
	if len(app.envs) != 1 || app.envs[0].IsLocal {
		t.Fatalf("invalid implicit local was not hidden: %+v", app.envs)
	}
	if app.statusError || len(app.items) != 1 {
		t.Fatalf("fallback load left error or wrong items: error=%v items=%+v", app.statusError, app.items)
	}
}

func TestInvalidLocalWithNoRemoteShowsPairingGuidance(t *testing.T) {
	ctx := context.Background()
	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
		},
		botErrEn: map[string]error{"local": errors.New("connection refused")},
		botsByEn: map[string][]orca.Bot{},
		chats:    map[string][]orca.Chat{},
	}
	app := NewApp(svc, config.Default(), "", render.NewBuiltinFont())
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	if len(app.envs) != 0 || len(app.items) != 0 {
		t.Fatalf("invalid local retained state: envs=%+v items=%+v", app.envs, app.items)
	}
	if app.statusError {
		t.Fatalf("invalid local produced unavoidable error: %q", app.statusText)
	}
	if !app.isUnpairedHome() {
		t.Fatalf("pairing guidance not active: status=%q", app.statusText)
	}
}

func TestFailedRefreshPrunesInvalidLocalAndRecovers(t *testing.T) {
	ctx := context.Background()
	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "remote-pi", HostPlatform: "linux"},
		},
		botsByEn: map[string][]orca.Bot{
			"local":     {{Name: "local-bot", Agent: "codex"}},
			"remote-pi": {{Name: "dev-bot", Agent: "codex"}},
		},
		botErrEn: map[string]error{},
		chats: map[string][]orca.Chat{
			"remote-pi/dev-bot": {{ID: "chat-1", Title: "Main", Home: true}},
		},
	}
	app := NewApp(svc, config.Default(), "", render.NewBuiltinFont())
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")
	if app.CurrentEnv() != "local" {
		t.Fatalf("setup CurrentEnv = %q, want local", app.CurrentEnv())
	}

	svc.mu.Lock()
	svc.botErrEn["local"] = errors.New("local runtime unavailable")
	svc.mu.Unlock()
	app.HandleEvent(ctx, runeEvent('6'))
	waitAsyncKind(t, app, "refresh_env")

	if app.CurrentEnv() != "remote-pi" || len(app.envs) != 1 || app.envs[0].IsLocal {
		t.Fatalf("failed local refresh did not recover: env=%q envs=%+v", app.CurrentEnv(), app.envs)
	}
	if app.statusError {
		t.Fatalf("recovery left red state: %q", app.statusText)
	}
}

func TestSwitchingRemovedNodeRecoversToNextRemote(t *testing.T) {
	ctx := context.Background()
	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "stale-node", HostPlatform: "linux"},
			{ID: "r2", Name: "next-node", HostPlatform: "linux"},
		},
		botsByEn: map[string][]orca.Bot{
			"stale-node": {{Name: "stale-bot", Agent: "codex"}},
			"next-node":  {{Name: "next-bot", Agent: "codex"}},
		},
		botErrEn: map[string]error{},
		chats: map[string][]orca.Chat{
			"next-node/next-bot": {{ID: "chat-next", Title: "Next", Home: true}},
		},
	}
	app := NewApp(svc, config.Default(), "", render.NewBuiltinFont())
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")
	if app.CurrentEnv() != "local" {
		t.Fatalf("setup CurrentEnv = %q, want local", app.CurrentEnv())
	}

	svc.mu.Lock()
	svc.envs = []orca.Environment{
		{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
		{ID: "r2", Name: "next-node", HostPlatform: "linux"},
	}
	svc.botErrEn["stale-node"] = errors.New("environment removed")
	svc.mu.Unlock()

	app.HandleEvent(ctx, runeEvent('4'))
	waitAsyncKind(t, app, "refresh_env")

	if app.CurrentEnv() != "next-node" {
		t.Fatalf("stale switch did not recover: CurrentEnv=%q", app.CurrentEnv())
	}
	if app.statusError {
		t.Fatalf("stale switch left red state: %q", app.statusText)
	}
	if len(app.items) != 1 || app.items[0].BotName != "next-bot" {
		t.Fatalf("fallback items = %+v", app.items)
	}
}

func TestHomeDeleteFailureKeepsDefaultAndShowsConciseError(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default()
	cfg.DefaultEnvironment = "remote-pi"
	svc := &fakeService{
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "r1", Name: "remote-pi", HostPlatform: "linux"},
		},
		botsByEn: map[string][]orca.Bot{
			"remote-pi": {{Name: "dev-bot", Agent: "codex"}},
		},
		chats:     map[string][]orca.Chat{},
		removeErr: errors.New("permission denied"),
	}
	app := NewApp(svc, cfg, "", render.NewBuiltinFont())
	app.StartInitialLoad(ctx)
	waitAsyncKind(t, app, "init")

	app.HandleEvent(ctx, keyEvent(input.KeyDelete))
	app.HandleEvent(ctx, keyEvent(input.KeyEnter))
	waitAsyncKind(t, app, "remove_env")

	if svc.removeCalls != 1 {
		t.Fatalf("remove calls = %d, want 1", svc.removeCalls)
	}
	if !app.statusError || !strings.Contains(app.statusText, "删除失败") {
		t.Fatalf("concise deletion error missing: error=%v status=%q", app.statusError, app.statusText)
	}
	if app.Config().DefaultEnvironment != "remote-pi" {
		t.Fatalf("failed deletion cleared DefaultEnvironment: %q", app.Config().DefaultEnvironment)
	}
}
