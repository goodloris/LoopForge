package httpapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"
)

// A scheduled turn whose model never listed the platform tools still
// completes as before, but its diagnostics say why "nothing to do" is suspect.
func TestScheduledTurnWithoutPlatformToolsIsFlagged(t *testing.T) {
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.PutUser(domain.User{LoginName: "task-no-tools", CodeBuddyAPIKey: "task-secret"}); err != nil {
		t.Fatal(err)
	}
	user, ok := st.UserByLoginName("task-no-tools")
	if !ok {
		t.Fatal("user")
	}
	joinScheduledProject(t, st, "platform", user.ID)
	api := New(st, engine.New(st, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "", "")
	h := &assistantHandlers{deps: &deps{repo: st}, api: api, generate: func(context.Context, string, domain.User) (string, error) {
		return "本次无需动作", nil
	}}
	task := assistantTask{Name: "巡检", Prompt: "检查待办", IntervalSec: 60, Enabled: true, ProjectID: "platform"}
	if err := h.executeAssistantTask(context.Background(), user, &task); err != nil {
		t.Fatal(err)
	}
	if task.LastStatus != "ok" {
		t.Fatalf("scheduling outcome changed: %+v", task)
	}
	g, ok := h.readGeneration(user.ID, task.SessionID)
	if !ok || g.Status != "completed" {
		t.Fatalf("generation=%+v ok=%v", g, ok)
	}
	report, ok := st.AssistantDiagnostics(user.ID, task.SessionID, g.ID)
	if !ok {
		t.Fatal("missing diagnostics")
	}
	raw, _ := json.MarshalIndent(report, "", "  ")
	if report.Source != domain.AssistantSourceScheduled || report.Assessment == nil || report.Assessment.Outcome != "completed_with_warning" || !strings.Contains(report.Assessment.Summary, "tools/list") {
		t.Fatalf("scheduled turn without platform tools not flagged: %s", raw)
	}
}

func TestAgentToolListRecordsMissingPlatformTools(t *testing.T) {
	resetAgentToolSessionsForTest()
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	user, _ := st.UserByLoginName("demo-owner")
	diagnostics := newAssistantDiagnosticsCollector(domain.AssistantGeneration{ID: "gen-tools", SessionID: "chat", StartedAt: time.Now().UTC(), Status: "running"})
	ctx := context.WithValue(context.Background(), assistantDiagnosticsKey{}, diagnostics)
	for _, tc := range []struct {
		name         string
		terminalOnly bool
		missing      bool
	}{
		{name: "platform tools listed", terminalOnly: false, missing: false},
		{name: "terminal tools only", terminalOnly: true, missing: true},
	} {
		session := &AgentToolSession{UserID: user.ID, ProjectID: "platform", Mode: AgentToolAssistant, ExpiresAt: time.Now().Add(time.Minute), User: user, ctx: ctx, Final: make(chan AgentTerminalResult, 1), terminalOnly: tc.terminalOnly}
		if err := agentToolSessions.create(session); err != nil {
			t.Fatal(err)
		}
		before := len(diagnostics.snapshot(domain.AssistantGeneration{Status: "running"}).Timeline)
		gateway := &agentToolGateway{deps: &deps{repo: st}}
		resp := gateway.handleRPC(withAgentToolToken(ctx, session.Token), session, agentToolRPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "tools/list"})
		if resp == nil || resp.Error != nil {
			t.Fatalf("%s: tools/list=%+v", tc.name, resp)
		}
		got := false
		for _, e := range diagnostics.snapshot(domain.AssistantGeneration{Status: "running"}).Timeline[before:] {
			if e.Kind == domain.DiagnosticPlatformToolsMissing {
				got = true
			}
		}
		if got != tc.missing {
			t.Fatalf("%s: missing-platform-tools event=%v, want %v", tc.name, got, tc.missing)
		}
	}
}
