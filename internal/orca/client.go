package orca

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Client drives the locally installed `orca` CLI using JSON mode.
type Client struct {
	mu           sync.RWMutex
	bin          string
	allowUnbound bool
	Runner       CommandRunner
}

// NewClient constructs an Orca CLI client.
func NewClient(bin string, runner CommandRunner) *Client {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		bin = "orca"
	}
	if runner == nil {
		runner = NewExecRunner()
	}
	return &Client{
		bin:    bin,
		Runner: runner,
	}
}

// NewUnboundClient constructs an Orca CLI client with no binary bound until SetBin
// is called with a resolved executable path. Invoking any CLI method while unbound
// returns an error instead of executing bare "orca" (ADR-0001).
func NewUnboundClient(runner CommandRunner) *Client {
	if runner == nil {
		runner = NewExecRunner()
	}
	return &Client{
		allowUnbound: true,
		Runner:       runner,
	}
}

// SetBin dynamically updates the active Orca CLI executable path in a thread-safe manner.
func (c *Client) SetBin(bin string) {
	bin = strings.TrimSpace(bin)
	c.mu.Lock()
	if bin == "" && !c.allowUnbound {
		bin = "orca"
	}
	c.bin = bin
	c.mu.Unlock()
}

// GetBin returns the active Orca CLI executable path.
func (c *Client) GetBin() string {
	c.mu.RLock()
	bin := c.bin
	unbound := c.allowUnbound
	c.mu.RUnlock()
	if bin == "" && !unbound {
		return "orca"
	}
	return bin
}

type cliEnvelope struct {
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *cliError       `json:"error,omitempty"`
}

type cliError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *cliError) String() string {
	if e == nil {
		return ""
	}
	if e.Code != "" && e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// FormatSessionID normalizes a chat/session UUID to the `orca_session_id:<id>` form.
func FormatSessionID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "orca_session_id:") {
		return id
	}
	return "orca_session_id:" + id
}

func appendEnvArgs(args []string, env string) []string {
	env = strings.TrimSpace(env)
	if env == "" {
		return args
	}
	return append(args, "--environment", env)
}

func (c *Client) runJSON(ctx context.Context, args ...string) (cliEnvelope, int, error) {
	bin := c.GetBin()
	if bin == "" {
		return cliEnvelope{}, -1, fmt.Errorf("orca CLI binary is not resolved yet")
	}
	stdout, stderr, exitCode, err := c.Runner.Run(ctx, bin, args...)
	if err != nil {
		return cliEnvelope{}, exitCode, fmt.Errorf("run %s %s: %w", bin, strings.Join(args, " "), err)
	}

	raw := extractJSON(stdout)
	if len(raw) == 0 {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(stdout))
		}
		if msg == "" {
			msg = fmt.Sprintf("exit code %d with empty output", exitCode)
		}
		return cliEnvelope{}, exitCode, fmt.Errorf("orca %s: %s", strings.Join(args, " "), msg)
	}

	var env cliEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return cliEnvelope{}, exitCode, fmt.Errorf("parse orca JSON (%s): %w", strings.Join(args, " "), err)
	}
	return env, exitCode, nil
}

// extractJSON locates the outermost JSON object in stdout in case the CLI emits
// diagnostic lines before or after the JSON payload.
func extractJSON(b []byte) []byte {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		return []byte(trimmed)
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start >= 0 && end > start {
		return []byte(trimmed[start : end+1])
	}
	return nil
}

// ListEnvironments returns local plus all saved remote Orca environments.
func (c *Client) ListEnvironments(ctx context.Context) ([]Environment, error) {
	envs := []Environment{
		{
			ID:           "local",
			Name:         "local",
			HostPlatform: "local",
			IsLocal:      true,
		},
	}

	resp, exitCode, err := c.runJSON(ctx, "environment", "list", "--json")
	if err != nil {
		return envs, err
	}
	if !resp.OK || exitCode != 0 {
		return envs, fmt.Errorf("environment list failed: %s", resp.Error.String())
	}

	var payload struct {
		Environments []Environment `json:"environments"`
	}
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &payload); err != nil {
			return envs, fmt.Errorf("decode environments: %w", err)
		}
	}
	envs = append(envs, payload.Environments...)
	return envs, nil
}

