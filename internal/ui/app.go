package ui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/wuji/cardputer-orca-bot/internal/config"
	"github.com/wuji/cardputer-orca-bot/internal/input"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

// View identifies the active screen in the 320x170 UI.
type View int

const (
	ViewHome View = iota
	ViewChat
	ViewPair
	ViewSettings
	ViewInstall
)

// ChatListItem flattens a Bot and one of its Chats for quick 1-click selection
// on the compact 320x170 handheld screen.
type ChatListItem struct {
	Env        string
	BotName    string
	BotAgent   string
	ChatID     string
	ChatTitle  string
	Preview    string
	UpdatedAt  int64
	Home       bool
	RemoteHost string
}

type asyncResult struct {
	kind          string
	envs          []orca.Environment
	items         []ChatListItem
	transcript    *orca.Transcript
	envName       string
	sessionID     string
	statusMsg     string
	err           error
	resolution    orca.Resolution
	hasResolution bool
	progress      orca.InstallProgress
	cancelled     bool
	fromSettings  bool
	autoOpenPair  bool
	unpaired      bool
	resetOrcaBin  bool
	loadErr       error
}

// App encapsulates the entire UI state machine, rendering, and async Orca calls.
type App struct {
	svc        orca.Service
	cfg        config.Config
	cfgPath    string
	font       *render.FontRenderer
	onReloadFn func(config.Config)

	// Provisioner & Managed Orca CLI state
	provisioner   orca.Provisioner
	explicitBin   bool
	onBinResolved func(string)
	resolution    orca.Resolution
	hasResolved   bool

	// Install / Update view state (ViewInstall)
	installMode          bool
	installFromSettings  bool
	installHadWorkingCLI bool
	installCancel        context.CancelFunc
	installProgress      orca.InstallProgress
	installErr           string
	installCancelled     bool

	view     View
	prevView View
	quit     bool
	dirty    bool

	// Environments & Bot/Chat browser state
	envs       []orca.Environment
	envIdx     int
	items      []ChatListItem
	itemIdx    int
	itemScroll int

	// Active chat state
	activeItem   *ChatListItem
	messages     []orca.Message
	chatScroll   int
	chatMaxScr   int
	chatAtBottom bool
	chatInput    *input.TextInput
	sending      bool

	// Pair environment form state
	pairFocus int // 0=name, 1=code, 2=submit
	pairName  *input.TextInput
	pairCode  *input.TextInput
	pairing   bool

	// Settings & Help state
	settingsTab      int // 0=config, 1=help
	settingsIdx      int
	settingsScroll   int
	settingsEditing  bool
	settingsInput    *input.TextInput
	uninstallConfirm bool
	uninstalling     bool
	helpScroll       int

	// Global status / loading / exit confirm
	busy        bool
	statusText  string
	statusError bool
	escConfirm  time.Time

	resultsCh chan asyncResult
}

// NewApp creates a new UI application controller.
func NewApp(svc orca.Service, cfg config.Config, cfgPath string, font *render.FontRenderer) *App {
	cfg.Normalize()
	if font == nil {
		font = render.LoadFont(cfg.FontPath, cfg.FontSize)
	}
	return &App{
		svc:           svc,
		cfg:           cfg,
		cfgPath:       cfgPath,
		font:          font,
		view:          ViewHome,
		dirty:         true,
		chatAtBottom:  true,
		chatInput:     input.NewTextInput(400),
		pairName:      input.NewTextInput(48),
		pairCode:      input.NewTextInput(256),
		settingsInput: input.NewTextInput(256),
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
		},
		resultsCh: make(chan asyncResult, 32),
	}
}

// SetProvisioner configures Managed Orca CLI discovery, installation, update, and uninstall.
// Leaving it nil (e.g. --demo mode) preserves the direct startup flow without CLI provisioning.
func (a *App) SetProvisioner(p orca.Provisioner, explicitBin bool, onBinResolved func(string)) {
	a.provisioner = p
	a.explicitBin = explicitBin
	a.onBinResolved = onBinResolved
}

// Resolution returns the latest Orca CLI resolution state.
func (a *App) Resolution() orca.Resolution {
	return a.resolution
}

// SetConfigChangeCallback registers a hook invoked when settings like font or orca_bin change.
func (a *App) SetConfigChangeCallback(fn func(config.Config)) {
	a.onReloadFn = fn
}

func (a *App) SetFont(f *render.FontRenderer) {
	if f != nil {
		a.font = f
		a.dirty = true
	}
}

func (a *App) Config() config.Config {
	return a.cfg
}

func (a *App) View() View {
	return a.view
}

func (a *App) ShouldQuit() bool {
	return a.quit
}

func (a *App) Dirty() bool {
	return a.dirty
}

func (a *App) ClearDirty() {
	a.dirty = false
}

func (a *App) Results() <-chan asyncResult {
	return a.resultsCh
}

func (a *App) CurrentEnv() string {
	if len(a.envs) == 0 || a.envIdx < 0 || a.envIdx >= len(a.envs) {
		return "local"
	}
	return a.envs[a.envIdx].Name
}

