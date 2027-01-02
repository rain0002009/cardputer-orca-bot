package orca

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// DemoClient provides realistic offline Orca Bots data for Windows preview (--demo)
// and deterministic 320x170 screenshot rendering.
type DemoClient struct {
	mu           sync.Mutex
	envs         []Environment
	botsByEnv    map[string][]Bot
	chatsByKey   map[string][]Chat
	messagesByID map[string][]Message
	delay        time.Duration
	nextReq      int
}

// NewDemoClient constructs a populated offline mock Orca service.
func NewDemoClient(replyDelay time.Duration) *DemoClient {
	now := time.Now().UnixMilli()
	return &DemoClient{
		delay: replyDelay,
		envs: []Environment{
			{ID: "local", Name: "local", HostPlatform: "local", IsLocal: true},
			{ID: "env-remote", Name: "my-server", HostPlatform: "linux", LastUsedAt: now - 60_000},
			{ID: "env-lab", Name: "homelab-gpu", HostPlatform: "linux", LastUsedAt: now - 3600_000},
		},
		botsByEnv: map[string][]Bot{
			"local": {
				{
					ID:        "bot-demo",
					Name:      "DemoBot",
					Agent:     "antigravity",
					Specialty: "编程与系统助手，支持任务编排和远程节点联动",
					Chats:     &BotChatsSummary{Count: 2, Home: true},
				},
				{
					ID:        "bot-ops",
					Name:      "OpsBot",
					Agent:     "codex",
					Specialty: "Linux 节点运维与调试助手",
					Server:    &BotServer{Name: "my-server", On: "my-server"},
				},
			},
			"my-server": {
				{
					ID:        "bot-ops",
					Name:      "OpsBot",
					Agent:     "codex",
					Specialty: "Linux 节点运维与调试助手",
					Chats:     &BotChatsSummary{Count: 2, Home: true},
				},
			},
			"homelab-gpu": {
				{
					ID:        "bot-lab",
					Name:      "LabOps",
					Agent:     "claude",
					Specialty: "GPU 训练任务监控与日志巡检",
					Chats:     &BotChatsSummary{Count: 1, Home: true},
				},
			},
		},
		chatsByKey: map[string][]Chat{
			"local/DemoBot": {
				{
					ID:             "demo-chat-main-home",
					Title:          "Home",
					LastActivityAt: now - 120_000,
					LastAsked:      "检查一下 CardputerZero 打包状态",
					LastSaid:       "已完成 arm64 交叉编译与 320x170 界面检查，所有测试通过。",
					Home:           true,
					LastTurn:       &ChatTurn{State: "settled", At: now - 120_000, Outcome: "success"},
				},
				{
					ID:             "demo-chat-main-dev",
					Title:          "Cardputer 应用开发",
					LastActivityAt: now - 900_000,
					LastAsked:      "Noto CJK 字体字号建议多少？",
					LastSaid:       "建议不小于 12px，优先加载系统内置 Noto CJK Sans。",
					Home:           false,
					LastTurn:       &ChatTurn{State: "settled", At: now - 900_000, Outcome: "success"},
				},
			},
			"my-server/OpsBot": {
				{
					ID:             "demo-chat-ops-home",
					Title:          "Home",
					LastActivityAt: now - 300_000,
					LastAsked:      "查看节点负载与网络延迟",
					LastSaid:       "CPU 负载 0.24，内存占用 38%，WebSocket 与 SSH 隧道正常。",
					Home:           true,
					LastTurn:       &ChatTurn{State: "settled", At: now - 300_000, Outcome: "success"},
				},
				{
					ID:             "demo-chat-ops-deploy",
					Title:          "服务部署日志",
					LastActivityAt: now - 7200_000,
					LastAsked:      "重启 orcad 后状态正常吗？",
					LastSaid:       "orcad.service active (running)，端口监听正常。",
					Home:           false,
				},
			},
			"homelab-gpu/LabOps": {
				{
					ID:             "demo-chat-lab-home",
					Title:          "Home",
					LastActivityAt: now - 5400_000,
					LastAsked:      "显存占用情况如何？",
					LastSaid:       "GPU0 显存 6.2/24 GB，温度 47°C。",
					Home:           true,
				},
			},
		},
		messagesByID: map[string][]Message{
			"demo-chat-main-home": {
				{Role: "user", Text: "帮我检查一下 my-server 节点的连通性。"},
				{Role: "assistant", Text: "节点 my-server 已通过 SSH 隧道在线，RTT 约 6ms，Bot OpsBot 状态空闲。"},
				{Role: "user", Text: "很好！检查一下 CardputerZero 打包状态。"},
				{Role: "assistant", Text: "已完成 arm64 交叉编译与 320x170 界面检查，所有单元测试均已通过，可直接安装到设备测试。"},
			},
			"demo-chat-main-dev": {
				{Role: "user", Text: "Noto CJK 字体字号建议多少？"},
				{Role: "assistant", Text: "按 CP0_dev.md 规范，建议 12px 及以上 Regular 字重，优先使用系统内置 Noto CJK Sans。"},
			},
			"demo-chat-ops-home": {
				{Role: "user", Text: "查看节点负载与网络延迟"},
				{Role: "assistant", Text: "CPU 负载 0.24，内存占用 38%，WebSocket 与 SSH 隧道均正常。"},
			},
			"demo-chat-ops-deploy": {
				{Role: "user", Text: "重启 orcad 后状态正常吗？"},
				{Role: "assistant", Text: "orcad.service active (running)，端口监听正常。"},
			},
			"demo-chat-lab-home": {
				{Role: "user", Text: "显存占用情况如何？"},
				{Role: "assistant", Text: "GPU0 显存 6.2/24 GB，温度 47°C。"},
			},
		},
	}
}

