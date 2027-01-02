package orca

import (
	"context"
	"strings"
	"testing"
)

func TestDemoClientRemoveEnvironment(t *testing.T) {
	ctx := context.Background()
	demo := NewDemoClient(0)

	if err := demo.RemoveEnvironment(ctx, "my-server"); err != nil {
		t.Fatalf("RemoveEnvironment failed: %v", err)
	}
	envs, err := demo.ListEnvironments(ctx)
	if err != nil {
		t.Fatalf("ListEnvironments failed: %v", err)
	}
	for _, env := range envs {
		if env.Name == "my-server" {
			t.Fatalf("removed environment still listed: %+v", envs)
		}
	}
	if bots, err := demo.ListBots(ctx, "my-server"); err != nil || len(bots) != 0 {
		t.Fatalf("removed environment bots = %+v, %v", bots, err)
	}
	if chats, err := demo.ListChats(ctx, "my-server", "OpsBot"); err != nil || len(chats) != 0 {
		t.Fatalf("removed environment chats = %+v, %v", chats, err)
	}
}

func TestDemoClientRemoveEnvironmentRejectsLocal(t *testing.T) {
	ctx := context.Background()
	demo := NewDemoClient(0)

	err := demo.RemoveEnvironment(ctx, "local")
	if err == nil || !strings.Contains(err.Error(), "built-in local") {
		t.Fatalf("expected built-in local rejection, got %v", err)
	}
	envs, listErr := demo.ListEnvironments(ctx)
	if listErr != nil {
		t.Fatalf("ListEnvironments failed: %v", listErr)
	}
	found := false
	for _, env := range envs {
		if env.IsLocal && env.Name == "local" {
			found = true
		}
	}
	if !found {
		t.Fatalf("built-in local was removed: %+v", envs)
	}
}

func TestDemoClientRemoveEnvironmentByID(t *testing.T) {
	ctx := context.Background()
	demo := NewDemoClient(0)

	added, err := demo.AddEnvironment(ctx, "new-node", "orca://pair?code=abc123")
	if err != nil {
		t.Fatalf("AddEnvironment failed: %v", err)
	}
	if err := demo.RemoveEnvironment(ctx, added.ID); err != nil {
		t.Fatalf("RemoveEnvironment by ID failed: %v", err)
	}
	if _, err := demo.ListBots(ctx, added.Name); err != nil {
		t.Fatalf("ListBots after removal failed: %v", err)
	}
	if bots, _ := demo.ListBots(ctx, added.Name); len(bots) != 0 {
		t.Fatalf("removed demo node retained bots: %+v", bots)
	}
}

func TestDemoClientAgentSessionVisibility(t *testing.T) {
	ctx := context.Background()
	demo := NewDemoClient(0)

	sessions, err := demo.ListAgentSessions(ctx, "local")
	if err != nil {
		t.Fatalf("ListAgentSessions failed: %v", err)
	}
	found := false
	for _, session := range sessions {
		if session.OrcaSessionID == "demo-chat-main-dev" {
			found = true
			if len(session.Places) != 1 {
				t.Fatalf("demo active session places = %+v, want one", session.Places)
			}
		}
	}
	if !found {
		t.Fatalf("active demo chat missing from sessions: %+v", sessions)
	}

	shown, err := demo.ShowAgentSession(ctx, "local", "orca_session_id:demo-chat-main-dev")
	if err != nil {
		t.Fatalf("ShowAgentSession failed: %v", err)
	}
	if shown.OrcaSessionID != "demo-chat-main-dev" || len(shown.Places) != 1 {
		t.Fatalf("unexpected shown demo session: %+v", shown)
	}

	missing, err := demo.ShowAgentSession(ctx, "local", "missing-session")
	if err != nil {
		t.Fatalf("ShowAgentSession missing failed: %v", err)
	}
	if len(missing.Places) != 0 {
		t.Fatalf("missing demo session has places: %+v", missing)
	}
}
