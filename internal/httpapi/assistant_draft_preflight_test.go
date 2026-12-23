package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/runtime"
)

// A runs_pass draft for a failed Agent node never reaches the user: the
// model gets the engine's reason in the same turn and can submit runs_retry
// instead (#124).
func TestRunsPassDraftOnAgentNodeIsRefusedBeforeConfirmation(t *testing.T) {
	h, user := workbenchFixture(t)
	h.deps.engine = engine.New(h.repo, runtime.NewManager(t.TempDir()))
	now := time.Now().UTC()
	run := domain.Run{ID: "run-agent-failed", WorkflowID: "wf", Status: "failed", CreatedAt: now, UpdatedAt: now,
		ExecutionContext: domain.TelemetryContext{ProjectID: "workbench"},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf", Nodes: []domain.WorkflowNode{{ID: "test", Name: "Run tests", Type: "agent"}}},
		Nodes:            map[string]*domain.NodeRun{"test": {NodeID: "test", Status: "failed"}}}
	if err := h.repo.PutRun(run); err != nil {
		t.Fatal(err)
	}
	gateway := &agentToolGateway{deps: h.deps}
	session := &AgentToolSession{Mode: AgentToolAssistant, ProjectID: "workbench", User: user, UserID: user.ID, Final: make(chan AgentTerminalResult, 1), CancelModel: func() {}}
	result, err := gateway.callTerminal(session, submitAssistantReplyTool, json.RawMessage(`{"message":"放行运行测试","drafts":[{"tool":"runs_pass","path":{"id":"run-agent-failed"},"body":{"nodeId":"test"}}]}`))
	text := mcpToolResultText(result)
	if err != nil || result["isError"] != true || session.finished() || !strings.Contains(text, "only a failed script node can be passed") || !strings.Contains(text, "runs_retry") {
		t.Fatalf("runs_pass on an agent node was not refused in the turn: result=%s err=%v", text, err)
	}
	result, err = gateway.callTerminal(session, submitAssistantReplyTool, json.RawMessage(`{"message":"重试运行测试","drafts":[{"tool":"runs_retry","path":{"id":"run-agent-failed"},"body":{"nodeId":"test","reason":"接受部分验证"}}]}`))
	if err != nil || result["isError"] == true || !session.finished() {
		t.Fatalf("runs_retry draft was refused: %s %v", mcpToolResultText(result), err)
	}
}
