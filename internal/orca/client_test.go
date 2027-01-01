package orca

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type recordedCall struct {
	name string
	args []string
}

type mockResponse struct {
	stdout   string
	stderr   string
	exitCode int
	err      error
}

type mockRunner struct {
	calls     []recordedCall
	responses []mockResponse
}

func (m *mockRunner) Run(ctx context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	m.calls = append(m.calls, recordedCall{name: name, args: append([]string(nil), args...)})
	if len(m.responses) == 0 {
		return nil, nil, 1, nil
	}
	resp := m.responses[0]
	m.responses = m.responses[1:]
	return []byte(resp.stdout), []byte(resp.stderr), resp.exitCode, resp.err
}

func TestListEnvironments(t *testing.T) {
	mr := &mockRunner{
		responses: []mockResponse{{
			stdout: `{"id":"local","ok":true,"result":{"environments":[{"id":"6302","name":"easepi-ubuntu2","hostPlatform":"linux","lastUsedAt":1798807445848}]}}`,
		}},
	}
	cli := NewClient("orca", mr)
	envs, err := cli.ListEnvironments(context.Background())
	if err != nil {
		t.Fatalf("ListEnvironments failed: %v", err)
	}
	if len(envs) != 2 || !envs[0].IsLocal || envs[1].Name != "easepi-ubuntu2" {
		t.Fatalf("unexpected envs: %+v", envs)
	}
	wantArgs := []string{"environment", "list", "--json"}
	if !reflect.DeepEqual(mr.calls[0].args, wantArgs) {
		t.Fatalf("args = %v, want %v", mr.calls[0].args, wantArgs)
	}
}

func TestAddEnvironment(t *testing.T) {
	mr := &mockRunner{
		responses: []mockResponse{{
			stdout: `{"id":"req1","ok":true,"result":{"environment":{"id":"env-1","name":"lab-box"}}}`,
		}},
	}
	cli := NewClient("orca", mr)
	env, err := cli.AddEnvironment(context.Background(), "lab-box", "orca://pair?code=abc123")
	if err != nil {
		t.Fatalf("AddEnvironment failed: %v", err)
	}
	if env.Name != "lab-box" || env.ID != "env-1" {
		t.Fatalf("unexpected env: %+v", env)
	}
	wantArgs := []string{"environment", "add", "--name", "lab-box", "--pairing-code", "orca://pair?code=abc123", "--json"}
	if !reflect.DeepEqual(mr.calls[0].args, wantArgs) {
		t.Fatalf("args = %v, want %v", mr.calls[0].args, wantArgs)
	}
}

func TestListBotsAndChatsAndTargetEnvironment(t *testing.T) {
	mr := &mockRunner{
		responses: []mockResponse{
			{
				stdout: `{"id":"1","ok":true,"result":{"bots":[
					{"id":"b1","name":"炸天","agent":"antigravity","chats":{"count":1,"home":true}},
					{"id":"b2","name":"easePi","agent":"codex","server":{"name":"easepi-ubuntu2","on":"easepi-ubuntu2"}}
				]}}`,
			},
			{
				stdout: `{"id":"2","ok":true,"result":{"bot":"easePi","chats":[
					{"id":"736c3744-7bca-4ef6-b488-ec39a15e9d3e","title":"Home","lastAsked":"ping","lastSaid":"pong","home":true}
				]}}`,
			},
		},
	}
	cli := NewClient("orca", mr)
	bots, err := cli.ListBots(context.Background(), "local")
	if err != nil {
		t.Fatalf("ListBots failed: %v", err)
	}
	if len(bots) != 2 {
		t.Fatalf("got %d bots", len(bots))
	}
	if got := bots[0].TargetEnvironment("local"); got != "local" {
		t.Fatalf("bot0 target env = %q", got)
	}
	if got := bots[1].TargetEnvironment("local"); got != "easepi-ubuntu2" {
		t.Fatalf("bot1 target env = %q", got)
	}

	chats, err := cli.ListChats(context.Background(), bots[1].TargetEnvironment("local"), bots[1].Name)
	if err != nil {
		t.Fatalf("ListChats failed: %v", err)
	}
	if len(chats) != 1 || chats[0].ID != "736c3744-7bca-4ef6-b488-ec39a15e9d3e" {
		t.Fatalf("unexpected chats: %+v", chats)
	}
	wantArgs := []string{"bot", "chats", "--bot", "easePi", "--environment", "easepi-ubuntu2", "--json"}
	if !reflect.DeepEqual(mr.calls[1].args, wantArgs) {
		t.Fatalf("chat args = %v, want %v", mr.calls[1].args, wantArgs)
	}
}

