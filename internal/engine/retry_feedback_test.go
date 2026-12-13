package engine

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

const upstreamFix = "验证门要求：修复 pagination 从 0 开始的问题，并补测试"

func retryFeedbackRun(t *testing.T, id string, maxAttempts int) (*Engine, *repo.Store, domain.WorkflowNode) {
	t.Helper()
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	node := domain.WorkflowNode{ID: "implement", Name: "implement", Type: "agent", AgentID: "dev", MaxAttempts: maxAttempts}
	wf := domain.WorkflowDefinition{ID: id + "-wf", Name: "wf", Nodes: []domain.WorkflowNode{node}}
	r := domain.Run{ID: id, WorkflowID: wf.ID, WorkflowSnapshot: wf, Status: "running", Nodes: map[string]*domain.NodeRun{
		"implement": {NodeID: "implement", Status: "running", Attempt: 1, Feedback: upstreamFix},
	}}
	if err := s.PutRun(r); err != nil {
		t.Fatal(err)
	}
	e := New(s, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces")))
	e.mu.Lock()
	e.executeRuns = false
	e.mu.Unlock()
	return e, s, node
}

func startAttempt(e *Engine, runID string, attempt int) {
	e.updateRun(runID, func(r *domain.Run) {
		nr := r.Nodes["implement"]
		nr.Status, nr.Attempt = "running", attempt
	})
}

func TestAutomaticRetryKeepsUpstreamFeedback(t *testing.T) {
	t.Parallel()
	e, s, node := retryFeedbackRun(t, "retry-keeps-feedback", 3)
	e.nodeFailedAt("retry-keeps-feedback", node, 1, 0, errors.New("exit status 1"), false)
	got, _ := s.RunState("retry-keeps-feedback")
	nr := got.Nodes["implement"]
	if nr.Status != "pending" {
		t.Fatalf("node=%+v, want an automatic retry", nr)
	}
	if !strings.Contains(nr.Feedback, upstreamFix) || !strings.Contains(nr.Feedback, "exit status 1") {
		t.Fatalf("retry feedback=%q, want the upstream fix plus the failure", nr.Feedback)
	}
	startAttempt(e, "retry-keeps-feedback", 2)
	e.nodeFailedAt("retry-keeps-feedback", node, 2, 0, errors.New("exit status 2"), false)
	got, _ = s.RunState("retry-keeps-feedback")
	nr = got.Nodes["implement"]
	if strings.Count(nr.Feedback, upstreamFix) != 1 || !strings.Contains(nr.Feedback, "exit status 2") || strings.Contains(nr.Feedback, "exit status 1") {
		t.Fatalf("second retry feedback=%q, want the upstream fix once and only the latest failure", nr.Feedback)
	}
}

func TestManualRetryWithoutReasonKeepsUpstreamFeedback(t *testing.T) {
	t.Parallel()
	e, s, node := retryFeedbackRun(t, "manual-retry-keeps-feedback", 2)
	e.nodeFailedAt("manual-retry-keeps-feedback", node, 1, 0, errors.New("exit status 1"), false)
	startAttempt(e, "manual-retry-keeps-feedback", 2)
	e.nodeFailedAt("manual-retry-keeps-feedback", node, 2, 0, errors.New("exit status 1"), false)
	e.finish("manual-retry-keeps-feedback", "failed", "流水线执行失败")
	got, _ := s.RunState("manual-retry-keeps-feedback")
	if got.Status != "failed" || got.Nodes["implement"].Status != "failed" {
		t.Fatalf("run=%s node=%+v", got.Status, got.Nodes["implement"])
	}
	if err := e.Retry("manual-retry-keeps-feedback", "implement", "", ""); err != nil {
		t.Fatal(err)
	}
	got, _ = s.RunState("manual-retry-keeps-feedback")
	nr := got.Nodes["implement"]
	if nr.Status != "pending" || strings.Count(nr.Feedback, upstreamFix) != 1 || !strings.Contains(nr.Feedback, "exit status 1") {
		t.Fatalf("manual retry feedback=%q status=%s, want the upstream fix plus the failure", nr.Feedback, nr.Status)
	}

	// A new reason is a new instruction and replaces the old feedback.
	startAttempt(e, "manual-retry-keeps-feedback", 3)
	e.nodeFailedAt("manual-retry-keeps-feedback", node, 3, 0, errors.New("exit status 1"), false)
	e.finish("manual-retry-keeps-feedback", "failed", "流水线执行失败")
	if err := e.Retry("manual-retry-keeps-feedback", "implement", "改用新的方案", ""); err != nil {
		t.Fatal(err)
	}
	got, _ = s.RunState("manual-retry-keeps-feedback")
	if fb := got.Nodes["implement"].Feedback; !strings.Contains(fb, "改用新的方案") || strings.Contains(fb, upstreamFix) {
		t.Fatalf("retry with a reason feedback=%q", fb)
	}
}