// AddEnvironment pairs and saves a remote Orca server using a pairing code.
func (c *Client) AddEnvironment(ctx context.Context, name, pairingCode string) (*Environment, error) {
	name = strings.TrimSpace(name)
	pairingCode = strings.TrimSpace(pairingCode)
	if name == "" {
		return nil, fmt.Errorf("environment name is required")
	}
	if pairingCode == "" {
		return nil, fmt.Errorf("pairing code is required")
	}

	resp, exitCode, err := c.runJSON(ctx, "environment", "add", "--name", name, "--pairing-code", pairingCode, "--json")
	if err != nil {
		return nil, err
	}
	if !resp.OK || exitCode != 0 {
		return nil, fmt.Errorf("environment add failed: %s", resp.Error.String())
	}

	var payload struct {
		Environment *Environment `json:"environment"`
		ID          string       `json:"id"`
		Name        string       `json:"name"`
	}
	_ = json.Unmarshal(resp.Result, &payload)
	if payload.Environment != nil {
		return payload.Environment, nil
	}
	envName := payload.Name
	if envName == "" {
		envName = name
	}
	return &Environment{
		ID:   payload.ID,
		Name: envName,
	}, nil
}

// RemoveEnvironment removes a saved remote Orca environment by selector. The
// implicit built-in local environment is protected at this boundary.
func (c *Client) RemoveEnvironment(ctx context.Context, selector string) error {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return fmt.Errorf("environment selector is required")
	}
	if strings.EqualFold(selector, "local") {
		return fmt.Errorf("built-in local environment cannot be removed")
	}

	resp, exitCode, err := c.runJSON(ctx, "environment", "rm", "--environment", selector, "--json")
	if err != nil {
		return err
	}
	if !resp.OK || exitCode != 0 {
		return fmt.Errorf("environment rm failed: %s", resp.Error.String())
	}
	return nil
}

// ListBots lists bots reachable from the selected Orca environment.
func (c *Client) ListBots(ctx context.Context, env string) ([]Bot, error) {
	args := appendEnvArgs([]string{"bot", "list"}, env)
	args = append(args, "--json")

	resp, exitCode, err := c.runJSON(ctx, args...)
	if err != nil {
		return nil, err
	}
	if !resp.OK || exitCode != 0 {
		return nil, fmt.Errorf("bot list failed: %s", resp.Error.String())
	}

	var payload struct {
		Bots []Bot `json:"bots"`
	}
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &payload); err != nil {
			return nil, fmt.Errorf("decode bots: %w", err)
		}
	}
	return payload.Bots, nil
}

// ListChats returns the active chats belonging to a bot on the specified environment.
func (c *Client) ListChats(ctx context.Context, env, botName string) ([]Chat, error) {
	botName = strings.TrimSpace(botName)
	if botName == "" {
		return nil, fmt.Errorf("bot name is required")
	}
	args := appendEnvArgs([]string{"bot", "chats", "--bot", botName}, env)
	args = append(args, "--json")

	resp, exitCode, err := c.runJSON(ctx, args...)
	if err != nil {
		return nil, err
	}
	if !resp.OK || exitCode != 0 {
		return nil, fmt.Errorf("bot chats failed: %s", resp.Error.String())
	}

	var payload struct {
		Bot   string `json:"bot"`
		Chats []Chat `json:"chats"`
	}
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &payload); err != nil {
			return nil, fmt.Errorf("decode bot chats: %w", err)
		}
	}
	return payload.Chats, nil
}

// ListAgentSessions lists agent/chat sessions with live Orca places.
func (c *Client) ListAgentSessions(ctx context.Context, env string) ([]AgentSession, error) {
	args := appendEnvArgs([]string{"agent", "list"}, env)
	args = append(args, "--json")

	resp, exitCode, err := c.runJSON(ctx, args...)
	if err != nil {
		return nil, err
	}
	if !resp.OK || exitCode != 0 {
		return nil, fmt.Errorf("agent list failed: %s", resp.Error.String())
	}

	var payload struct {
		Agents []AgentSession `json:"agents"`
	}
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &payload); err != nil {
			return nil, fmt.Errorf("decode agent list: %w", err)
		}
	}
	return payload.Agents, nil
}

// ShowAgentSession reports the live places for one Orca agent session.
func (c *Client) ShowAgentSession(ctx context.Context, env, sessionID string) (*AgentSession, error) {
	sid := FormatSessionID(sessionID)
	if sid == "" {
		return nil, fmt.Errorf("session ID is required")
	}
	args := appendEnvArgs([]string{"agent", "show", sid}, env)
	args = append(args, "--json")

	resp, exitCode, err := c.runJSON(ctx, args...)
	if err != nil {
		return nil, err
	}
	if !resp.OK || exitCode != 0 {
		return nil, fmt.Errorf("agent show failed: %s", resp.Error.String())
	}

	var session AgentSession
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &session); err != nil {
			return nil, fmt.Errorf("decode agent show: %w", err)
		}
	}
	return &session, nil
}