func TestReadMessagesFiltersToolsAndNoReply(t *testing.T) {
	mr := &mockRunner{
		responses: []mockResponse{{
			stdout: `{"id":"r1","ok":true,"result":{"orcaSessionId":"736c","agent":"codex","state":"done","entries":[
				{"kind":"message","role":"user","text":"你好"},
				{"kind":"tool","name":"shell","state":"completed"},
				{"kind":"message","role":"assistant","text":"NO_REPLY"},
				{"kind":"message","role":"assistant","text":"一切正常 ✅"}
			]}}`,
		}},
	}
	cli := NewClient("orca", mr)
	tr, err := cli.ReadMessages(context.Background(), "easepi-ubuntu2", "736c", 20)
	if err != nil {
		t.Fatalf("ReadMessages failed: %v", err)
	}
	if len(tr.Messages) != 2 {
		t.Fatalf("got %d messages: %+v", len(tr.Messages), tr.Messages)
	}
	if tr.Messages[0].Role != "user" || tr.Messages[1].Text != "一切正常 ✅" {
		t.Fatalf("unexpected messages: %+v", tr.Messages)
	}
	wantArgs := []string{"agent", "read", "orca_session_id:736c", "--limit", "20", "--environment", "easepi-ubuntu2", "--json"}
	if !reflect.DeepEqual(mr.calls[0].args, wantArgs) {
		t.Fatalf("args = %v, want %v", mr.calls[0].args, wantArgs)
	}
}

func TestSendAndWaitFlowAndTimeout(t *testing.T) {
	mr := &mockRunner{
		responses: []mockResponse{
			{
				stdout: `{"id":"send-1","ok":true,"result":{"requestId":"req-99","accepted":true,"status":"queued"}}`,
			},
			{
				stdout:   `{"id":"wait-1","ok":true,"result":{"status":"timed_out"}}`,
				exitCode: 2,
			},
			{
				stdout:   `{"id":"wait-2","ok":true,"result":{"status":"done","outcome":"success"}}`,
				exitCode: 0,
			},
		},
	}
	cli := NewClient("orca", mr)
	res, err := cli.SendMessage(context.Background(), "easepi-ubuntu2", "abc-123", "hello bot")
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}
	if res.RequestID != "req-99" || !res.Accepted {
		t.Fatalf("unexpected SendResult: %+v", res)
	}
	wantSendArgs := []string{"agent", "send", "orca_session_id:abc-123", "hello bot", "--environment", "easepi-ubuntu2", "--json"}
	if !reflect.DeepEqual(mr.calls[0].args, wantSendArgs) {
		t.Fatalf("send args = %v, want %v", mr.calls[0].args, wantSendArgs)
	}

	w1, err := cli.WaitRequest(context.Background(), "easepi-ubuntu2", res.RequestID, 45)
	if err != nil {
		t.Fatalf("WaitRequest timeout returned err: %v", err)
	}
	if !w1.TimedOut || w1.Status != "timed_out" {
		t.Fatalf("expected timed_out, got %+v", w1)
	}

	w2, err := cli.WaitRequest(context.Background(), "easepi-ubuntu2", res.RequestID, 45)
	if err != nil {
		t.Fatalf("WaitRequest done failed: %v", err)
	}
	if w2.TimedOut || w2.Status != "done" || w2.Outcome != "success" {
		t.Fatalf("unexpected WaitResult: %+v", w2)
	}
}