// StartInitialLoad triggers background CLI resolution (when a Provisioner is configured)
// and fetches environments, bots, and chats.
func (a *App) StartInitialLoad(ctx context.Context) {
	a.busy = true
	a.statusError = false
	a.dirty = true

	if a.provisioner == nil {
		a.statusText = "正在连接 Orca..."
		defaultEnv := a.cfg.DefaultEnvironment
		go func() {
			envs, envErr := a.svc.ListEnvironments(ctx)
			if len(envs) == 0 {
				envs = []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}
			}
			targetEnv := defaultEnv
			found := false
			for _, e := range envs {
				if e.Name == targetEnv {
					found = true
					break
				}
			}
			if !found {
				targetEnv = envs[0].Name
			}

			items, err := a.fetchBotChats(ctx, targetEnv)
			if err == nil && envErr != nil {
				err = envErr
			}
			a.resultsCh <- asyncResult{
				kind:    "init",
				envs:    envs,
				envName: targetEnv,
				items:   items,
				err:     err,
			}
		}()
		return
	}

	a.statusText = "正在探测 Orca CLI..."
	prov := a.provisioner
	cfgBin := a.cfg.OrcaBin
	explicit := a.explicitBin
	defaultEnv := a.cfg.DefaultEnvironment
	onBin := a.onBinResolved

	go func() {
		res, resolveErr := prov.Resolve(ctx, cfgBin, explicit)
		if resolveErr != nil || res.Source == orca.SourceNone {
			a.resultsCh <- asyncResult{
				kind:          "resolve_missing",
				resolution:    res,
				hasResolution: true,
				err:           resolveErr,
			}
			return
		}
		if onBin != nil && res.BinPath != "" {
			onBin(res.BinPath)
		}

		envs, targetEnv, items, autoOpenPair, unpaired, loadErr := a.loadEnvironmentsAndBots(ctx, defaultEnv, false)
		a.resultsCh <- asyncResult{
			kind:          "init",
			resolution:    res,
			hasResolution: true,
			envs:          envs,
			envName:       targetEnv,
			items:         items,
			autoOpenPair:  autoOpenPair,
			unpaired:      unpaired,
			err:           loadErr,
		}
	}()
}

func (a *App) loadEnvironmentsAndBots(ctx context.Context, defaultEnv string, fromInstall bool) (
	envs []orca.Environment,
	targetEnv string,
	items []ChatListItem,
	autoOpenPair bool,
	unpaired bool,
	err error,
) {
	envs, envErr := a.svc.ListEnvironments(ctx)
	if len(envs) == 0 {
		envs = []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}
	}

	firstRemote, hasRemote := findFirstRemoteEnv(envs)
	if !hasRemote {
		targetEnv = envs[0].Name
		if fromInstall {
			return envs, targetEnv, nil, true, true, envErr
		}
		localItems, botErr := a.fetchBotChats(ctx, targetEnv)
		if botErr == nil && len(localItems) > 0 {
			return envs, targetEnv, localItems, false, false, envErr
		}
		if envErr != nil {
			return envs, targetEnv, nil, false, false, envErr
		}
		return envs, targetEnv, nil, false, true, nil
	}

	if defaultEnv != "" && defaultEnv != "local" && hasEnvByName(envs, defaultEnv) {
		targetEnv = defaultEnv
		items, botErr := a.fetchBotChats(ctx, targetEnv)
		if botErr == nil {
			botErr = envErr
		}
		return envs, targetEnv, items, false, false, botErr
	}

	if fromInstall {
		targetEnv = firstRemote.Name
		items, botErr := a.fetchBotChats(ctx, targetEnv)
		if botErr == nil {
			botErr = envErr
		}
		return envs, targetEnv, items, false, false, botErr
	}

	if defaultEnv == "local" && hasEnvByName(envs, "local") {
		localItems, localErr := a.fetchBotChats(ctx, "local")
		if localErr == nil && len(localItems) > 0 {
			return envs, "local", localItems, false, false, envErr
		}
	}

	targetEnv = firstRemote.Name
	items, botErr := a.fetchBotChats(ctx, targetEnv)
	if botErr == nil {
		botErr = envErr
	}
	return envs, targetEnv, items, false, false, botErr
}

func findFirstRemoteEnv(envs []orca.Environment) (orca.Environment, bool) {
	for _, e := range envs {
		if !e.IsLocal && strings.TrimSpace(e.Name) != "" && e.Name != "local" {
			return e, true
		}
	}
	return orca.Environment{}, false
}

func hasEnvByName(envs []orca.Environment, name string) bool {
	for _, e := range envs {
		if e.Name == name {
			return true
		}
	}
	return false
}

func (a *App) hasRemoteEnvs() bool {
	_, ok := findFirstRemoteEnv(a.envs)
	return ok
}

func (a *App) isUnpairedHome() bool {
	return a.provisioner != nil &&
		a.hasResolved &&
		a.resolution.Source != orca.SourceNone &&
		!a.hasRemoteEnvs() &&
		len(a.items) == 0 &&
		!a.busy &&
		!a.statusError
}

// LoadInitialSync synchronously loads environments and bot chats (for tests and screenshot export).
func (a *App) LoadInitialSync(ctx context.Context) error {
	envs, envErr := a.svc.ListEnvironments(ctx)
	if len(envs) > 0 {
		a.envs = envs
	}
	a.selectEnvByName(a.cfg.DefaultEnvironment)
	items, err := a.fetchBotChats(ctx, a.CurrentEnv())
	a.items = items
	a.itemIdx = 0
	a.itemScroll = 0
	a.busy = false
	a.dirty = true
	if err != nil {
		a.setError(err.Error())
		return err
	}
	if envErr != nil {
		a.setError(envErr.Error())
		return envErr
	}
	a.setStatus(fmt.Sprintf("已加载 %d 个会话", len(items)))
	return nil
}

// OpenSelectedChatSync opens the currently selected item synchronously (for tests and screenshots).
func (a *App) OpenSelectedChatSync(ctx context.Context) error {
	if len(a.items) == 0 || a.itemIdx < 0 || a.itemIdx >= len(a.items) {
		return fmt.Errorf("no chat selected")
	}
	item := a.items[a.itemIdx]
	a.activeItem = &item
	a.view = ViewChat
	a.chatAtBottom = true
	a.chatScroll = 0
	tr, err := a.svc.ReadMessages(ctx, item.Env, item.ChatID, a.cfg.MessageLimit)
	if err != nil {
		a.setError(err.Error())
		return err
	}
	a.messages = tr.Messages
	a.dirty = true
	a.setStatus("已同步")
	return nil
}