func (d *DemoClient) ListEnvironments(ctx context.Context) ([]Environment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Environment, len(d.envs))
	copy(out, d.envs)
	return out, nil
}

func (d *DemoClient) AddEnvironment(ctx context.Context, name, pairingCode string) (*Environment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if name == "" || pairingCode == "" {
		return nil, fmt.Errorf("name and pairing code required")
	}
	env := Environment{
		ID:           "env-" + name,
		Name:         name,
		HostPlatform: "linux",
		LastUsedAt:   time.Now().UnixMilli(),
	}
	d.envs = append(d.envs, env)
	d.botsByEnv[name] = []Bot{
		{
			ID:        "bot-" + name,
			Name:      name + "-bot",
			Agent:     "codex",
			Specialty: "新配对节点示例 Bot",
			Chats:     &BotChatsSummary{Count: 1, Home: true},
		},
	}
	chatID := "demo-chat-" + name
	d.chatsByKey[name+"/"+name+"-bot"] = []Chat{
		{
			ID:             chatID,
			Title:          "Home",
			LastActivityAt: time.Now().UnixMilli(),
			LastSaid:       "已通过配对码成功连接到 " + name,
			Home:           true,
		},
	}
	d.messagesByID[chatID] = []Message{
		{Role: "assistant", Text: "已通过配对码成功连接到 " + name + "，现在可以发送消息了。"},
	}
	return &env, nil
}

func (d *DemoClient) RemoveEnvironment(ctx context.Context, selector string) error {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return fmt.Errorf("environment selector is required")
	}
	if strings.EqualFold(selector, "local") {
		return fmt.Errorf("built-in local environment cannot be removed")
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	index := -1
	name := ""
	for i, env := range d.envs {
		if env.IsLocal && (strings.EqualFold(selector, env.ID) || strings.EqualFold(selector, env.Name)) {
			return fmt.Errorf("built-in local environment cannot be removed")
		}
		if selector == env.ID || selector == env.Name {
			index = i
			name = env.Name
			break
		}
	}
	if index < 0 {
		return fmt.Errorf("environment %q not found", selector)
	}

	d.envs = append(d.envs[:index], d.envs[index+1:]...)
	delete(d.botsByEnv, name)
	for key := range d.chatsByKey {
		if strings.HasPrefix(key, name+"/") {
			delete(d.chatsByKey, key)
		}
	}
	return nil
}

func (d *DemoClient) ListBots(ctx context.Context, env string) ([]Bot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if env == "" {
		env = "local"
	}
	src := d.botsByEnv[env]
	out := make([]Bot, len(src))
	copy(out, src)
	return out, nil
}

func (d *DemoClient) ListChats(ctx context.Context, env, botName string) ([]Chat, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if env == "" {
		env = "local"
	}
	src := d.chatsByKey[env+"/"+botName]
	out := make([]Chat, len(src))
	copy(out, src)
	return out, nil
}

func (d *DemoClient) ListAgentSessions(ctx context.Context, env string) ([]AgentSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if env == "" {
		env = "local"
	}
	var out []AgentSession
	for key, chats := range d.chatsByKey {
		if !strings.HasPrefix(key, env+"/") {
			continue
		}
		for _, chat := range chats {
			if chat.Closed {
				continue
			}
			out = append(out, AgentSession{
				OrcaSessionID: chat.ID,
				Kind:          "chat",
				Places: []AgentPlace{{
					OrcaSessionID: chat.ID,
					Kind:          "chat",
					State:         "done",
				}},
			})
		}
	}
	return out, nil
}

func (d *DemoClient) ShowAgentSession(ctx context.Context, env, sessionID string) (*AgentSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if env == "" {
		env = "local"
	}
	sessionID = strings.TrimSpace(sessionID)
	sessionID = strings.TrimPrefix(sessionID, "orca_session_id:")
	for key, chats := range d.chatsByKey {
		if !strings.HasPrefix(key, env+"/") {
			continue
		}
		for _, chat := range chats {
			if chat.ID != sessionID || chat.Closed {
				continue
			}
			return &AgentSession{
				OrcaSessionID: chat.ID,
				Kind:          "chat",
				Places: []AgentPlace{{
					OrcaSessionID: chat.ID,
					Kind:          "chat",
					State:         "done",
				}},
			}, nil
		}
	}
	return &AgentSession{OrcaSessionID: sessionID, Kind: "chat"}, nil
}

func (d *DemoClient) ReadMessages(ctx context.Context, env, sessionID string, limit int) (*Transcript, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	msgs := d.messagesByID[sessionID]
	if limit > 0 && len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	copied := make([]Message, len(msgs))
	copy(copied, msgs)
	return &Transcript{
		SessionID: sessionID,
		Agent:     "demo",
		State:     "done",
		Messages:  copied,
	}, nil
}

func (d *DemoClient) SendMessage(ctx context.Context, env, sessionID, text string) (*SendResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nextReq++
	reqID := fmt.Sprintf("demo-req-%d", d.nextReq)
	d.messagesByID[sessionID] = append(d.messagesByID[sessionID],
		Message{Role: "user", Text: text},
		Message{Role: "assistant", Text: fmt.Sprintf("[Demo 回复] 已收到你的消息：「%s」。CardputerZero 320x170 客户端运行流畅！", text)},
	)
	return &SendResult{
		RequestID: reqID,
		Accepted:  true,
		Status:    "accepted",
	}, nil
}

func (d *DemoClient) WaitRequest(ctx context.Context, env, requestID string, timeoutSec int) (*WaitResult, error) {
	if d.delay > 0 {
		select {
		case <-time.After(d.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &WaitResult{
		Status:   "done",
		Outcome:  "success",
		ExitCode: 0,
	}, nil
}
