package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow/internal/domain"
)

type fakeRunnerPool struct {
	srv          *httptest.Server
	mu           sync.Mutex
	releases     []map[string]any
	renewStop    bool
	chosenModel  string
	startDelaySs float64
}

func newFakeRunnerPool(t *testing.T, resumeOK bool) *fakeRunnerPool {
	t.Helper()
	fp := &fakeRunnerPool{}
	fp.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/keys/lease":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"lease_id": "RL-1", "key_id": "RK-1", "key": "ksk_runner_pool_key_123",
				"expires_in_secs": 60, "renew_secs": 1, "resume_ok": resumeOK,
				"model": fp.chosenModel, "start_delay_secs": fp.startDelaySs,
			})
		case "/api/v1/keys/leases/RL-1/renew":
			if fp.renewStop {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "lease_expired"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "ok", "expires_in_secs": 60})
		case "/api/v1/keys/leases/RL-1/release":
			m := map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&m)
			fp.releases = append(fp.releases, m)
			_ = json.NewEncoder(w).Encode(map[string]any{"released": true})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fp.srv.Close)
	return fp
}

func (fp *fakeRunnerPool) snapshot() []map[string]any {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	out := make([]map[string]any, len(fp.releases))
	copy(out, fp.releases)
	return out
}

func setupPoolEnv(t *testing.T, srvURL, fallback string) {
	t.Helper()
	tokFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokFile, []byte("runner-pool-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOOPOOL_KEYPOOL", "1")
	t.Setenv("LOOPOOL_KEYPOOL_URL", srvURL)
	t.Setenv("LOOPOOL_KEYPOOL_TOKEN_FILE", tokFile)
	t.Setenv("LOOPOOL_KEYPOOL_FALLBACK", fallback)
	t.Setenv("LOOPOOL_KEYPOOL_ACQUIRE_WAIT_SECS", "0")
}

func TestRunnerKiroLeaseSuccessLifecycleAndIsolation(t *testing.T) {
	fp := newFakeRunnerPool(t, false)
	setupPoolEnv(t, fp.srv.URL, "wait")

	l := startRunnerKiroLease(context.Background(), "kiro", "claude-haiku-5.5", "run-1", "node-1")
	if !l.useKey || l.errMsg != "" || !l.resumeCleared {
		t.Fatalf("expected active lease with resumeCleared: %+v", l)
	}
	if l.apiKey() != "ksk_runner_pool_key_123" {
		t.Fatalf("apiKey=%q", l.apiKey())
	}
	other := startRunnerKiroLease(context.Background(), "codebuddy", "", "run-1", "node-2")
	if other.useKey {
		t.Fatal("non-kiro provider must not lease")
	}

	r := l.processResult(execResult{status: domain.RunnerTaskSuccess, result: "ok", turnCredits: 2.5, hasTurnCredits: true})
	if r.status != domain.RunnerTaskSuccess {
		t.Fatalf("status=%s", r.status)
	}
	l.cleanup()
	l.cleanup() // must be idempotent
	rel := fp.snapshot()
	if len(rel) != 1 {
		t.Fatalf("release count=%d, want 1", len(rel))
	}
	if rel[0]["reason"] != "done" || rel[0]["trusted"] != true {
		t.Fatalf("release=%v", rel[0])
	}
}

func TestRunnerKiroLeaseChosenModelAndOverride(t *testing.T) {
	fp := newFakeRunnerPool(t, true)
	fp.chosenModel = "claude-haiku-5.5"
	setupPoolEnv(t, fp.srv.URL, "wait")
	l := startRunnerKiroLease(context.Background(), "kiro", "claude-sonnet-5.5", "run-m", "node-1")
	if !l.useKey || l.chosenModel() != "claude-haiku-5.5" {
		t.Fatalf("expected chosen model from pool, got useKey=%v model=%q", l.useKey, l.chosenModel())
	}
	inv := &domain.RunnerInvocation{Agent: domain.AgentDefinition{Model: "claude-sonnet-5.5"}, Executor: domain.ExecutorDefinition{Model: "claude-sonnet-5.5"}}
	exec := domain.ExecutorDefinition{Model: "claude-sonnet-5.5"}
	applyKiroLeaseModel(inv, &exec, l)
	if inv.Agent.Model != "claude-haiku-5.5" || inv.Executor.Model != "claude-haiku-5.5" || exec.Model != "claude-haiku-5.5" {
		t.Fatalf("model not overridden: agent=%q inv.executor=%q executor=%q", inv.Agent.Model, inv.Executor.Model, exec.Model)
	}
	// No chosen model or non-key lease must leave the model untouched.
	l2 := &runnerKiroLease{useKey: true}
	applyKiroLeaseModel(inv, &exec, l2)
	if inv.Agent.Model != "claude-haiku-5.5" {
		t.Fatalf("empty chosen model must not reset model: %q", inv.Agent.Model)
	}
	l.cleanup()
}

func TestRunnerKiroLeaseLostRewritesCanceledToFailed(t *testing.T) {
	fp := newFakeRunnerPool(t, true)
	setupPoolEnv(t, fp.srv.URL, "wait")
	l := startRunnerKiroLease(context.Background(), "kiro", "", "run-lost", "node-1")
	if !l.useKey {
		t.Fatalf("expected active lease, err=%s", l.errMsg)
	}
	if l.resumeCleared {
		t.Fatal("resume_ok=true should not clear resume id")
	}
	fp.mu.Lock()
	fp.renewStop = true
	fp.mu.Unlock()
	// renew_secs=1 and keepalive tick=1s: wait for renewal 409 to mark lost.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && l.session.LostReason() == "" {
		time.Sleep(30 * time.Millisecond)
	}
	if l.session.LostReason() == "" {
		t.Fatal("lease should have been marked lost after 409 renew")
	}
	r := l.processResult(execResult{status: domain.RunnerTaskCanceled, errMsg: "runner stopped"})
	l.cleanup()
	if r.status != domain.RunnerTaskFailed || !strings.Contains(r.errMsg, "key pool lease lost") {
		t.Fatalf("expected Failed with lease-lost reason, got %+v", r)
	}
	rel := fp.snapshot()
	if len(rel) != 1 || rel[0]["reason"] != "lease_lost" || rel[0]["trusted"] != false {
		t.Fatalf("release on lost=%v", rel)
	}
}