func (a *App) fetchBotChats(ctx context.Context, env string) ([]ChatListItem, error) {
	bots, err := a.svc.ListBots(ctx, env)
	if err != nil {
		return nil, err
	}
	var items []ChatListItem
	for _, bot := range bots {
		targetEnv := bot.TargetEnvironment(env)
		remoteHost := ""
		if bot.Server != nil && bot.Server.Name != "" {
			remoteHost = bot.Server.Name
		}
		chats, chatErr := a.svc.ListChats(ctx, targetEnv, bot.Name)
		if chatErr != nil || len(chats) == 0 {
			preview := bot.Specialty
			if chatErr != nil {
				preview = "读取会话失败: " + chatErr.Error()
			}
			items = append(items, ChatListItem{
				Env:        targetEnv,
				BotName:    bot.Name,
				BotAgent:   bot.Agent,
				ChatTitle:  "Home",
				Preview:    preview,
				RemoteHost: remoteHost,
			})
			continue
		}
		for _, ch := range chats {
			if ch.Closed {
				continue
			}
			items = append(items, ChatListItem{
				Env:        targetEnv,
				BotName:    bot.Name,
				BotAgent:   bot.Agent,
				ChatID:     ch.ID,
				ChatTitle:  ch.DisplayTitle(),
				Preview:    sanitizeOneLine(ch.Preview()),
				UpdatedAt:  ch.LastActivityAt,
				Home:       ch.Home,
				RemoteHost: remoteHost,
			})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].UpdatedAt != items[j].UpdatedAt {
			return items[i].UpdatedAt > items[j].UpdatedAt
		}
		return items[i].Home && !items[j].Home
	})
	return items, nil
}

func (a *App) selectEnvByName(name string) {
	for i, e := range a.envs {
		if e.Name == name {
			a.envIdx = i
			return
		}
	}
	a.envIdx = 0
}

