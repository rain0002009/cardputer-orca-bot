package orca

import (
	"context"
	"strings"
)

// Environment represents either the implicit "local" Orca runtime or a saved
// paired remote Orca server from `orca environment list --json`.
type Environment struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	HostPlatform string `json:"hostPlatform"`
	LastUsedAt   int64  `json:"lastUsedAt"`
	IsLocal      bool   `json:"-"`
}

// BotServer identifies a paired server when a remote bot appears in local `orca bot list`.
type BotServer struct {
	Name string `json:"name"`
	On   string `json:"on"`
}

// BotChatsSummary summarizes chats attached to a bot.
type BotChatsSummary struct {
	Count int  `json:"count"`
	Home  bool `json:"home"`
}

// Bot represents an Orca bot returned by `orca bot list --json`.
type Bot struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	Agent     string           `json:"agent"`
	Paused    bool             `json:"paused"`
	Specialty string           `json:"specialty"`
	Chats     *BotChatsSummary `json:"chats,omitempty"`
	Server    *BotServer       `json:"server,omitempty"`
}

// TargetEnvironment returns the environment selector required to address this bot.
func (b Bot) TargetEnvironment(currentEnv string) string {
	if b.Server != nil && b.Server.On != "" {
		return b.Server.On
	}
	if currentEnv == "" {
		return "local"
	}
	return currentEnv
}

// ChatTurn describes the last turn outcome for a bot chat.
type ChatTurn struct {
	State   string `json:"state"`
	At      int64  `json:"at"`
	Outcome string `json:"outcome"`
}

// Chat represents one chat session under a bot from `orca bot chats --json`.
type Chat struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	LastActivityAt int64     `json:"lastActivityAt"`
	LastAsked      string    `json:"lastAsked"`
	LastSaid       string    `json:"lastSaid"`
	LastTurn       *ChatTurn `json:"lastTurn,omitempty"`
	Home           bool      `json:"home"`
	Closed         bool      `json:"closed"`
}

// IsSuspiciousBlank reports whether a non-Home chat has no user-visible history
// or turn record. Such chats are candidates for stale-session filtering, but are
// hidden only after active-agent-session checks.
func (c Chat) IsSuspiciousBlank() bool {
	return !c.Home &&
		strings.TrimSpace(c.Title) == "" &&
		strings.TrimSpace(c.LastAsked) == "" &&
		strings.TrimSpace(c.LastSaid) == "" &&
		c.LastTurn == nil
}

// DisplayTitle returns a user-friendly label for the chat.
func (c Chat) DisplayTitle() string {
	if c.Title != "" {
		return c.Title
	}
	if c.Home {
		return "Home"
	}
	if len(c.ID) >= 8 {
		return "Chat " + c.ID[:8]
	}
	return "Chat"
}

// Preview returns a short one-line preview of the latest activity.
func (c Chat) Preview() string {
	if c.LastSaid != "" {
		return c.LastSaid
	}
	if c.LastAsked != "" {
		return c.LastAsked
	}
	return "(暂无消息)"
}

// Message is a normalized user/assistant/system entry displayed in the chat UI.
type Message struct {
	Role string // "user", "assistant", "tool", "system"
	Text string
}

// Transcript represents the conversation returned by `orca agent read --json`.
type Transcript struct {
	SessionID string
	Agent     string
	State     string
	Limited   bool
	Messages  []Message
}

// SendResult holds the receipt from `orca agent send --json`.
type SendResult struct {
	RequestID string
	Accepted  bool
	Status    string
}

// WaitResult holds the outcome from `orca agent wait --json`.
type WaitResult struct {
	Status   string // done, shared, timed_out, unproven, fenced, refused
	Outcome  string // success, failed, cancelled, ...
	TimedOut bool
	ExitCode int
}

// AgentPlace is one live pane/place reported for an Orca agent session.
type AgentPlace struct {
	OrcaSessionID string `json:"orcaSessionId"`
	Kind          string `json:"kind"`
	State         string `json:"state"`
}

// AgentSession describes an Orca session from `orca agent list/show --json`.
type AgentSession struct {
	OrcaSessionID string       `json:"orcaSessionId"`
	Kind          string       `json:"kind"`
	Places        []AgentPlace `json:"places,omitempty"`
}

// Service is the high-level Orca Bots backend consumed by the UI.
type Service interface {
	ListEnvironments(ctx context.Context) ([]Environment, error)
	AddEnvironment(ctx context.Context, name, pairingCode string) (*Environment, error)
	RemoveEnvironment(ctx context.Context, selector string) error
	ListBots(ctx context.Context, env string) ([]Bot, error)
	ListChats(ctx context.Context, env, botName string) ([]Chat, error)
	ListAgentSessions(ctx context.Context, env string) ([]AgentSession, error)
	ShowAgentSession(ctx context.Context, env, sessionID string) (*AgentSession, error)
	ReadMessages(ctx context.Context, env, sessionID string, limit int) (*Transcript, error)
	SendMessage(ctx context.Context, env, sessionID, text string) (*SendResult, error)
	WaitRequest(ctx context.Context, env, requestID string, timeoutSec int) (*WaitResult, error)
}