func TestCLIErrorEnvelope(t *testing.T) {
	mr := &mockRunner{
		responses: []mockResponse{{
			stdout:   `{"id":"e1","ok":false,"error":{"code":"invalid_argument","message":"Name the bot with --bot"}}`,
			exitCode: 1,
		}},
	}
	cli := NewClient("orca", mr)
	_, err := cli.ListChats(context.Background(), "local", "missing")
	if err == nil || !strings.Contains(err.Error(), "invalid_argument") {
		t.Fatalf("expected invalid_argument error, got %v", err)
	}
}

func TestClientSetBinAndGetBinConcurrency(t *testing.T) {
	mr := &mockRunner{
		responses: []mockResponse{
			{stdout: `{"id":"1","ok":true,"result":{"environments":[]}}`},
			{stdout: `{"id":"2","ok":true,"result":{"environments":[]}}`},
		},
	}
	cli := NewClient("", mr)
	if got := cli.GetBin(); got != "orca" {
		t.Fatalf("initial GetBin = %q, want orca", got)
	}
	if _, err := cli.ListEnvironments(context.Background()); err != nil {
		t.Fatalf("first ListEnvironments: %v", err)
	}

	cli.SetBin("  /managed/current/bin/orca-ide  ")
	if got := cli.GetBin(); got != "/managed/current/bin/orca-ide" {
		t.Fatalf("updated GetBin = %q", got)
	}
	if _, err := cli.ListEnvironments(context.Background()); err != nil {
		t.Fatalf("second ListEnvironments: %v", err)
	}
	if mr.calls[0].name != "orca" || mr.calls[1].name != "/managed/current/bin/orca-ide" {
		t.Fatalf("unexpected runner calls: %+v", mr.calls)
	}

	// Verify concurrent SetBin/GetBin has no races.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				cli.SetBin("/opt/orca/bin/orca-ide")
				cli.SetBin("")
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if b := cli.GetBin(); b == "" {
					t.Errorf("GetBin returned empty string")
				}
			}
		}()
	}
	wg.Wait()
}

func TestNewUnboundClientRefusesBareOrcaBeforeSetBin(t *testing.T) {
	mr := &mockRunner{
		responses: []mockResponse{
			{stdout: `{"id":"1","ok":true,"result":{"environments":[]}}`},
		},
	}
	cli := NewUnboundClient(mr)
	if got := cli.GetBin(); got != "" {
		t.Fatalf("initial unbound GetBin = %q, want empty", got)
	}
	if _, err := cli.ListEnvironments(context.Background()); err == nil {
		t.Fatal("expected error when invoking unbound client before SetBin")
	}
	if len(mr.calls) != 0 {
		t.Fatalf("unbound client must not invoke Runner, got %+v", mr.calls)
	}

	cli.SetBin("/managed/current/bin/orca-ide")
	if _, err := cli.ListEnvironments(context.Background()); err != nil {
		t.Fatalf("ListEnvironments after SetBin failed: %v", err)
	}
	if len(mr.calls) != 1 || mr.calls[0].name != "/managed/current/bin/orca-ide" {
		t.Fatalf("unexpected runner calls: %+v", mr.calls)
	}

	// Clearing bin unbinds the client again rather than falling back to bare "orca".
	cli.SetBin("")
	if got := cli.GetBin(); got != "" {
		t.Fatalf("GetBin after clearing unbound client = %q, want empty", got)
	}
	if _, err := cli.ListEnvironments(context.Background()); err == nil {
		t.Fatal("expected error after unbinding client")
	}
	if len(mr.calls) != 1 {
		t.Fatalf("expected no additional Runner calls while unbound, got %+v", mr.calls)
	}
}
