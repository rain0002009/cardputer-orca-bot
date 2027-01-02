package ui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/wuji/cardputer-orca-bot/internal/config"
	"github.com/wuji/cardputer-orca-bot/internal/input"
	"github.com/wuji/cardputer-orca-bot/internal/lanpairing"
	"github.com/wuji/cardputer-orca-bot/internal/orca"
	"github.com/wuji/cardputer-orca-bot/internal/render"
)

// View identifies the active screen in the 320x170 UI.
type View int

const (
	ViewHome View = iota
	ViewChat
	ViewPair
	ViewReceivePair
	ViewSettings
	ViewInstall
)

const (
	pairFocusName = iota
	pairFocusCode
	pairFocusReceive
	pairFocusSubmit
	pairFocusCount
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

type agentVisibilityCache struct {
	listLoaded map[string]bool
	listed     map[string]map[string]bool
	listErr    map[string]error
	hidden     map[string]bool
}

func newAgentVisibilityCache() *agentVisibilityCache {
	return &agentVisibilityCache{
		listLoaded: make(map[string]bool),
		listed:     make(map[string]map[string]bool),
		listErr:    make(map[string]error),
		hidden:     make(map[string]bool),
	}
}

type asyncResult struct {
	kind          string
	gen           uint64
	envs          []orca.Environment
	items         []ChatListItem
	transcript    *orca.Transcript
	envName       string
	sessionID     string
	statusMsg     string
	err           error
	resolveErr    error
	resolution    orca.Resolution
	hasResolution bool
	progress      orca.InstallProgress
	cancelled     bool
	fromSettings  bool
	autoOpenPair  bool
	unpaired      bool
	resetOrcaBin  bool
	loadErr       error
	deletedName   string
	removed       bool
	recovered     bool
	receive       receiveUpdate
}

// PairReceiver is the small UI-facing seam over an ephemeral LAN pairing
// receiver session. It keeps UI lifecycle tests independent of real sockets.
type PairReceiver interface {
	State() lanpairing.Snapshot
	Events() <-chan lanpairing.Event
	Close() error
}

// PairReceiverFactory starts a receiver session for one ViewReceivePair visit.
type PairReceiverFactory func(context.Context, lanpairing.Options) (PairReceiver, error)

// LANReceiverFactory adapts the production lanpairing engine to PairReceiver.
func LANReceiverFactory(ctx context.Context, opts lanpairing.Options) (PairReceiver, error) {
	return lanpairing.Start(ctx, opts)
}

type loadOutcome struct {
	envs         []orca.Environment
	envName      string
	items        []ChatListItem
	autoOpenPair bool
	unpaired     bool
	statusMsg    string
	err          error
}

type resolveLoadResult struct {
	resolution orca.Resolution
	resolveErr error
	outcome    loadOutcome
	cancelled  bool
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
	resolveMu     sync.Mutex
	resolveGen    uint64
	resolveCancel context.CancelFunc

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

	// Remote environment deletion confirmation state
	deleteConfirm bool
	deleteTarget  string

	// Active chat state
	activeItem   *ChatListItem
	messages     []orca.Message
	chatScroll   int
	chatMaxScr   int
	chatAtBottom bool
	chatInput    *input.TextInput
	sending      bool

	// Pair environment form state
	pairFocus int // pairFocusName..pairFocusSubmit
	pairName  *input.TextInput
	pairCode  *input.TextInput
	pairing   bool

	// LAN pairing receiver state (ViewReceivePair)
	receiverFactory PairReceiverFactory

	receiveMu        sync.Mutex
	receiveGen       uint64
	receiveCancel    context.CancelFunc
	receiveSession   PairReceiver
	receiveSnapshot  lanpairing.Snapshot
	receiveRemaining time.Duration
	receiveWG        sync.WaitGroup
	receiveShutdown  bool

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
		pairCode:      input.NewTextInput(1024),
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

// SetReceiver attaches the LAN pairing receiver seam used by ViewPair and
// ViewReceivePair. Leaving it nil degrades gracefully to manual entry.
func (a *App) SetReceiver(factory PairReceiverFactory) {
	a.receiverFactory = factory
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

func (a *App) selectedEnvironment() (orca.Environment, bool) {
	if len(a.envs) == 0 || a.envIdx < 0 || a.envIdx >= len(a.envs) {
		return orca.Environment{}, false
	}
	return a.envs[a.envIdx], true
}

func (a *App) cliReady() bool {
	if a.provisioner == nil {
		return true
	}
	return a.hasResolved && a.resolution.Source != orca.SourceNone
}

func (a *App) requireCLIReady() bool {
	if a.cliReady() {
		return true
	}
	if !a.hasResolved {
		a.setStatus("正在探测 Orca CLI，请稍候...")
	} else {
		a.setStatus("未检测到可用的 Orca CLI，请先安装或配置")
	}
	return false
}

func (a *App) beginResolveOp(parent context.Context) (context.Context, context.CancelFunc, uint64) {
	a.resolveMu.Lock()
	defer a.resolveMu.Unlock()
	if a.resolveCancel != nil {
		a.resolveCancel()
		a.resolveCancel = nil
	}
	a.resolveGen++
	gen := a.resolveGen
	opCtx, cancel := context.WithCancel(parent)
	a.resolveCancel = cancel
	return opCtx, cancel, gen
}

func (a *App) currentResolveGen() uint64 {
	a.resolveMu.Lock()
	defer a.resolveMu.Unlock()
	return a.resolveGen
}

func (a *App) applyBinIfCurrent(gen uint64, binPath string) bool {
	a.resolveMu.Lock()
	defer a.resolveMu.Unlock()
	if gen != 0 && gen != a.resolveGen {
		return false
	}
	if a.onBinResolved != nil {
		a.onBinResolved(binPath)
	}
	return true
}

func (a *App) cancelActiveOps() {
	a.cancelActiveReceiver()
	a.cancelActiveInstall()
	a.resolveMu.Lock()
	cancel := a.resolveCancel
	a.resolveCancel = nil
	a.resolveMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Shutdown cancels active background operations (including the LAN receiver)
// and waits briefly for listener/session cleanup before process exit.
func (a *App) Shutdown() {
	a.receiveMu.Lock()
	a.receiveShutdown = true
	a.receiveMu.Unlock()
	a.cancelActiveOps()

	done := make(chan struct{})
	go func() {
		a.receiveWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
	}
}

func (a *App) resolveAndLoad(
	ctx context.Context,
	gen uint64,
	prov orca.Provisioner,
	cfgBin string,
	explicit bool,
	defaultEnv string,
) resolveLoadResult {
	res, resolveErr := prov.Resolve(ctx, cfgBin, explicit)
	if ctx.Err() != nil {
		return resolveLoadResult{cancelled: true}
	}
	if resolveErr != nil || res.Source == orca.SourceNone {
		return resolveLoadResult{
			resolution: res,
			resolveErr: resolveErr,
		}
	}
	if !a.applyBinIfCurrent(gen, res.BinPath) {
		return resolveLoadResult{cancelled: true}
	}
	outcome := a.loadEnvironmentsAndBots(ctx, defaultEnv, false)
	if ctx.Err() != nil {
		return resolveLoadResult{cancelled: true}
	}
	return resolveLoadResult{
		resolution: res,
		outcome:    outcome,
	}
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
			outcome := a.loadEnvironmentsAndBots(ctx, defaultEnv, false)
			a.resultsCh <- asyncResult{
				kind:      "init",
				envs:      outcome.envs,
				envName:   outcome.envName,
				items:     outcome.items,
				unpaired:  outcome.unpaired,
				statusMsg: outcome.statusMsg,
				loadErr:   outcome.err,
			}
		}()
		return
	}

	a.statusText = "正在探测 Orca CLI..."
	prov := a.provisioner
	cfgBin := a.cfg.OrcaBin
	explicit := a.explicitBin
	defaultEnv := a.cfg.DefaultEnvironment
	opCtx, cancel, gen := a.beginResolveOp(ctx)

	go func() {
		defer cancel()
		r := a.resolveAndLoad(opCtx, gen, prov, cfgBin, explicit, defaultEnv)
		if r.cancelled {
			return
		}
		if r.resolveErr != nil || r.resolution.Source == orca.SourceNone {
			a.resultsCh <- asyncResult{
				kind:          "resolve_missing",
				gen:           gen,
				resolution:    r.resolution,
				hasResolution: true,
				resolveErr:    r.resolveErr,
			}
			return
		}

		a.resultsCh <- asyncResult{
			kind:          "init",
			gen:           gen,
			resolution:    r.resolution,
			hasResolution: true,
			envs:          r.outcome.envs,
			envName:       r.outcome.envName,
			items:         r.outcome.items,
			autoOpenPair:  r.outcome.autoOpenPair,
			unpaired:      r.outcome.unpaired,
			statusMsg:     r.outcome.statusMsg,
			loadErr:       r.outcome.err,
		}
	}()
}

func (a *App) loadEnvironmentsAndBots(ctx context.Context, defaultEnv string, fromInstall bool) loadOutcome {
	envs, envErr := a.svc.ListEnvironments(ctx)
	if len(envs) == 0 {
		return loadOutcome{
			envs:     []orca.Environment{},
			unpaired: true,
			err:      envErr,
		}
	}

	firstRemote, hasRemote := findFirstRemoteEnv(envs)
	if fromInstall {
		if !hasRemote {
			return loadOutcome{
				envs:         envs,
				autoOpenPair: true,
				unpaired:     true,
				err:          envErr,
			}
		}
		defaultEnv = firstRemote.Name
	}

	targetEnv := strings.TrimSpace(defaultEnv)
	if targetEnv == "" || !hasEnvByName(envs, targetEnv) {
		if hasRemote {
			targetEnv = firstRemote.Name
		} else {
			targetEnv = envs[0].Name
		}
	}

	items, botErr := a.fetchBotChats(ctx, targetEnv)
	if botErr == nil {
		botErr = envErr
	}

	// The built-in local selector is synthetic and may point at no runtime on
	// CardputerZero. Hide it and recover instead of trapping the user there.
	if botErr != nil && isImplicitLocalName(targetEnv) && hasEnvByName(envs, targetEnv) {
		return a.loadEnvironmentFallback(ctx, removeImplicitLocal(envs), true, "本地节点不可用", envErr)
	}

	return loadOutcome{
		envs:    envs,
		envName: targetEnv,
		items:   items,
		err:     botErr,
	}
}

// loadEnvironmentFallback selects the first remote environment after a failed
// synthetic local or removed node. If no remote exists, it returns pairing
// guidance rather than retaining an unavailable implicit local selector.
func (a *App) loadEnvironmentFallback(
	ctx context.Context,
	envs []orca.Environment,
	invalidLocal bool,
	reason string,
	listErr error,
) loadOutcome {
	if invalidLocal {
		envs = removeImplicitLocal(envs)
	}
	target, ok := findFirstRemoteEnv(envs)
	if !ok {
		local, hasLocal := findFirstLocalEnv(envs)
		if !hasLocal {
			return loadOutcome{
				envs:      []orca.Environment{},
				unpaired:  true,
				statusMsg: reason + "，请按 5/P 配对远程主机",
				err:       listErr,
			}
		}
		target = local
	}

	items, err := a.fetchBotChats(ctx, target.Name)
	if err == nil {
		err = listErr
	}
	if err != nil && target.IsLocal {
		return loadOutcome{
			envs:      []orca.Environment{},
			unpaired:  true,
			statusMsg: reason + "，请按 5/P 配对远程主机",
		}
	}
	return loadOutcome{
		envs:      envs,
		envName:   target.Name,
		items:     items,
		statusMsg: reason + "，已切换至 " + target.Name,
		err:       err,
	}
}

func isImplicitLocalName(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "local")
}

func removeImplicitLocal(envs []orca.Environment) []orca.Environment {
	out := make([]orca.Environment, 0, len(envs))
	for _, env := range envs {
		if env.IsLocal && isImplicitLocalName(env.Name) {
			continue
		}
		out = append(out, env)
	}
	return out
}

func findFirstLocalEnv(envs []orca.Environment) (orca.Environment, bool) {
	for _, env := range envs {
		if env.IsLocal && isImplicitLocalName(env.Name) {
			return env, true
		}
	}
	return orca.Environment{}, false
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
	if a.busy || a.statusError || len(a.items) != 0 || a.hasRemoteEnvs() {
		return false
	}
	if len(a.envs) == 0 {
		return true
	}
	return a.provisioner != nil &&
		a.hasResolved &&
		a.resolution.Source != orca.SourceNone
}

// LoadInitialSync synchronously loads environments and bot chats (for tests and screenshot export).
func (a *App) LoadInitialSync(ctx context.Context) error {
	outcome := a.loadEnvironmentsAndBots(ctx, a.cfg.DefaultEnvironment, false)
	if outcome.envs != nil {
		a.envs = outcome.envs
	}
	a.selectEnvByName(outcome.envName)
	a.items = outcome.items
	a.itemIdx = 0
	a.itemScroll = 0
	a.busy = false
	a.dirty = true
	if outcome.err != nil {
		a.setError(outcome.err.Error())
		return outcome.err
	}
	if outcome.unpaired {
		a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
		return nil
	}
	if outcome.statusMsg != "" {
		a.setStatus(outcome.statusMsg)
	} else {
		a.setStatus(fmt.Sprintf("已加载 %d 个会话", len(a.items)))
	}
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

// hideStaleBlankChat hides a suspicious blank chat only when both agent list
// and agent show successfully prove that no live place/session remains. Any
// lookup error or positive activity signal conservatively preserves the chat.
func (a *App) hideStaleBlankChat(ctx context.Context, env, sessionID string, cache *agentVisibilityCache) bool {
	key := env + "\x00" + sessionID
	if hidden, ok := cache.hidden[key]; ok {
		return hidden
	}

	if !cache.listLoaded[env] {
		sessions, err := a.svc.ListAgentSessions(ctx, env)
		cache.listLoaded[env] = true
		cache.listErr[env] = err
		if err == nil {
			cache.listed[env] = make(map[string]bool, len(sessions))
			for _, session := range sessions {
				cache.listed[env][session.OrcaSessionID] = true
			}
		}
	}
	if cache.listed[env][sessionID] {
		cache.hidden[key] = false
		return false
	}
	if cache.listErr[env] != nil {
		cache.hidden[key] = false
		return false
	}

	shown, err := a.svc.ShowAgentSession(ctx, env, sessionID)
	if err != nil || shown == nil || len(shown.Places) > 0 {
		cache.hidden[key] = false
		return false
	}
	cache.hidden[key] = true
	return true
}

func (a *App) fetchBotChats(ctx context.Context, env string) ([]ChatListItem, error) {
	bots, err := a.svc.ListBots(ctx, env)
	if err != nil {
		return nil, err
	}
	visibility := newAgentVisibilityCache()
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
			if ch.IsSuspiciousBlank() && a.hideStaleBlankChat(ctx, targetEnv, ch.ID, visibility) {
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
	if res.receive != nil {
		gen := res.receive.receiveGeneration()
		if gen == 0 || gen != a.currentReceiveGen() || a.view != ViewReceivePair {
			return
		}
		a.dirty = true
		res.receive.applyTo(a)
		return
	}

	switch res.kind {
	case "resolve_missing", "init", "install_done", "uninstall_done", "reprobe_done":
		if res.gen != 0 && res.gen != a.currentResolveGen() {
			return
		}
	}

	a.dirty = true
	switch res.kind {
	case "resolve_missing":
		a.busy = false
		if res.hasResolution {
			a.resolution = res.resolution
			a.hasResolved = true
		}
		a.applyBinIfCurrent(res.gen, "")
		a.view = ViewInstall
		a.installMode = false
		a.installFromSettings = false
		a.installCancelled = false
		resolveErr := res.resolveErr
		if resolveErr == nil {
			resolveErr = res.err
		}
		if resolveErr != nil {
			a.installErr = resolveErr.Error()
			a.setError(resolveErr.Error())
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
			if res.resolution.Source != orca.SourceNone && res.resolution.BinPath != "" {
				a.applyBinIfCurrent(res.gen, res.resolution.BinPath)
			}
		}
		if res.envs != nil {
			a.envs = res.envs
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0
		loadErr := res.loadErr
		if loadErr == nil {
			loadErr = res.err
		}
		if loadErr != nil {
			a.setError(loadErr.Error())
		} else if res.unpaired {
			a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
		} else if res.statusMsg != "" {
			a.setStatus(res.statusMsg)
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
			if res.resolution.Source != orca.SourceNone && res.resolution.BinPath != "" {
				a.applyBinIfCurrent(res.gen, res.resolution.BinPath)
			}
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
			if res.loadErr != nil {
				a.setError("托管 Orca CLI 已更新，但加载失败: " + res.loadErr.Error())
			} else {
				a.setStatus("托管 Orca CLI 更新完成")
			}
		} else if res.autoOpenPair {
			a.view = ViewPair
			a.pairFocus = a.defaultPairFocus()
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
		if res.err != nil {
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
		if res.resolveErr != nil {
			a.applyBinIfCurrent(res.gen, "")
			a.items = nil
			a.envs = []orca.Environment{{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true}}
			a.envIdx = 0
			a.installMode = false
			a.installFromSettings = false
			a.installCancelled = false
			a.installErr = res.resolveErr.Error()
			a.view = ViewInstall
			a.setError("已卸载托管副本，探测失败: " + res.resolveErr.Error())
			return
		}
		if res.resolution.Source == orca.SourceNone {
			a.applyBinIfCurrent(res.gen, "")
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
		if res.resolution.BinPath != "" {
			a.applyBinIfCurrent(res.gen, res.resolution.BinPath)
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
		if res.loadErr != nil {
			a.setError("已卸载托管副本，但加载环境失败: " + res.loadErr.Error())
		} else if res.resolution.Source == orca.SourceGlobal {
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
		resolveErr := res.resolveErr
		if resolveErr == nil {
			resolveErr = res.err
		}
		if resolveErr != nil {
			if res.resolution.Source == orca.SourceNone {
				a.applyBinIfCurrent(res.gen, "")
				a.prevView = ViewInstall
				a.installErr = resolveErr.Error()
			}
			a.setError("探测失败: " + resolveErr.Error())
			return
		}
		if res.resolution.Source == orca.SourceNone {
			a.applyBinIfCurrent(res.gen, "")
			a.prevView = ViewInstall
			a.installErr = ""
			a.setStatus("未找到可用的 Orca CLI")
			return
		}
		if res.resolution.BinPath != "" {
			a.applyBinIfCurrent(res.gen, res.resolution.BinPath)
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
		if res.loadErr != nil {
			a.setError("已切换 Orca CLI，但加载失败: " + res.loadErr.Error())
		} else {
			a.setStatus("配置已保存，已切换 Orca CLI")
		}
	case "refresh_env":
		a.busy = false
		if res.envs != nil {
			a.envs = res.envs
		}
		if res.err != nil {
			a.setError(res.err.Error())
			return
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0
		switch {
		case res.unpaired:
			a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
		case res.statusMsg != "":
			a.setStatus(res.statusMsg)
		default:
			a.setStatus(fmt.Sprintf("%s · %d 个会话", a.CurrentEnv(), len(res.items)))
		}
	case "remove_env":
		a.busy = false
		a.deleteConfirm = false
		a.deleteTarget = ""
		if res.removed && res.deletedName != "" && referencesEnvironment(a.cfg.DefaultEnvironment, res.deletedName) {
			a.cfg.DefaultEnvironment = ""
			a.saveConfig()
		}
		if res.envs != nil {
			a.envs = res.envs
		}
		a.selectEnvByName(res.envName)
		a.items = res.items
		a.itemIdx = 0
		a.itemScroll = 0
		if res.err != nil {
			if res.removed {
				a.setError(res.err.Error())
			} else {
				a.setError("删除失败: " + res.err.Error())
			}
			return
		}
		if res.unpaired {
			a.setStatus("已删除 " + res.deletedName + "，请按 5/P 配对远程主机")
			return
		}
		if res.statusMsg != "" {
			a.setStatus(res.statusMsg)
		} else {
			a.setStatus("已删除 " + res.deletedName)
		}
	case "pair":
		a.pairing = false
		a.busy = false
		if res.err != nil {
			a.setError("配对失败: " + res.err.Error())
			return
		}
		if res.envs != nil {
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

func (a *App) handleReceiveEvent(ev lanpairing.Event) {
	switch ev.Type {
	case lanpairing.EventReady:
		a.receiveSnapshot = ev.Snapshot
		a.receiveRemaining = ev.Snapshot.Remaining(time.Now())
		a.setStatus("请在电脑打开局域网网址并提交 Runtime Pairing Code")
	case lanpairing.EventReceived:
		if ev.Receipt == nil || ev.Receipt.PairingCode == nil ||
			strings.TrimSpace(ev.Receipt.PairingCode.Code) == "" {
			a.finishReceive(pairFocusReceive, "", "收到的配对码无效，请重试", nil)
			return
		}
		parsed := ev.Receipt.PairingCode
		a.finishReceive(pairFocusSubmit, "接收成功，按 Enter 确认配对", "", nil)
		a.pairCode.SetValue(parsed.Code)
		preferredName := strings.TrimSpace(ev.Receipt.Name)
		if !ev.Receipt.ExplicitName {
			preferredName = strings.TrimSpace(parsed.SuggestedName)
		}
		if strings.TrimSpace(a.pairName.Value()) == "" && preferredName != "" {
			a.pairName.SetValue(preferredName)
		}
	case lanpairing.EventFatal:
		a.finishReceive(pairFocusReceive, "", "局域网接收异常", ev.Err)
	case lanpairing.EventClosed:
		switch ev.Reason {
		case lanpairing.CloseReasonTimeout:
			a.finishReceive(pairFocusReceive, "接收已超时，按 Enter 可重试", "", nil)
		case lanpairing.CloseReasonFailed:
			a.finishReceive(pairFocusReceive, "", "局域网接收异常", ev.Err)
		case lanpairing.CloseReasonReceived:
			// EventReceived owns receipt routing and invalidates this generation.
		case lanpairing.CloseReasonCanceled, lanpairing.CloseReasonClosed:
			a.finishReceive(pairFocusReceive, "局域网接收已结束", "", nil)
		}
	}
}

// HandleEvent routes keyboard, committed text, and quit events to the active view.
func (a *App) HandleEvent(ctx context.Context, ev input.Event) {
	if ev.Kind == input.EventQuit {
		a.cancelActiveOps()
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
		a.cancelActiveOps()
		a.quit = true
		return
	}

	// Global Help/Settings toggle: F1 or dedicated Help key (fn+H on CardputerZero)
	if k.Code == input.KeyF1 || k.Code == input.KeyHelp || (k.Mods&input.ModAlt != 0 && unicode.ToLower(k.Rune) == 'h') {
		if !a.installMode && !a.uninstalling && !a.uninstallConfirm && !a.deleteConfirm && a.view != ViewReceivePair {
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
	case ViewReceivePair:
		a.handleReceivePairKey(k)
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
		if !a.pairing {
			if a.pairFocus == pairFocusName && a.pairName.InsertText(text) {
				a.dirty = true
			} else if a.pairFocus == pairFocusCode && a.pairCode.InsertText(text) {
				a.dirty = true
			}
		}
	case ViewSettings:
		if a.settingsEditing && a.settingsInput.InsertText(text) {
			a.dirty = true
		}
	}
}

func (a *App) handleHomeKey(ctx context.Context, k input.KeyEvent) {
	if a.deleteConfirm {
		switch k.Code {
		case input.KeyEnter:
			a.confirmDeleteSelected(ctx)
		case input.KeyEscape:
			a.deleteConfirm = false
			a.deleteTarget = ""
			a.setStatus("已取消删除节点")
		}
		return
	}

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
		case 'd':
			a.requestDeleteSelected()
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
	case input.KeyDelete:
		a.requestDeleteSelected()
	case input.KeyF5:
		a.triggerRefreshEnv(ctx)
	case input.KeyEnter:
		a.openSelectedChat(ctx)
	case input.KeyEscape:
		a.handleDoubleEscapeQuit()
	}
}

func (a *App) handleDoubleEscapeQuit() {
	now := time.Now()
	if !a.escConfirm.IsZero() && now.Sub(a.escConfirm) < 2*time.Second {
		a.cancelActiveOps()
		a.quit = true
		return
	}
	a.escConfirm = now
	a.setStatus("再按一次 ESC 退出应用")
}

func (a *App) cycleEnvironment(ctx context.Context, delta int) {
	if !a.requireCLIReady() {
		return
	}
	if a.busy {
		a.setStatus("正在处理节点操作，请稍候")
		return
	}
	if len(a.envs) == 0 {
		a.setStatus("暂无可用节点，按 5/P 配对远程主机")
		return
	}
	if len(a.envs) == 1 {
		a.setStatus("仅 1 个节点，按 5/P 配对远程主机")
		return
	}
	a.envIdx = (a.envIdx + delta + len(a.envs)) % len(a.envs)
	a.itemIdx = 0
	a.itemScroll = 0
	a.dirty = true
	a.triggerRefreshEnv(ctx)
}

func (a *App) requestDeleteSelected() {
	if !a.requireCLIReady() || a.busy {
		return
	}
	if len(a.envs) == 0 {
		a.setStatus("暂无可用节点，按 5/P 配对远程主机")
		return
	}
	env := a.envs[a.envIdx]
	if env.IsLocal || isImplicitLocalName(env.Name) {
		a.setStatus("内置 local 节点不可删除")
		return
	}
	a.deleteTarget = strings.TrimSpace(env.Name)
	if a.deleteTarget == "" {
		a.deleteTarget = strings.TrimSpace(env.ID)
	}
	a.deleteConfirm = true
	a.setStatus("按 Enter 确认删除 " + a.deleteTarget + "，ESC 取消")
	a.dirty = true
}

func (a *App) confirmDeleteSelected(ctx context.Context) {
	if !a.deleteConfirm || a.busy {
		return
	}
	target := strings.TrimSpace(a.deleteTarget)
	a.deleteConfirm = false
	a.deleteTarget = ""
	if target == "" || isImplicitLocalName(target) {
		a.setStatus("内置 local 节点不可删除")
		return
	}
	if !a.requireCLIReady() {
		return
	}
	a.busy = true
	a.statusError = false
	a.statusText = "正在删除 " + target + "..."
	a.dirty = true
	go func() {
		if err := a.svc.RemoveEnvironment(ctx, target); err != nil {
			a.resultsCh <- asyncResult{kind: "remove_env", deletedName: target, err: err}
			return
		}
		envs, listErr := a.svc.ListEnvironments(ctx)
		if listErr != nil {
			a.resultsCh <- asyncResult{
				kind:        "remove_env",
				deletedName: target,
				removed:     true,
				err:         fmt.Errorf("已删除 %s，但刷新节点失败: %w", target, listErr),
			}
			return
		}
		outcome := a.loadEnvironmentFallback(ctx, envs, false, "已删除 "+target, nil)
		if outcome.err != nil && !outcome.unpaired {
			outcome.err = fmt.Errorf("已删除 %s，但切换至 %s 失败: %w", target, outcome.envName, outcome.err)
		}
		a.resultsCh <- asyncResult{
			kind:        "remove_env",
			deletedName: target,
			removed:     true,
			envs:        outcome.envs,
			envName:     outcome.envName,
			items:       outcome.items,
			unpaired:    outcome.unpaired,
			statusMsg:   outcome.statusMsg,
			err:         outcome.err,
		}
	}()
}

func (a *App) triggerRefreshEnv(ctx context.Context) {
	if !a.requireCLIReady() {
		return
	}
	env := a.CurrentEnv()
	selected, _ := a.selectedEnvironment()
	failedIsLocal := selected.IsLocal || (isImplicitLocalName(env) && selected.Name == env)
	a.busy = true
	a.statusError = false
	a.statusText = "刷新 " + env + "..."
	a.dirty = true
	go func() {
		items, err := a.fetchBotChats(ctx, env)
		if err == nil {
			a.resultsCh <- asyncResult{
				kind:    "refresh_env",
				envName: env,
				items:   items,
			}
			return
		}
		envs, listErr := a.svc.ListEnvironments(ctx)
		if listErr != nil {
			a.resultsCh <- asyncResult{
				kind:    "refresh_env",
				envName: env,
				err:     fmt.Errorf("刷新 %s 失败: %w", env, err),
			}
			return
		}
		var outcome loadOutcome
		switch {
		case failedIsLocal:
			outcome = a.loadEnvironmentFallback(ctx, envs, true, "本地节点不可用", nil)
		case !hasEnvByName(envs, env):
			outcome = a.loadEnvironmentFallback(ctx, envs, false, "节点已失效", nil)
		default:
			outcome = loadOutcome{envs: envs, envName: env, err: err}
		}
		if outcome.err != nil && !outcome.unpaired {
			outcome.err = fmt.Errorf("刷新 %s 失败: %w", env, outcome.err)
		}
		a.resultsCh <- asyncResult{
			kind:      "refresh_env",
			envs:      outcome.envs,
			envName:   outcome.envName,
			items:     outcome.items,
			unpaired:  outcome.unpaired,
			statusMsg: outcome.statusMsg,
			err:       outcome.err,
		}
	}()
}

func referencesEnvironment(current, deleted string) bool {
	current = strings.TrimSpace(current)
	deleted = strings.TrimSpace(deleted)
	return current != "" && deleted != "" && strings.EqualFold(current, deleted)
}

func (a *App) openSelectedChat(ctx context.Context) {
	if !a.requireCLIReady() {
		return
	}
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
	if !a.requireCLIReady() {
		return
	}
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
	if !a.requireCLIReady() {
		return
	}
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

func (a *App) receiverConfigured() bool {
	return a.receiverFactory != nil
}

func (a *App) defaultPairFocus() int {
	if a.receiverConfigured() {
		return pairFocusReceive
	}
	return pairFocusName
}

func (a *App) currentReceiveGen() uint64 {
	a.receiveMu.Lock()
	defer a.receiveMu.Unlock()
	return a.receiveGen
}

func (a *App) cancelActiveReceiver() {
	a.receiveMu.Lock()
	a.receiveGen++
	cancel := a.receiveCancel
	session := a.receiveSession
	a.receiveCancel = nil
	a.receiveSession = nil
	a.receiveSnapshot = lanpairing.Snapshot{}
	a.receiveRemaining = 0
	a.receiveMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if session != nil {
		_ = session.Close()
	}
}

func (a *App) startReceiver(ctx context.Context) {
	if !a.requireCLIReady() || a.pairing {
		return
	}
	factory := a.receiverFactory
	if factory == nil {
		a.setError("当前设备不支持局域网接收，请手动填写配对码")
		return
	}

	parentCtx := ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	a.cancelActiveReceiver()
	a.receiveMu.Lock()
	if a.receiveShutdown {
		a.receiveMu.Unlock()
		return
	}
	receiveCtx, cancel := context.WithCancel(parentCtx)
	a.receiveGen++
	gen := a.receiveGen
	a.receiveCancel = cancel
	a.receiveWG.Add(1)
	a.receiveMu.Unlock()

	session, err := factory(receiveCtx, lanpairing.Options{})
	if err != nil {
		cancel()
		a.receiveMu.Lock()
		if a.receiveCancel != nil {
			a.receiveCancel = nil
		}
		a.receiveGen++
		a.receiveMu.Unlock()
		a.receiveWG.Done()
		a.setError("无法启动局域网接收: " + err.Error())
		return
	}

	a.receiveMu.Lock()
	if a.receiveShutdown || a.receiveGen != gen {
		a.receiveMu.Unlock()
		cancel()
		_ = session.Close()
		a.receiveWG.Done()
		return
	}
	a.receiveSession = session
	a.receiveMu.Unlock()

	snapshot := session.State()
	a.receiveMu.Lock()
	a.receiveSnapshot = snapshot
	a.receiveRemaining = snapshot.Remaining(time.Now())
	a.receiveMu.Unlock()
	a.view = ViewReceivePair
	a.statusError = false
	a.statusText = ""
	a.dirty = true

	go func() {
		defer a.receiveWG.Done()
		defer cancel()

		send := func(res asyncResult) bool {
			select {
			case a.resultsCh <- res:
				return true
			case <-receiveCtx.Done():
				return false
			}
		}

		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		events := session.Events()
		for {
			select {
			case <-receiveCtx.Done():
				return
			case <-ticker.C:
				if !send(asyncResult{receive: receiveLifetimeUpdate{
					gen:       gen,
					remaining: session.State().Remaining(time.Now()),
				}}) {
					return
				}
			case ev, ok := <-events:
				if !ok {
					send(asyncResult{receive: receiveEventUpdate{
						gen: gen,
						event: lanpairing.Event{
							Type:   lanpairing.EventFatal,
							Err:    errors.New("局域网接收事件流已结束"),
							Reason: lanpairing.CloseReasonFailed,
						},
					}})
					return
				}
				if !send(asyncResult{receive: receiveEventUpdate{gen: gen, event: ev}}) {
					return
				}
				if ev.Type == lanpairing.EventClosed {
					return
				}
			}
		}
	}()
}

func (a *App) handleReceivePairKey(k input.KeyEvent) {
	if k.Code == input.KeyEscape {
		a.finishReceive(pairFocusReceive, "", "", nil)
	}
}

func (a *App) openPairView() {
	if !a.requireCLIReady() {
		return
	}
	a.view = ViewPair
	a.pairFocus = a.defaultPairFocus()
	a.statusError = false
	a.statusText = ""
	a.dirty = true
}

func (a *App) handlePairKey(ctx context.Context, k input.KeyEvent) {
	if k.Code == input.KeyEscape {
		a.view = ViewHome
		a.statusError = false
		a.statusText = ""
		if a.provisioner != nil && a.hasResolved && a.resolution.Source != orca.SourceNone && !a.hasRemoteEnvs() && len(a.items) == 0 {
			a.setStatus("Orca CLI 已就绪，按 5/P 配对远程主机")
		}
		a.dirty = true
		return
	}
	if k.Code == input.KeyF2 {
		if !a.pairing {
			a.startReceiver(ctx)
		}
		return
	}
	switch k.Code {
	case input.KeyTab, input.KeyDown:
		a.pairFocus = (a.pairFocus + 1) % pairFocusCount
		a.dirty = true
		return
	case input.KeyUp:
		a.pairFocus = (a.pairFocus + pairFocusCount - 1) % pairFocusCount
		a.dirty = true
		return
	case input.KeyLeft:
		if a.pairFocus == pairFocusSubmit {
			a.pairFocus = pairFocusReceive
			a.dirty = true
			return
		}
	case input.KeyRight:
		if a.pairFocus == pairFocusReceive {
			a.pairFocus = pairFocusSubmit
			a.dirty = true
			return
		}
	case input.KeyEnter:
		switch a.pairFocus {
		case pairFocusName:
			a.pairFocus = pairFocusCode
			a.dirty = true
		case pairFocusCode:
			a.submitPair(ctx)
		case pairFocusReceive:
			a.startReceiver(ctx)
		case pairFocusSubmit:
			a.submitPair(ctx)
		}
		return
	}
	if a.pairing {
		return
	}
	if a.pairFocus == pairFocusName && a.pairName.HandleKey(k) {
		a.dirty = true
	} else if a.pairFocus == pairFocusCode && a.pairCode.HandleKey(k) {
		a.dirty = true
	}
}

func (a *App) submitPair(ctx context.Context) {
	if !a.requireCLIReady() {
		return
	}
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

	opCtx, opCancel, gen := a.beginResolveOp(ctx)
	installCtx, cancel := context.WithCancel(opCtx)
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
	proxyEnabled := a.cfg.HTTPProxyEnabled
	proxyURL := a.cfg.HTTPProxy
	defaultEnv := a.cfg.DefaultEnvironment

	go func() {
		defer opCancel()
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

		res, err := prov.Install(installCtx, orca.InstallOptions{
			ReleaseBaseURL:   baseURL,
			HTTPProxyEnabled: proxyEnabled,
			HTTPProxy:        proxyURL,
		}, onProgress)
		if err != nil {
			cancelled := errors.Is(err, context.Canceled) || installCtx.Err() != nil
			a.resultsCh <- asyncResult{
				kind:         "install_done",
				gen:          gen,
				err:          err,
				cancelled:    cancelled,
				fromSettings: fromSettings,
			}
			return
		}

		if !a.applyBinIfCurrent(gen, res.BinPath) {
			return
		}

		outcome := a.loadEnvironmentsAndBots(opCtx, defaultEnv, true)
		if opCtx.Err() != nil {
			return
		}
		a.resultsCh <- asyncResult{
			kind:          "install_done",
			gen:           gen,
			resolution:    res,
			hasResolution: true,
			envs:          outcome.envs,
			envName:       outcome.envName,
			items:         outcome.items,
			autoOpenPair:  outcome.autoOpenPair,
			unpaired:      outcome.unpaired,
			fromSettings:  fromSettings,
			loadErr:       outcome.err,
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
				a.settingsEditing = false
				a.uninstallConfirm = false
				a.focusSettingsKey("http_proxy_enabled")
				return
			}
			a.toggleSettings(0)
			a.focusSettingsKey("http_proxy_enabled")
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
		a.handleDoubleEscapeQuit()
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

	resetOrcaBin := orca.IsManagedPath(cfgBin, prevManagedPath)
	resolveBin := cfgBin
	resolveExplicit := explicit
	if resetOrcaBin {
		resolveBin = ""
		resolveExplicit = false
	}

	opCtx, cancel, gen := a.beginResolveOp(ctx)
	go func() {
		defer cancel()
		if err := prov.Uninstall(opCtx); err != nil {
			a.resultsCh <- asyncResult{
				kind: "uninstall_done",
				gen:  gen,
				err:  err,
			}
			return
		}

		r := a.resolveAndLoad(opCtx, gen, prov, resolveBin, resolveExplicit, defaultEnv)
		if r.cancelled {
			return
		}
		a.resultsCh <- asyncResult{
			kind:          "uninstall_done",
			gen:           gen,
			resolution:    r.resolution,
			hasResolution: true,
			resetOrcaBin:  resetOrcaBin,
			resolveErr:    r.resolveErr,
			envs:          r.outcome.envs,
			envName:       r.outcome.envName,
			items:         r.outcome.items,
			autoOpenPair:  r.outcome.autoOpenPair,
			unpaired:      r.outcome.unpaired,
			statusMsg:     r.outcome.statusMsg,
			loadErr:       r.outcome.err,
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
	opCtx, cancel, gen := a.beginResolveOp(ctx)

	go func() {
		defer cancel()
		r := a.resolveAndLoad(opCtx, gen, prov, cfgBin, explicit, defaultEnv)
		if r.cancelled {
			return
		}
		a.resultsCh <- asyncResult{
			kind:          "reprobe_done",
			gen:           gen,
			resolution:    r.resolution,
			hasResolution: true,
			resolveErr:    r.resolveErr,
			envs:          r.outcome.envs,
			envName:       r.outcome.envName,
			items:         r.outcome.items,
			autoOpenPair:  r.outcome.autoOpenPair,
			unpaired:      r.outcome.unpaired,
			statusMsg:     r.outcome.statusMsg,
			loadErr:       r.outcome.err,
		}
	}()
}

func (a *App) closeSettings() {
	a.settingsEditing = false
	a.uninstallConfirm = false
	if a.statusError {
		a.statusError = false
		a.statusText = ""
	}
	a.view = a.prevView
	a.dirty = true
}

func (a *App) toggleSettings(tab int) {
	if a.view == ViewSettings && a.settingsTab == tab {
		a.closeSettings()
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

const settingsVisibleRows = 6

type settingItem struct {
	key     string
	label   string
	display func(*App) string
	editVal func(config.Config) string
	apply   func(*config.Config, string) error
	step    func(*config.Config, int)
	toggle  func(*App)
	action  string
}

func settingsIndexByKey(key string) int {
	for i, item := range settingsSchema {
		if item.key == key {
			return i
		}
	}
	return 0
}

func (a *App) focusSettingsKey(key string) {
	idx := settingsIndexByKey(key)
	a.settingsIdx = idx
	maxScroll := maxInt(0, len(settingsSchema)-settingsVisibleRows)
	if idx < a.settingsScroll {
		a.settingsScroll = idx
	} else if idx >= a.settingsScroll+settingsVisibleRows {
		a.settingsScroll = minInt(maxScroll, maxInt(0, idx-1))
	}
	if a.settingsScroll > maxScroll {
		a.settingsScroll = maxScroll
	}
	if a.settingsScroll < 0 {
		a.settingsScroll = 0
	}
	a.dirty = true
}

func (a *App) installProxySummary() string {
	if a.cfg.HTTPProxyEnabled && strings.TrimSpace(a.cfg.HTTPProxy) != "" {
		return "代理: " + config.MaskProxyURL(a.cfg.HTTPProxy)
	}
	return "代理: 关"
}

func (a *App) toggleHTTPProxy() {
	if a.cfg.HTTPProxyEnabled {
		a.cfg.HTTPProxyEnabled = false
		a.saveConfig()
		return
	}
	raw := strings.TrimSpace(a.cfg.HTTPProxy)
	if raw == "" {
		a.focusSettingsKey("http_proxy")
		a.settingsInput.SetValue("")
		a.settingsEditing = true
		a.setStatus("请先设置代理地址")
		return
	}
	normalized, err := config.NormalizeHTTPProxy(raw)
	if err != nil {
		a.setError(err.Error())
		return
	}
	a.cfg.HTTPProxy = normalized
	a.cfg.HTTPProxyEnabled = true
	a.saveConfig()
}

var settingsSchema []settingItem

func init() {
	settingsSchema = []settingItem{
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
			key:   "http_proxy_enabled",
			label: "HTTP 代理",
			display: func(a *App) string {
				if a.cfg.HTTPProxyEnabled {
					return "开"
				}
				return "关"
			},
			toggle: (*App).toggleHTTPProxy,
		},
		{
			key:   "http_proxy",
			label: "代理地址",
			display: func(a *App) string {
				if strings.TrimSpace(a.cfg.HTTPProxy) == "" {
					return "(未设置)"
				}
				return config.MaskProxyURL(a.cfg.HTTPProxy)
			},
			editVal: func(c config.Config) string { return c.HTTPProxy },
			apply: func(c *config.Config, v string) error {
				normalized, err := config.NormalizeHTTPProxy(v)
				if err != nil {
					return err
				}
				c.HTTPProxy = normalized
				if normalized == "" {
					c.HTTPProxyEnabled = false
				}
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
				wasProxyEnabled := a.cfg.HTTPProxyEnabled
				nextCfg := a.cfg
				if err := item.apply(&nextCfg, a.settingsInput.Value()); err != nil {
					a.settingsEditing = false
					a.setError(err.Error())
					return
				}
				a.cfg = nextCfg
				a.settingsEditing = false
				if item.key == "http_proxy" && wasProxyEnabled && a.cfg.HTTPProxy == "" {
					if a.saveConfig() {
						a.setStatus("已清空代理地址并关闭代理")
					}
					return
				}
				a.saveConfig()
				if item.key == "orca_bin" && a.provisioner != nil {
					a.explicitBin = false
					a.startReprobe(ctx)
				}
				return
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
		a.closeSettings()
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
		if item.toggle != nil {
			item.toggle(a)
		} else if item.step != nil {
			item.step(&a.cfg, -1)
			a.saveConfig()
		} else {
			a.settingsTab = 1
			a.dirty = true
		}
	case input.KeyRight:
		item := settingsSchema[a.settingsIdx]
		if item.toggle != nil {
			item.toggle(a)
		} else if item.step != nil {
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
		if item.toggle != nil {
			item.toggle(a)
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
			a.statusError = false
			a.statusText = ""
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

func (a *App) saveConfig() bool {
	clearedDefault := strings.TrimSpace(a.cfg.DefaultEnvironment) == ""
	a.cfg.Normalize()
	if clearedDefault {
		a.cfg.DefaultEnvironment = ""
	}
	if a.cfgPath != "" {
		if err := config.Save(a.cfgPath, a.cfg); err != nil {
			a.setError("保存配置失败: " + err.Error())
			return false
		}
	}
	if a.onReloadFn != nil {
		a.onReloadFn(a.cfg)
	}
	a.setStatus("配置已保存")
	return true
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
