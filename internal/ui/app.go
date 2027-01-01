package ui

import (
	"context"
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
	kind       string
	envs       []orca.Environment
	items      []ChatListItem
	transcript *orca.Transcript
	envName    string
	sessionID  string
	statusMsg  string
	err        error
}

// App encapsulates the entire UI state machine, rendering, and async Orca calls.
type App struct {
	svc        orca.Service
	cfg        config.Config
	cfgPath    string
	font       *render.FontRenderer
	onReloadFn func(config.Config)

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
	settingsTab     int // 0=config, 1=help
	settingsIdx     int
	settingsEditing bool
	settingsInput   *input.TextInput
	helpScroll      int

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
		svc:          svc,
		cfg:          cfg,
		cfgPath:      cfgPath,
		font:         font,
		view:         ViewHome,
		dirty:        true,
		chatAtBottom: true,
		chatInput:    input.NewTextInput(400),
		pairName:     input.NewTextInput(48),
		pairCode:     input.NewTextInput(256),
		settingsInput: input.NewTextInput(160),
		envs: []orca.Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
		},
		resultsCh: make(chan asyncResult, 16),
	}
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

// StartInitialLoad triggers background fetching of environments, bots, and chats.
func (a *App) StartInitialLoad(ctx context.Context) {
	a.busy = true
	a.statusText = "正在连接 Orca..."
	a.statusError = false
	a.dirty = true

	go func() {
		envs, envErr := a.svc.ListEnvironments(ctx)
		if len(envs) == 0 {
			envs = []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}
		}
		targetEnv := a.cfg.DefaultEnvironment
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
	case "init":
		a.busy = false
		if len(res.envs) > 0 {
			a.envs = res.envs
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0
		if res.err != nil {
			a.setError(res.err.Error())
		} else {
			a.setStatus(fmt.Sprintf("%s · %d 个会话", a.CurrentEnv(), len(res.items)))
		}
	case "refresh_env":
		a.busy = false
		if res.err != nil {
			a.setError(res.err.Error())
			return
		}
		if res.envName == a.CurrentEnv() {
			a.items = res.items
			if a.itemIdx >= len(a.items) {
				a.itemIdx = maxInt(0, len(a.items)-1)
			}
			a.itemScroll = 0
			a.setStatus(fmt.Sprintf("%s · %d 个会话", a.CurrentEnv(), len(res.items)))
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
		a.quit = true
		return
	}

	// Global Help/Settings toggle: F1 or dedicated Help key (fn+H on CardputerZero)
	if k.Code == input.KeyF1 || k.Code == input.KeyHelp || (k.Mods&input.ModAlt != 0 && unicode.ToLower(k.Rune) == 'h') {
		a.toggleSettings(1)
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
		a.handleSettingsKey(k)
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

func (a *App) toggleSettings(tab int) {
	if a.view == ViewSettings && a.settingsTab == tab {
		a.settingsEditing = false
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
	a.dirty = true
}

type settingItem struct {
	label string
	value func(config.Config) string
	apply func(*config.Config, string) error
	step  func(*config.Config, int)
}

var settingsSchema = []settingItem{
	{
		label: "Orca CLI",
		value: func(c config.Config) string { return c.OrcaBin },
		apply: func(c *config.Config, v string) error { c.OrcaBin = strings.TrimSpace(v); return nil },
	},
	{
		label: "默认节点",
		value: func(c config.Config) string { return c.DefaultEnvironment },
		apply: func(c *config.Config, v string) error { c.DefaultEnvironment = strings.TrimSpace(v); return nil },
	},
	{
		label: "字体路径",
		value: func(c config.Config) string {
			if c.FontPath == "" {
				return "(自动 Noto CJK / 系统)"
			}
			return c.FontPath
		},
		apply: func(c *config.Config, v string) error { c.FontPath = strings.TrimSpace(v); return nil },
	},
	{
		label: "字号 (px)",
		value: func(c config.Config) string { return strconv.Itoa(c.FontSize) + " px" },
		step:  func(c *config.Config, d int) { c.FontSize += d },
	},
	{
		label: "等待超时",
		value: func(c config.Config) string { return strconv.Itoa(c.WaitTimeoutSec) + " 秒" },
		step:  func(c *config.Config, d int) { c.WaitTimeoutSec += d * 15 },
	},
	{
		label: "预览缩放",
		value: func(c config.Config) string { return strconv.Itoa(c.PreviewScale) + "x" },
		step:  func(c *config.Config, d int) { c.PreviewScale += d },
	},
}

func (a *App) handleSettingsKey(k input.KeyEvent) {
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
		if item.step != nil {
			item.step(&a.cfg, 1)
			a.saveConfig()
			return
		}
		if item.apply != nil {
			cur := item.value(a.cfg)
			if strings.HasPrefix(cur, "(自动") {
				cur = ""
			}
			a.settingsInput.SetValue(cur)
			a.settingsEditing = true
			a.dirty = true
		}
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