// HandleAsyncResult processes a completed background Orca CLI call on the UI goroutine.
func (a *App) HandleAsyncResult(res asyncResult) {
	a.dirty = true
	switch res.kind {
	case "resolve_missing":
		a.busy = false
		if res.hasResolution {
			a.resolution = res.resolution
			a.hasResolved = true
		}
		a.view = ViewInstall
		a.installMode = false
		a.installFromSettings = false
		a.installCancelled = false
		if res.err != nil {
			a.installErr = res.err.Error()
			a.setError(res.err.Error())
		} else {
			a.installErr = ""
			if !res.resolution.CanAutoInstall {
				a.setStatus("当前平台不支持自动安装")
			} else {
				a.setStatus("未检测到 Orca CLI，按 Enter 开始安装")
			}
		}
	case "init":
		a.busy = false
		if res.hasResolution {
			a.resolution = res.resolution
			a.hasResolved = true
		}
		if len(res.envs) > 0 {
			a.envs = res.envs
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0
		if res.err != nil {
			a.setError(res.err.Error())
		} else if res.unpaired {
			a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
		} else {
			a.setStatus(fmt.Sprintf("%s · %d 个会话", a.CurrentEnv(), len(res.items)))
		}
	case "install_progress":
		if a.installMode {
			a.installProgress = res.progress
		}
	case "install_done":
		a.installMode = false
		a.installCancel = nil
		a.busy = false
		if res.cancelled {
			a.installCancelled = true
			a.installErr = ""
			a.setStatus("安装已取消，已清理临时文件")
			return
		}
		if res.err != nil {
			a.installCancelled = false
			a.installErr = res.err.Error()
			a.setError("安装失败: " + res.err.Error())
			return
		}
		a.installCancelled = false
		a.installErr = ""
		a.explicitBin = false
		if res.hasResolution {
			a.resolution = res.resolution
			a.hasResolved = true
		}
		if len(res.envs) > 0 {
			a.envs = res.envs
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0

		fromSettings := res.fromSettings
		hadWorking := a.installHadWorkingCLI
		a.installFromSettings = false
		a.installHadWorkingCLI = false

		if fromSettings && hadWorking {
			a.view = ViewSettings
			a.setStatus("托管 Orca CLI 更新完成")
		} else if res.autoOpenPair {
			a.view = ViewPair
			a.pairFocus = 0
			a.setStatus("Orca CLI 已就绪，请配对远程主机")
		} else {
			a.view = ViewHome
			if res.loadErr != nil {
				a.setError(res.loadErr.Error())
			} else if res.unpaired {
				a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
			} else {
				a.setStatus(fmt.Sprintf("安装完成 · %s (%d 个会话)", a.CurrentEnv(), len(res.items)))
			}
		}
	case "uninstall_done":
		a.uninstalling = false
		a.uninstallConfirm = false
		a.busy = false
		if res.err != nil && !res.hasResolution {
			a.setError("卸载失败: " + res.err.Error())
			return
		}
		if res.resetOrcaBin {
			a.cfg.OrcaBin = ""
			a.explicitBin = false
			a.saveConfig()
		}
		if res.hasResolution {
			a.resolution = res.resolution
			a.hasResolved = true
		}
		if res.resolution.Source == orca.SourceNone {
			a.items = nil
			a.envs = []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}
			a.envIdx = 0
			a.installMode = false
			a.installFromSettings = false
			a.installCancelled = false
			a.installErr = ""
			a.view = ViewInstall
			a.setStatus("已卸载托管 Orca CLI")
			return
		}
		if len(res.envs) > 0 {
			a.envs = res.envs
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0
		if a.prevView == ViewInstall {
			a.prevView = ViewHome
		}
		if res.resolution.Source == orca.SourceGlobal {
			a.setStatus("已卸载托管副本，已切换至全局 Orca CLI")
		} else {
			a.setStatus("已卸载托管副本，已切换至自定义 Orca CLI")
		}
	case "reprobe_done":
		a.busy = false
		if res.hasResolution {
			a.resolution = res.resolution
			a.hasResolved = true
		}
		if res.err != nil {
			a.setError("探测失败: " + res.err.Error())
			if res.resolution.Source == orca.SourceNone {
				a.prevView = ViewInstall
			}
			return
		}
		if res.resolution.Source == orca.SourceNone {
			a.prevView = ViewInstall
			a.setStatus("未找到可用的 Orca CLI")
			return
		}
		if len(res.envs) > 0 {
			a.envs = res.envs
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0
		if a.prevView == ViewInstall {
			a.prevView = ViewHome
		}
		a.setStatus("配置已保存，已切换 Orca CLI")
	case "refresh_env":
		a.busy = false
		if res.err != nil {
			if a.provisioner != nil && !a.hasRemoteEnvs() && res.envName == "local" {
				a.items = nil
				a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
				return
			}
			a.setError(res.err.Error())
			return
		}
		if res.envName == a.CurrentEnv() {
			a.items = res.items
			if a.itemIdx >= len(a.items) {
				a.itemIdx = maxInt(0, len(a.items)-1)
			}
			a.itemScroll = 0
			if a.provisioner != nil && !a.hasRemoteEnvs() && len(res.items) == 0 {
				a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
			} else {
				a.setStatus(fmt.Sprintf("%s · %d 个会话", a.CurrentEnv(), len(res.items)))
			}
		}
	case "pair":
		a.pairing = false
		a.busy = false
		if res.err != nil {
			a.setError("配对失败: " + res.err.Error())
			return
		}
		if len(res.envs) > 0 {
			a.envs = res.envs
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0
		a.view = ViewHome
		a.pairName.Clear()
		a.pairCode.Clear()
		a.setStatus("已配对 " + res.envName)
	case "read_chat":
		a.busy = false
		if res.err != nil {
			a.setError("读取失败: " + res.err.Error())
			return
		}
		if a.activeItem != nil && a.activeItem.ChatID == res.sessionID && res.transcript != nil {
			a.messages = res.transcript.Messages
			a.chatAtBottom = true
			st := "已同步"
			if res.transcript.State == "working" {
				st = "Bot 思考中..."
			}
			a.setStatus(st)
		}
	case "send_done":
		a.sending = false
		a.busy = false
		if res.err != nil {
			a.setError(res.err.Error())
			return
		}
		if a.activeItem != nil && a.activeItem.ChatID == res.sessionID && res.transcript != nil {
			a.messages = res.transcript.Messages
			a.chatAtBottom = true
		}
		if res.statusMsg != "" {
			a.setStatus(res.statusMsg)
		} else {
			a.setStatus("回复已送达")
		}
	}
}

// HandleEvent routes keyboard, committed text, and quit events to the active view.
func (a *App) HandleEvent(ctx context.Context, ev input.Event) {
	if ev.Kind == input.EventQuit {
		a.cancelActiveInstall()
		a.quit = true
		return
	}

	if ev.Kind == input.EventTextCommit {
		a.handleTextCommit(ev.Text)
		return
	}

	if ev.Kind != input.EventKey {
		return
	}
	k := ev.Key

	// Global quit shortcut Ctrl+Q
	if k.Mods&input.ModCtrl != 0 && k.Code == input.KeyRune && unicode.ToLower(k.Rune) == 'q' {
		a.cancelActiveInstall()
		a.quit = true
		return
	}

	// Global Help/Settings toggle: F1 or dedicated Help key (fn+H on CardputerZero)
	if k.Code == input.KeyF1 || k.Code == input.KeyHelp || (k.Mods&input.ModAlt != 0 && unicode.ToLower(k.Rune) == 'h') {
		if !a.installMode && !a.uninstalling && !a.uninstallConfirm {
			a.toggleSettings(1)
		}
		return
	}

	switch a.view {
	case ViewHome:
		a.handleHomeKey(ctx, k)
	case ViewChat:
		a.handleChatKey(ctx, k)
	case ViewPair:
		a.handlePairKey(ctx, k)
	case ViewSettings:
		a.handleSettingsKey(ctx, k)
	case ViewInstall:
		a.handleInstallKey(ctx, k)
	}
}

func (a *App) handleTextCommit(text string) {
	if text == "" {
		return
	}
	switch a.view {
	case ViewChat:
		if !a.sending && a.chatInput.InsertText(text) {
			a.dirty = true
		}
	case ViewPair:
		if a.pairFocus == 0 && a.pairName.InsertText(text) {
			a.dirty = true
		} else if a.pairFocus == 1 && a.pairCode.InsertText(text) {
			a.dirty = true
		}
	case ViewSettings:
		if a.settingsEditing && a.settingsInput.InsertText(text) {
			a.dirty = true
		}
	}
}

func (a *App) handleHomeKey(ctx context.Context, k input.KeyEvent) {
	// Per CP0_keys.md: when not in text input mode, F/Z/X/C also act as Up/Left/Down/Right!
	navCode := k.Code
	if k.Code == input.KeyRune && k.Mods == 0 {
		switch unicode.ToLower(k.Rune) {
		case 'f':
			navCode = input.KeyUp
		case 'x':
			navCode = input.KeyDown
		case 'z':
			navCode = input.KeyLeft
		case 'c':
			navCode = input.KeyRight
		case '4':
			a.cycleEnvironment(ctx, 1)
			return
		case '5', 'p':
			a.openPairView()
			return
		case '6', 'r':
			a.triggerRefreshEnv(ctx)
			return
		case '7', 's':
			a.toggleSettings(0)
			return
		case '8', 'h':
			a.toggleSettings(1)
			return
		}
	}

	if k.Mods&input.ModCtrl != 0 && k.Code == input.KeyRune && unicode.ToLower(k.Rune) == 'r' {
		a.triggerRefreshEnv(ctx)
		return
	}

	switch navCode {
	case input.KeyUp:
		if a.itemIdx > 0 {
			a.itemIdx--
			a.dirty = true
		}
	case input.KeyDown:
		if a.itemIdx < len(a.items)-1 {
			a.itemIdx++
			a.dirty = true
		}
	case input.KeyPageUp:
		a.itemIdx = maxInt(0, a.itemIdx-3)
		a.dirty = true
	case input.KeyPageDown:
		if len(a.items) > 0 {
			a.itemIdx = minInt(len(a.items)-1, a.itemIdx+3)
			a.dirty = true
		}
	case input.KeyLeft:
		a.cycleEnvironment(ctx, -1)
	case input.KeyRight, input.KeyTab:
		a.cycleEnvironment(ctx, 1)
	case input.KeyF5:
		a.triggerRefreshEnv(ctx)
	case input.KeyEnter:
		a.openSelectedChat(ctx)
	case input.KeyEscape:
		now := time.Now()
		if !a.escConfirm.IsZero() && now.Sub(a.escConfirm) < 2*time.Second {
			a.quit = true
			return
		}
		a.escConfirm = now
		a.setStatus("再按一次 ESC 退出应用")
	}
}

func (a *App) cycleEnvironment(ctx context.Context, delta int) {
	if len(a.envs) <= 1 {
		a.setStatus("仅 1 个节点，按 5 配对远程主机")
		return
	}
	a.envIdx = (a.envIdx + delta + len(a.envs)) % len(a.envs)
	a.itemIdx = 0
	a.itemScroll = 0
	a.dirty = true
	a.triggerRefreshEnv(ctx)
}

func (a *App) triggerRefreshEnv(ctx context.Context) {
	env := a.CurrentEnv()
	a.busy = true
	a.statusError = false
	a.statusText = "刷新 " + env + "..."
	a.dirty = true
	go func() {
		items, err := a.fetchBotChats(ctx, env)
		a.resultsCh <- asyncResult{
			kind:    "refresh_env",
			envName: env,
			items:   items,
			err:     err,
		}
	}()
}

func (a *App) openSelectedChat(ctx context.Context) {
	if len(a.items) == 0 || a.itemIdx < 0 || a.itemIdx >= len(a.items) {
		return
	}
	item := a.items[a.itemIdx]
	if item.ChatID == "" {
		a.setError("该 Bot 暂无可用会话 ID")
		return
	}
	a.activeItem = &item
	a.messages = nil
	a.chatScroll = 0
	a.chatAtBottom = true
	a.view = ViewChat
	a.dirty = true
	a.triggerReadChat(ctx)
}

func (a *App) triggerReadChat(ctx context.Context) {
	if a.activeItem == nil {
		return
	}
	env := a.activeItem.Env
	sid := a.activeItem.ChatID
	limit := a.cfg.MessageLimit
	a.busy = true
	a.statusError = false
	a.statusText = "同步消息..."
	a.dirty = true

	go func() {
		tr, err := a.svc.ReadMessages(ctx, env, sid, limit)
		a.resultsCh <- asyncResult{
			kind:       "read_chat",
			sessionID:  sid,
			transcript: tr,
			err:        err,
		}
	}()
}

func (a *App) handleChatKey(ctx context.Context, k input.KeyEvent) {
	if k.Code == input.KeyEscape {
		a.view = ViewHome
		a.escConfirm = time.Time{}
		a.dirty = true
		return
	}

	if k.Code == input.KeyF5 || (k.Mods&input.ModCtrl != 0 && k.Code == input.KeyRune && unicode.ToLower(k.Rune) == 'r') {
		a.triggerReadChat(ctx)
		return
	}

	// Scroll history without leaving the single-line input box.
	switch k.Code {
	case input.KeyUp:
		a.scrollChat(-24)
		return
	case input.KeyDown:
		a.scrollChat(24)
		return
	case input.KeyPageUp:
		a.scrollChat(-84)
		return
	case input.KeyPageDown:
		a.scrollChat(84)
		return
	case input.KeyEnter:
		a.submitChatMessage(ctx)
		return
	}

	if !a.sending && a.chatInput.HandleKey(k) {
		a.dirty = true
	}
}

func (a *App) scrollChat(deltaPx int) {
	if a.chatMaxScr <= 0 {
		a.chatScroll = 0
		a.chatAtBottom = true
		return
	}
	if a.chatAtBottom {
		a.chatScroll = a.chatMaxScr
	}
	a.chatScroll += deltaPx
	if a.chatScroll < 0 {
		a.chatScroll = 0
	}
	if a.chatScroll >= a.chatMaxScr {
		a.chatScroll = a.chatMaxScr
		a.chatAtBottom = true
	} else {
		a.chatAtBottom = false
	}
	a.dirty = true
}

func (a *App) submitChatMessage(ctx context.Context) {
	if a.sending || a.activeItem == nil {
		return
	}
	text := strings.TrimSpace(a.chatInput.Value())
	if text == "" {
		return
	}
	a.chatInput.Clear()
	a.messages = append(a.messages, orca.Message{Role: "user", Text: text})
	a.chatAtBottom = true
	a.sending = true
	a.busy = true
	a.statusError = false
	a.statusText = "发送中..."
	a.dirty = true

	env := a.activeItem.Env
	sid := a.activeItem.ChatID
	timeout := a.cfg.WaitTimeoutSec
	limit := a.cfg.MessageLimit

	go func() {
		sendRes, err := a.svc.SendMessage(ctx, env, sid, text)
		if err != nil {
			a.resultsCh <- asyncResult{kind: "send_done", sessionID: sid, err: fmt.Errorf("发送失败: %w", err)}
			return
		}
		var statusMsg string
		if sendRes.RequestID != "" {
			waitRes, wErr := a.svc.WaitRequest(ctx, env, sendRes.RequestID, timeout)
			if wErr != nil {
				statusMsg = "已发送 (等待异常)"
			} else if waitRes.TimedOut {
				statusMsg = "Bot 仍在处理，按 Ctrl+R 刷新"
			} else {
				statusMsg = "回复已送达"
			}
		}
		tr, rErr := a.svc.ReadMessages(ctx, env, sid, limit)
		if rErr != nil {
			a.resultsCh <- asyncResult{kind: "send_done", sessionID: sid, err: fmt.Errorf("已发送，但读取失败: %w", rErr)}
			return
		}
		a.resultsCh <- asyncResult{
			kind:       "send_done",
			sessionID:  sid,
			transcript: tr,
			statusMsg:  statusMsg,
		}
	}()
}

func (a *App) openPairView() {
	a.view = ViewPair
	a.pairFocus = 0
	a.dirty = true
}

func (a *App) handlePairKey(ctx context.Context, k input.KeyEvent) {
	if k.Code == input.KeyEscape {
		a.view = ViewHome
		if a.provisioner != nil && a.hasResolved && a.resolution.Source != orca.SourceNone && !a.hasRemoteEnvs() && len(a.items) == 0 {
			a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
		}
		a.dirty = true
		return
	}
	switch k.Code {
	case input.KeyTab, input.KeyDown:
		a.pairFocus = (a.pairFocus + 1) % 3
		a.dirty = true
		return
	case input.KeyUp:
		a.pairFocus = (a.pairFocus + 2) % 3
		a.dirty = true
		return
	case input.KeyEnter:
		if a.pairFocus == 0 {
			a.pairFocus = 1
			a.dirty = true
			return
		}
		a.submitPair(ctx)
		return
	}
	if a.pairing {
		return
	}
	if a.pairFocus == 0 && a.pairName.HandleKey(k) {
		a.dirty = true
	} else if a.pairFocus == 1 && a.pairCode.HandleKey(k) {
		a.dirty = true
	}
}

func (a *App) submitPair(ctx context.Context) {
	if a.pairing {
		return
	}
	name := strings.TrimSpace(a.pairName.Value())
	code := strings.TrimSpace(a.pairCode.Value())
	if name == "" || code == "" {
		a.setError("请填写节点名称与 orca://pair 配对码")
		return
	}
	a.pairing = true
	a.busy = true
	a.statusError = false
	a.statusText = "正在配对 " + name + "..."
	a.dirty = true

	go func() {
		_, err := a.svc.AddEnvironment(ctx, name, code)
		if err != nil {
			a.resultsCh <- asyncResult{kind: "pair", err: err}
			return
		}
		envs, _ := a.svc.ListEnvironments(ctx)
		items, itemsErr := a.fetchBotChats(ctx, name)
		a.resultsCh <- asyncResult{
			kind:    "pair",
			envs:    envs,
			envName: name,
			items:   items,
			err:     itemsErr,
		}
	}()
}

func (a *App) cancelActiveInstall() {
	if a.installCancel != nil {
		a.installCancel()
	}
}

func (a *App) startInstall(ctx context.Context, fromSettings bool) {
	if a.provisioner == nil || a.installMode {
		return
	}
	if !a.resolution.CanAutoInstall {
		a.setStatus("当前平台不支持自动安装")
		return
	}

	installCtx, cancel := context.WithCancel(ctx)
	a.installCancel = cancel
	a.installMode = true
	a.installFromSettings = fromSettings
	a.installHadWorkingCLI = a.hasResolved && a.resolution.Source != orca.SourceNone
	a.installErr = ""
	a.installCancelled = false
	a.installProgress = orca.InstallProgress{
		Stage:   orca.StageChecksums,
		Message: "正在准备下载...",
		Total:   -1,
	}
	a.busy = true
	a.statusError = false
	a.statusText = "正在安装托管 Orca CLI..."
	a.view = ViewInstall
	a.dirty = true

	prov := a.provisioner
	baseURL := a.cfg.OrcaReleaseBaseURL
	defaultEnv := a.cfg.DefaultEnvironment
	onBin := a.onBinResolved

	go func() {
		defer cancel()
		onProgress := func(p orca.InstallProgress) {
			// Leave headroom in resultsCh so terminal results are never blocked by progress bursts.
			if len(a.resultsCh) >= cap(a.resultsCh)-6 {
				return
			}
			select {
			case a.resultsCh <- asyncResult{kind: "install_progress", progress: p}:
			default:
			}
		}

		res, err := prov.Install(installCtx, orca.InstallOptions{ReleaseBaseURL: baseURL}, onProgress)
		if err != nil {
			cancelled := errors.Is(err, context.Canceled) || installCtx.Err() != nil
			a.resultsCh <- asyncResult{
				kind:         "install_done",
				err:          err,
				cancelled:    cancelled,
				fromSettings: fromSettings,
			}
			return
		}

		if onBin != nil && res.BinPath != "" {
			onBin(res.BinPath)
		}

		envs, targetEnv, items, autoOpenPair, unpaired, loadErr := a.loadEnvironmentsAndBots(ctx, defaultEnv, true)
		a.resultsCh <- asyncResult{
			kind:          "install_done",
			resolution:    res,
			hasResolution: true,
			envs:          envs,
			envName:       targetEnv,
			items:         items,
			autoOpenPair:  autoOpenPair,
			unpaired:      unpaired,
			fromSettings:  fromSettings,
			loadErr:       loadErr,
		}
	}()
}

func (a *App) handleInstallKey(ctx context.Context, k input.KeyEvent) {
	if a.installMode {
		if k.Code == input.KeyEscape {
			a.cancelActiveInstall()
			a.setStatus("正在取消安装...")
		}
		return
	}

	if k.Code == input.KeyRune && k.Mods == 0 {
		switch unicode.ToLower(k.Rune) {
		case '7', 's':
			if a.installFromSettings {
				a.installFromSettings = false
				a.installErr = ""
				a.installCancelled = false
				a.statusError = false
				a.view = ViewSettings
				a.settingsTab = 0
				a.dirty = true
				return
			}
			a.toggleSettings(0)
			return
		case '8', 'h':
			a.toggleSettings(1)
			return
		}
	}

	switch k.Code {
	case input.KeyEnter:
		if a.resolution.CanAutoInstall {
			a.startInstall(ctx, a.installFromSettings)
		} else {
			a.setStatus("当前平台不支持自动安装，请按 7/S 修改配置")
		}
	case input.KeyEscape:
		if a.installFromSettings {
			a.installFromSettings = false
			a.installErr = ""
			a.installCancelled = false
			a.statusError = false
			a.view = ViewSettings
			a.dirty = true
			return
		}
		now := time.Now()
		if !a.escConfirm.IsZero() && now.Sub(a.escConfirm) < 2*time.Second {
			a.quit = true
			return
		}
		a.escConfirm = now
		a.setStatus("再按一次 ESC 退出应用")
	}
}

func (a *App) startUninstall(ctx context.Context) {
	if a.provisioner == nil || a.uninstalling {
		return
	}
	a.uninstalling = true
	a.uninstallConfirm = false
	a.busy = true
	a.statusError = false
	a.statusText = "正在卸载托管 Orca CLI..."
	a.dirty = true

	prov := a.provisioner
	prevManagedPath := a.resolution.ManagedPath
	if prevManagedPath == "" && a.resolution.Source == orca.SourceManaged {
		prevManagedPath = a.resolution.BinPath
	}
	cfgBin := a.cfg.OrcaBin
	explicit := a.explicitBin
	defaultEnv := a.cfg.DefaultEnvironment
	onBin := a.onBinResolved

	resetOrcaBin := orca.IsManagedPath(cfgBin, prevManagedPath)
	resolveBin := cfgBin
	resolveExplicit := explicit
	if resetOrcaBin {
		resolveBin = ""
		resolveExplicit = false
	}

	go func() {
		if err := prov.Uninstall(ctx); err != nil {
			a.resultsCh <- asyncResult{
				kind: "uninstall_done",
				err:  err,
			}
			return
		}

		newRes, resolveErr := prov.Resolve(ctx, resolveBin, resolveExplicit)
		if resolveErr != nil || newRes.Source == orca.SourceNone {
			a.resultsCh <- asyncResult{
				kind:          "uninstall_done",
				resolution:    newRes,
				hasResolution: true,
				resetOrcaBin:  resetOrcaBin,
				err:           resolveErr,
			}
			return
		}

		if onBin != nil && newRes.BinPath != "" {
			onBin(newRes.BinPath)
		}
		envs, targetEnv, items, autoOpenPair, unpaired, loadErr := a.loadEnvironmentsAndBots(ctx, defaultEnv, false)
		a.resultsCh <- asyncResult{
			kind:          "uninstall_done",
			resolution:    newRes,
			hasResolution: true,
			resetOrcaBin:  resetOrcaBin,
			envs:          envs,
			envName:       targetEnv,
			items:         items,
			autoOpenPair:  autoOpenPair,
			unpaired:      unpaired,
			loadErr:       loadErr,
		}
	}()
}

func (a *App) startReprobe(ctx context.Context) {
	if a.provisioner == nil {
		return
	}
	a.busy = true
	a.statusError = false
	a.statusText = "正在重新探测 Orca CLI..."
	a.dirty = true

	prov := a.provisioner
	cfgBin := a.cfg.OrcaBin
	explicit := a.explicitBin
	defaultEnv := a.cfg.DefaultEnvironment
	onBin := a.onBinResolved

	go func() {
		res, resolveErr := prov.Resolve(ctx, cfgBin, explicit)
		if resolveErr != nil || res.Source == orca.SourceNone {
			a.resultsCh <- asyncResult{
				kind:          "reprobe_done",
				resolution:    res,
				hasResolution: true,
				err:           resolveErr,
			}
			return
		}
		if onBin != nil && res.BinPath != "" {
			onBin(res.BinPath)
		}
		envs, targetEnv, items, autoOpenPair, unpaired, loadErr := a.loadEnvironmentsAndBots(ctx, defaultEnv, false)
		a.resultsCh <- asyncResult{
			kind:          "reprobe_done",
			resolution:    res,
			hasResolution: true,
			envs:          envs,
			envName:       targetEnv,
			items:         items,
			autoOpenPair:  autoOpenPair,
			unpaired:      unpaired,
			loadErr:       loadErr,
		}
	}()
}

func (a *App) toggleSettings(tab int) {
	if a.view == ViewSettings && a.settingsTab == tab {
		a.settingsEditing = false
		a.uninstallConfirm = false
		a.view = a.prevView
		a.dirty = true
		return
	}
	if a.view != ViewSettings {
		a.prevView = a.view
	}
	a.view = ViewSettings
	a.settingsTab = tab
	a.settingsEditing = false
	a.uninstallConfirm = false
	a.dirty = true
}

type settingItem struct {
	key     string
	label   string
	display func(*App) string
	editVal func(config.Config) string
	apply   func(*config.Config, string) error
	step    func(*config.Config, int)
	action  string
}

var settingsSchema = []settingItem{
	{
		key:   "orca_bin",
		label: "Orca CLI",
		display: func(a *App) string {
			if a.cfg.OrcaBin != "" {
				return a.cfg.OrcaBin
			}
			if a.hasResolved {
				switch a.resolution.Source {
				case orca.SourceGlobal:
					return "(自动: 全局)"
				case orca.SourceManaged:
					return "(自动: 托管)"
				case orca.SourceCustom:
					return "(自动: 自定义)"
				}
			}
			return "(自动探测)"
		},
		editVal: func(c config.Config) string { return c.OrcaBin },
		apply:   func(c *config.Config, v string) error { c.OrcaBin = strings.TrimSpace(v); return nil },
	},
	{
		key:     "default_env",
		label:   "默认节点",
		display: func(a *App) string { return a.cfg.DefaultEnvironment },
		editVal: func(c config.Config) string { return c.DefaultEnvironment },
		apply:   func(c *config.Config, v string) error { c.DefaultEnvironment = strings.TrimSpace(v); return nil },
	},
	{
		key:   "font_path",
		label: "字体路径",
		display: func(a *App) string {
			if a.cfg.FontPath == "" {
				return "(自动 Noto CJK / 系统)"
			}
			return a.cfg.FontPath
		},
		editVal: func(c config.Config) string { return c.FontPath },
		apply:   func(c *config.Config, v string) error { c.FontPath = strings.TrimSpace(v); return nil },
	},
	{
		key:     "font_size",
		label:   "字号 (px)",
		display: func(a *App) string { return strconv.Itoa(a.cfg.FontSize) + " px" },
		step:    func(c *config.Config, d int) { c.FontSize += d },
	},
	{
		key:     "wait_timeout",
		label:   "等待超时",
		display: func(a *App) string { return strconv.Itoa(a.cfg.WaitTimeoutSec) + " 秒" },
		step:    func(c *config.Config, d int) { c.WaitTimeoutSec += d * 15 },
	},
	{
		key:     "preview_scale",
		label:   "预览缩放",
		display: func(a *App) string { return strconv.Itoa(a.cfg.PreviewScale) + "x" },
		step:    func(c *config.Config, d int) { c.PreviewScale += d },
	},
	{
		key:     "release_base_url",
		label:   "下载镜像源",
		display: func(a *App) string { return a.cfg.OrcaReleaseBaseURL },
		editVal: func(c config.Config) string { return c.OrcaReleaseBaseURL },
		apply: func(c *config.Config, v string) error {
			c.OrcaReleaseBaseURL = config.NormalizeReleaseBaseURL(v)
			return nil
		},
	},
	{
		key:   "update_managed",
		label: "更新托管 CLI",
		display: func(a *App) string {
			if a.provisioner == nil {
				return "(Demo 模式)"
			}
			if !a.resolution.CanAutoInstall {
				return "(当前平台不支持)"
			}
			if a.resolution.ManagedInstalled {
				return "[Enter 更新/重装]"
			}
			return "[Enter 安装托管版]"
		},
		action: "update_managed",
	},
	{
		key:   "uninstall_managed",
		label: "卸载托管 CLI",
		display: func(a *App) string {
			if a.uninstalling {
				return "(卸载中...)"
			}
			if a.provisioner == nil || !a.resolution.ManagedInstalled {
				return "(未安装托管副本)"
			}
			return "[Enter 卸载副本]"
		},
		action: "uninstall_managed",
	},
}

func (a *App) handleSettingsKey(ctx context.Context, k input.KeyEvent) {
	if a.uninstalling {
		return
	}

	if a.uninstallConfirm {
		switch k.Code {
		case input.KeyEscape:
			a.uninstallConfirm = false
			a.setStatus("已取消卸载")
		case input.KeyEnter:
			a.startUninstall(ctx)
		}
		return
	}

	if a.settingsEditing {
		switch k.Code {
		case input.KeyEscape:
			a.settingsEditing = false
			a.dirty = true
		case input.KeyEnter:
			item := settingsSchema[a.settingsIdx]
			if item.apply != nil {
				_ = item.apply(&a.cfg, a.settingsInput.Value())
				a.saveConfig()
				if item.key == "orca_bin" && a.provisioner != nil {
					a.explicitBin = false
					a.startReprobe(ctx)
				}
			}
			a.settingsEditing = false
			a.dirty = true
		default:
			if a.settingsInput.HandleKey(k) {
				a.dirty = true
			}
		}
		return
	}

	if k.Code == input.KeyEscape {
		a.view = a.prevView
		a.dirty = true
		return
	}
	if k.Code == input.KeyTab {
		a.settingsTab = 1 - a.settingsTab
		a.dirty = true
		return
	}

	// Non-editing F/Z/X/C navigation per CP0_keys.md
	navCode := k.Code
	if k.Code == input.KeyRune && k.Mods == 0 {
		switch unicode.ToLower(k.Rune) {
		case 'f':
			navCode = input.KeyUp
		case 'x':
			navCode = input.KeyDown
		case 'z':
			navCode = input.KeyLeft
		case 'c':
			navCode = input.KeyRight
		}
	}

	if a.settingsTab == 1 {
		switch navCode {
		case input.KeyUp:
			a.helpScroll = maxInt(0, a.helpScroll-1)
			a.dirty = true
		case input.KeyDown:
			a.helpScroll = minInt(len(helpLines)-1, a.helpScroll+1)
			a.dirty = true
		case input.KeyLeft, input.KeyRight:
			a.settingsTab = 0
			a.dirty = true
		}
		return
	}

	switch navCode {
	case input.KeyUp:
		if a.settingsIdx > 0 {
			a.settingsIdx--
			a.dirty = true
		}
	case input.KeyDown:
		if a.settingsIdx < len(settingsSchema)-1 {
			a.settingsIdx++
			a.dirty = true
		}
	case input.KeyLeft:
		item := settingsSchema[a.settingsIdx]
		if item.step != nil {
			item.step(&a.cfg, -1)
			a.saveConfig()
		} else {
			a.settingsTab = 1
			a.dirty = true
		}
	case input.KeyRight:
		item := settingsSchema[a.settingsIdx]
		if item.step != nil {
			item.step(&a.cfg, 1)
			a.saveConfig()
		} else {
			a.settingsTab = 1
			a.dirty = true
		}
	case input.KeyEnter:
		item := settingsSchema[a.settingsIdx]
		if item.action != "" {
			a.handleSettingsAction(ctx, item.action)
			return
		}
		if item.step != nil {
			item.step(&a.cfg, 1)
			a.saveConfig()
			return
		}
		if item.apply != nil {
			cur := ""
			if item.editVal != nil {
				cur = item.editVal(a.cfg)
			}
			a.settingsInput.SetValue(cur)
			a.settingsEditing = true
			a.dirty = true
		}
	}
}

func (a *App) handleSettingsAction(ctx context.Context, action string) {
	switch action {
	case "update_managed":
		if a.provisioner == nil {
			a.setStatus("Demo 模式不支持安装或更新托管 CLI")
			return
		}
		if !a.resolution.CanAutoInstall {
			msg := "当前平台不支持自动安装"
			if a.resolution.UnsupportedReason != "" {
				msg = a.resolution.UnsupportedReason
			}
			a.setStatus(msg)
			return
		}
		a.startInstall(ctx, true)
	case "uninstall_managed":
		if a.provisioner == nil || !a.resolution.ManagedInstalled {
			a.setStatus("当前未安装托管副本")
			return
		}
		a.uninstallConfirm = true
		a.dirty = true
	}
}

func (a *App) saveConfig() {
	a.cfg.Normalize()
	if a.cfgPath != "" {
		if err := config.Save(a.cfgPath, a.cfg); err != nil {
			a.setError("保存配置失败: " + err.Error())
			return
		}
	}
	if a.onReloadFn != nil {
		a.onReloadFn(a.cfg)
	}
	a.setStatus("配置已保存")
}

func (a *App) setStatus(msg string) {
	a.statusText = msg
	a.statusError = false
	a.dirty = true
}

func (a *App) setError(msg string) {
	a.statusText = msg
	a.statusError = true
	a.dirty = true
}

func sanitizeOneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

func formatRelTime(ms int64) string {
	if ms <= 0 {
		return ""
	}
	d := time.Since(time.UnixMilli(ms))
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