// ReadMessages fetches the recent transcript for a bot chat session.
func (c *Client) ReadMessages(ctx context.Context, env, sessionID string, limit int) (*Transcript, error) {
	sid := FormatSessionID(sessionID)
	if sid == "" {
		return nil, fmt.Errorf("session ID is required")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	args := []string{"agent", "read", sid, "--limit", strconv.Itoa(limit)}
	args = appendEnvArgs(args, env)
	args = append(args, "--json")

	resp, exitCode, err := c.runJSON(ctx, args...)
	if err != nil {
		return nil, err
	}
	if !resp.OK || exitCode != 0 {
		return nil, fmt.Errorf("agent read failed: %s", resp.Error.String())
	}

	var payload struct {
		OrcaSessionID string `json:"orcaSessionId"`
		Agent         string `json:"agent"`
		State         string `json:"state"`
		Limited       bool   `json:"limited"`
		Entries       []struct {
			Kind  string `json:"kind"`
			Role  string `json:"role"`
			Text  string `json:"text"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(resp.Result, &payload); err != nil {
		return nil, fmt.Errorf("decode transcript: %w", err)
	}

	out := &Transcript{
		SessionID: payload.OrcaSessionID,
		Agent:     payload.Agent,
		State:     payload.State,
		Limited:   payload.Limited,
	}
	if out.SessionID == "" {
		out.SessionID = strings.TrimPrefix(sid, "orca_session_id:")
	}

	for _, e := range payload.Entries {
		if e.Kind != "message" {
			continue
		}
		text := strings.TrimSpace(e.Text)
		if text == "" || text == "NO_REPLY" {
			continue
		}
		role := e.Role
		if role == "" {
			role = "assistant"
		}
		out.Messages = append(out.Messages, Message{
			Role: role,
			Text: text,
		})
	}
	return out, nil
}

// SendMessage submits a text message to a chat session via `orca agent send`.
func (c *Client) SendMessage(ctx context.Context, env, sessionID, text string) (*SendResult, error) {
	sid := FormatSessionID(sessionID)
	text = strings.TrimSpace(text)
	if sid == "" {
		return nil, fmt.Errorf("session ID is required")
	}
	if text == "" {
		return nil, fmt.Errorf("message text is empty")
	}

	args := []string{"agent", "send", sid, text}
	args = appendEnvArgs(args, env)
	args = append(args, "--json")

	resp, exitCode, err := c.runJSON(ctx, args...)
	if err != nil {
		return nil, err
	}
	if !resp.OK || exitCode != 0 {
		return nil, fmt.Errorf("agent send failed: %s", resp.Error.String())
	}

	var payload struct {
		RequestID    string `json:"requestId"`
		RequestIDAlt string `json:"request_id"`
		ID           string `json:"id"`
		Accepted     *bool  `json:"accepted"`
		Status       string `json:"status"`
	}
	if len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, &payload); err != nil {
			return nil, fmt.Errorf("decode send result: %w", err)
		}
	}

	reqID := payload.RequestID
	if reqID == "" {
		reqID = payload.RequestIDAlt
	}
	if reqID == "" {
		reqID = payload.ID
	}
	if reqID == "" {
		reqID = resp.ID
	}

	accepted := true
	if payload.Accepted != nil {
		accepted = *payload.Accepted
	}

	return &SendResult{
		RequestID: reqID,
		Accepted:  accepted,
		Status:    payload.Status,
	}, nil
}

// WaitRequest blocks until the turn handling requestID settles or times out.
// Per `orca agent wait --help`, exit code 0 = done, 2 = timed_out, 1 = other terminal state.
func (c *Client) WaitRequest(ctx context.Context, env, requestID string, timeoutSec int) (*WaitResult, error) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return nil, fmt.Errorf("request ID is required")
	}
	if timeoutSec <= 0 {
		timeoutSec = 60
	}
	if timeoutSec > 600 {
		timeoutSec = 600
	}

	args := []string{"agent", "wait", requestID, "--timeout", strconv.Itoa(timeoutSec)}
	args = appendEnvArgs(args, env)
	args = append(args, "--json")

	resp, exitCode, err := c.runJSON(ctx, args...)
	if err != nil {
		return nil, err
	}

	var payload struct {
		Status  string `json:"status"`
		State   string `json:"state"`
		Outcome string `json:"outcome"`
	}
	if len(resp.Result) > 0 {
		_ = json.Unmarshal(resp.Result, &payload)
	}

	status := payload.Status
	if status == "" {
		status = payload.State
	}
	if exitCode == 2 || status == "timed_out" {
		return &WaitResult{
			Status:   "timed_out",
			Outcome:  payload.Outcome,
			TimedOut: true,
			ExitCode: exitCode,
		}, nil
	}
	if !resp.OK {
		return nil, fmt.Errorf("agent wait failed: %s", resp.Error.String())
	}
	if status == "" && exitCode == 0 {
		status = "done"
	}
	return &WaitResult{
		Status:   status,
		Outcome:  payload.Outcome,
		TimedOut: false,
		ExitCode: exitCode,
	}, nil
}
