package engine

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

// Not parallel: it swaps the package-level workspace preparer.
func TestPrepareWorkspaceInterruptLikeErrorConvergesToFailed(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var calls atomic.Int32
	previous := prepareConversationWorkspace
	prepareConversationWorkspace = func(*Engine, context.Context, domain.Run) error {
		calls.Add(1)
		// Looks like a Docker teardown, but the run context is still live.
		return errors.New("Error response from daemon: No such container: conversation-ws")
	}
	defer func() { prepareConversationWorkspace = previous }()

	wf := domain.WorkflowDefinition{ID: "prepare-fails", Name: "prepare", Nodes: []domain.WorkflowNode{{
		ID: "node", Name: "node", Type: "command", Command: "true", MaxAttempts: 2,
	}}}
	owner := domain.Run{ID: "conversation-ws", Kind: domain.RunKindWorkspace, Status: "running", ExecutionContext: domain.TelemetryContext{ProjectID: "platform"}}
	if err := s.PutRun(owner); err != nil {
		t.Fatal(err)
	}
	r := domain.Run{
		ID: "prepare-fails-run", WorkflowID: wf.ID, WorkflowSnapshot: wf, Status: "running",
		ExecutionContext: domain.TelemetryContext{ProjectID: "platform", ExecutionPinned: true, WorkspaceRunID: owner.ID},
		Nodes:            map[string]*domain.NodeRun{"node": {NodeID: "node", Status: "pending"}},
	}
	if err := s.PutRun(r); err != nil {
		t.Fatal(err)
	}
	e := New(s, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces")))
	if _, err := e.acquireLease(r); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.execute(ctx, r.ID)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		cancel()
		<-done
		got, _ := s.Run(r.ID)
		t.Fatalf("scheduler kept requeueing: prepare calls=%d events=%d node=%+v", calls.Load(), len(got.Events), got.Nodes["node"])
	}
	got, _ := s.Run(r.ID)
	if got.Status != "failed" || got.Nodes["node"].Status != "failed" {
		t.Fatalf("run=%s node=%+v", got.Status, got.Nodes["node"])
	}
	if !strings.Contains(got.Nodes["node"].Error, "No such container") {
		t.Fatalf("node error lost the preparation failure: %q", got.Nodes["node"].Error)
	}
	// A failed preparation is not cached: each attempt prepares again.
	if n := calls.Load(); n != 2 {
		t.Fatalf("prepare calls=%d, want one per attempt (2)", n)
	}
	interrupted := 0
	for _, ev := range got.Events {
		if ev.Type == "node.interrupted" {
			interrupted++
		}
	}
	if interrupted != 0 {
		t.Fatalf("preparation failure was treated as an interrupt %d times", interrupted)
	}
}

func TestOnceUntilSuccessRetriesFailures(t *testing.T) {
	calls := 0
	prepare := onceUntilSuccess(func() error {
		calls++
		if calls < 3 {
			return errors.New("not yet")
		}
		return nil
	})
	for i := 0; i < 2; i++ {
		if err := prepare(); err == nil {
			t.Fatalf("call %d succeeded early", i+1)
		}
	}
	for i := 0; i < 3; i++ {
		if err := prepare(); err != nil {
			t.Fatalf("call after success: %v", err)
		}
	}
	if calls != 3 {
		t.Fatalf("calls=%d, want 3 (success is cached)", calls)
	}
}

// Not parallel: it shortens the package-level backoff.
func TestRequeueInterruptedNodeFailsAfterConsecutiveLimit(t *testing.T) {
	previous := interruptRequeueBaseBackoff
	interruptRequeueBaseBackoff = time.Millisecond
	defer func() { interruptRequeueBaseBackoff = previous }()
	s, _ := repo.OpenTest()
	defer s.Close()
	e := leaseEngine(t, s, "owner")
	// Nothing renews the lease here, and six requeues against a real database
	// can outlast leaseEngine's 100ms TTL; an expired lease makes updateRun
	// skip the write. Lease expiry is not under test.
	e.ConfigureExecution("owner", "owner-host", time.Minute, true)
	r := leaseRun(t, s, "run-interrupt-limit", "running", "running")
	r.Nodes["node"].Attempt = 1
	if err := s.PutRun(r); err != nil {
		t.Fatal(err)
	}
	owned, err := e.acquireLease(r)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= maxConsecutiveNodeInterrupts+1; i++ {
		// Every resume restarts the same attempt.
		e.updateRun(r.ID, func(current *domain.Run) { current.Nodes["node"].Status = "running" })
		e.requeueInterruptedNode(context.Background(), r.ID, "node", 1, owned.Generation, errors.New("Error response from daemon: No such exec instance: abc"))
		got, _ := s.RunState(r.ID)
		nr := got.Nodes["node"]
		if i <= maxConsecutiveNodeInterrupts {
			if nr.Status != "pending" {
				t.Fatalf("interrupt %d: node=%+v, want pending", i, nr)
			}
			continue
		}
		if nr.Status != "failed" || !strings.Contains(nr.Error, "连续中断") {
			t.Fatalf("interrupt %d: node=%+v, want failed after consecutive interrupts", i, nr)
		}
	}
}

func TestInterruptRequeueBackoffGrows(t *testing.T) {
	if d := interruptRequeueBackoff(1); d != 0 {
		t.Fatalf("first interrupt backoff=%s, want immediate resume", d)
	}
	prev := time.Duration(0)
	for n := 2; n <= maxConsecutiveNodeInterrupts; n++ {
		d := interruptRequeueBackoff(n)
		if d <= prev || d > interruptRequeueMaxBackoff {
			t.Fatalf("backoff(%d)=%s after %s", n, d, prev)
		}
		prev = d
	}
}

func TestRequeueInterruptedNodeRecordsRedactedError(t *testing.T) {
	t.Parallel()
	s, _ := repo.OpenTest()
	defer s.Close()
	e := leaseEngine(t, s, "owner")
	// Nothing renews the lease; keep it from expiring before the requeue writes.
	e.ConfigureExecution("owner", "owner-host", time.Minute, true)
	r := leaseRun(t, s, "run-interrupt-cause", "running", "running")
	r.Nodes["node"].Attempt = 1
	if err := s.PutRun(r); err != nil {
		t.Fatal(err)
	}
	owned, err := e.acquireLease(r)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("Error response from daemon: No such container: ws-1 (fetch https://bot:hunter2secret@git.example.com/repo.git, Authorization: Bearer abcdefghijklmnopqrstuvwxyz) " + strings.Repeat("x", 2000))
	e.requeueInterruptedNode(context.Background(), r.ID, "node", 1, owned.Generation, cause)
	got, _ := s.Run(r.ID)
	var msg string
	for _, ev := range got.Events {
		if ev.Type == "node.interrupted" {
			msg = ev.Message
		}
	}
	if !strings.Contains(msg, "No such container: ws-1") {
		t.Fatalf("interrupt event lost the cause: %q", msg)
	}
	for _, secret := range []string{"hunter2secret", "abcdefghijklmnopqrstuvwxyz"} {
		if strings.Contains(msg, secret) {
			t.Fatalf("interrupt event leaked %q: %q", secret, msg)
		}
	}
	if n := len([]rune(msg)); n > interruptErrorSummaryRunes+64 {
		t.Fatalf("interrupt event is %d runes, want it truncated", n)
	}
}
