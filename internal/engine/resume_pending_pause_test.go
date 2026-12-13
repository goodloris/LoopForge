package engine

import (
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
)

// A pause that lands while the next node is still pending parks no node at
// waiting_approval. Resuming must still clear the pause and reschedule.
func TestResumePausedWhileNodePendingRestartsRun(t *testing.T) {
	t.Parallel()
	s, _ := repo.OpenTest()
	defer s.Close()
	wf := domain.WorkflowDefinition{ID: "pause-pending", Name: "pause pending", SandboxProfileID: "test-native", Nodes: []domain.WorkflowNode{{
		ID: "node", Name: "node", Type: "command", Command: "true", MaxAttempts: 1,
	}}}
	now := time.Now().UTC()
	r := domain.Run{
		ID: "pause-pending-run", WorkflowID: wf.ID, WorkflowSnapshot: wf, Status: "running",
		Nodes:     map[string]*domain.NodeRun{"node": {NodeID: "node", Status: "pending"}},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.PutRun(r); err != nil {
		t.Fatal(err)
	}
	e := leaseEngine(t, s, "owner")
	if err := e.Pause(r.ID); err != nil {
		t.Fatal(err)
	}
	paused := waitRun(t, s, r.ID, 2*time.Second, func(got domain.Run) bool {
		return got.Status == "waiting" && got.PauseRequested
	})
	if paused.Nodes["node"].Status != "pending" {
		t.Fatalf("node=%+v, want still pending", paused.Nodes["node"])
	}
	if err := e.ResumePaused(r.ID, ""); err != nil {
		t.Fatal(err)
	}
	got, _ := s.RunState(r.ID)
	if got.Status == "waiting" || got.PauseRequested {
		t.Fatalf("resume did not stick: status=%s pauseRequested=%v", got.Status, got.PauseRequested)
	}
	done := waitRun(t, s, r.ID, 10*time.Second, func(got domain.Run) bool {
		return domain.TerminalRunStatus(got.Status)
	})
	if done.Status != "succeeded" || done.Nodes["node"].Status != "succeeded" {
		t.Fatalf("resumed run was not rescheduled: status=%s node=%+v", done.Status, done.Nodes["node"])
	}
}
