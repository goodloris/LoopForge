package httpapi

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
)

// seedGitRun stores a failed run bound to a code repository. Such runs cannot
// be replayed in isolation (ValidateEvolutionReplay rejects them).
func (env *evoTestEnv) seedGitRun(t *testing.T, id, nodeError string, at time.Time) domain.Run {
	t.Helper()
	run := domain.Run{
		ID: id, WorkflowID: env.wf.ID, Status: "failed", Input: "改仓库 " + id,
		WorkflowSnapshot: env.wf,
		ExecutionContext: domain.TelemetryContext{ProjectID: "evo-p"},
		Repositories:     []domain.RepositoryContext{{RepositoryID: "repo-evo", Provider: "github", Name: "evo/repo", BaseBranch: "main"}},
		Nodes:            map[string]*domain.NodeRun{"code": {NodeID: "code", Status: "failed", Error: nodeError, FinishedAt: at}},
		CreatedAt:        at, UpdatedAt: at,
	}
	if err := env.store.PutRun(run); err != nil {
		t.Fatal(err)
	}
	return run
}

// One Git-bound sample used to veto the whole proposal before the improver
// ran. It must now be skipped while replayable samples still drive the job.
func TestEvolutionProposalSkipsNonReplayableSamples(t *testing.T) {
	env := newEvoTestEnv(t)
	gitRun := env.seedGitRun(t, "evo-src-git", "单元测试失败：缺少边界校验", time.Now().UTC())
	env.seedRun(t, "evo-src-plain", "failed", "failed", "单元测试失败：缺少边界校验")

	var calls atomic.Int32
	setEvoImproveForTest(func(context.Context, domain.EvoProposal, string, string, domain.User) (string, error) {
		calls.Add(1)
		return `{"title":"补充自测要求","rationale":"失败都缺少自测","content":"原始正文：请完成开发任务并自测。\n提交前必须运行单元测试。` + evoTestCandidateMark + `"}`, nil
	})
	t.Cleanup(func() { setEvoImproveForTest(nil) })

	created := requestJSONAuthed[domain.EvoProposal](t, env.router, env.user, http.MethodPost, "/api/evolution/proposals", map[string]any{"projectId": "evo-p", "assetKind": "agent", "assetId": env.agent.ID}, http.StatusAccepted)
	p := env.waitProposal(t, created.ID, domain.EvoProposalPending, domain.EvoProposalFailed)
	if strings.Contains(p.Error, "不可回放") {
		t.Fatalf("a non-replayable sample must be skipped, not fail the proposal: %q", p.Error)
	}
	if calls.Load() != 1 || p.CandidateContent == "" {
		t.Fatalf("improver should run once on the replayable sample, calls=%d candidate=%q", calls.Load(), p.CandidateContent)
	}
	if len(p.Replays) == 0 {
		t.Fatal("replayable sample should be replayed")
	}
	for _, r := range p.Replays {
		if r.SourceRunID == gitRun.ID {
			t.Fatalf("Git-bound run must not be replayed: %+v", r)
		}
	}
	if p.ExpectedReplays != len(p.Replays) {
		t.Fatalf("expected replays must count only kept samples: expected=%d replays=%d", p.ExpectedReplays, len(p.Replays))
	}
}

func TestEvolutionProposalWithOnlyNonReplayableSamplesExplainsWhy(t *testing.T) {
	env := newEvoTestEnv(t)
	env.seedGitRun(t, "evo-src-git-1", "编译失败", time.Now().UTC())
	env.seedGitRun(t, "evo-src-git-2", "单元测试失败", time.Now().UTC())

	var calls atomic.Int32
	setEvoImproveForTest(func(context.Context, domain.EvoProposal, string, string, domain.User) (string, error) {
		calls.Add(1)
		return "", context.Canceled
	})
	t.Cleanup(func() { setEvoImproveForTest(nil) })

	created := requestJSONAuthed[domain.EvoProposal](t, env.router, env.user, http.MethodPost, "/api/evolution/proposals", map[string]any{"projectId": "evo-p", "assetKind": "agent", "assetId": env.agent.ID}, http.StatusAccepted)
	p := env.waitProposal(t, created.ID, domain.EvoProposalFailed)
	if !strings.Contains(p.Error, "没有可回放的样本") || !strings.Contains(p.Error, "Git / MR") {
		t.Fatalf("failure must say no sample is replayable and why, got %q", p.Error)
	}
	if calls.Load() != 0 {
		t.Fatalf("improver must not be called without a replayable sample, calls=%d", calls.Load())
	}
}

// An SOP whose runs all bind a repository can never validate a proposal; the
// auto-batch must not keep creating failed proposals for it, and the
// workbench must say why it is not triggering.
func TestSOPAutoBatchSkipsWhenNoRunIsReplayable(t *testing.T) {
	env := newEvoTestEnv(t)
	const projectID = "evo-p"
	now := time.Now().UTC()
	var sopRuns []domain.Run
	for i, id := range []string{"run-git-c", "run-git-b", "run-git-a"} {
		sopRuns = append(sopRuns, env.seedGitRun(t, id, "单元测试失败", now.Add(-time.Duration(i+1)*time.Hour)))
	}
	pol := env.store.EvoSOPPolicy(projectID, env.wf.ID)
	pol.Enabled = true
	pol.BatchSize = 2
	pol.UpdatedBy = env.user.ID
	if err := env.store.PutEvoSOPPolicy(pol); err != nil {
		t.Fatal(err)
	}
	setEvoImproveForTest(func(context.Context, domain.EvoProposal, string, string, domain.User) (string, error) {
		t.Error("improver must not run for an SOP without replayable runs")
		return "", context.Canceled
	})
	t.Cleanup(func() { setEvoImproveForTest(nil) })

	for _, offset := range []time.Duration{0, 15 * time.Minute, 30 * time.Minute, 45 * time.Minute} {
		env.h.checkSOPBatchAutoTriggerWithRuns(pol, sopRuns, now.Add(offset))
	}
	if props := env.store.EvoProposals(projectID, 20); len(props) != 0 {
		t.Fatalf("no proposal may be created for an SOP without replayable runs, got %d", len(props))
	}
	reason := env.h.diagnoseSOPAutoBlockReason(projectID, env.wf, pol, domain.EvoBudgetStatus{}, sopRuns, nil, now)
	if !strings.Contains(reason, "不可回放") || !strings.Contains(reason, "近 3 次运行") {
		t.Fatalf("auto block reason must explain the replay gap, got %q", reason)
	}

	// One replayable run reopens the SOP.
	plain := env.seedRun(t, "run-plain", "failed", "failed", "单元测试失败")
	if reason := env.h.sopReplayBlockReason(append([]domain.Run{plain}, sopRuns...)); reason != "" {
		t.Fatalf("a replayable run must clear the block, got %q", reason)
	}
}

func TestSOPFailedRetryCooldownBacksOffOnPreGenerationFailures(t *testing.T) {
	base := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	failed := func(n int) []domain.EvoProposal {
		out := make([]domain.EvoProposal, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, domain.EvoProposal{ID: "evp-f", Status: domain.EvoProposalFailed, UpdatedAt: base.Add(time.Duration(i) * time.Minute)})
		}
		return out
	}
	cases := []struct {
		name string
		in   []domain.EvoProposal
		want time.Duration
	}{
		{"none", nil, 10 * time.Minute},
		{"one", failed(1), 10 * time.Minute},
		{"two", failed(2), 20 * time.Minute},
		{"three", failed(3), 40 * time.Minute},
		{"capped", failed(824), 24 * time.Hour},
	}
	for _, tc := range cases {
		if got := sopFailedRetryCooldown(tc.in); got != tc.want {
			t.Errorf("%s: cooldown=%s want %s", tc.name, got, tc.want)
		}
	}

	// A newer proposal that produced a candidate ends the streak, even if its
	// replay later failed: that failure is counted by the no-gain backoff.
	withCandidate := append(failed(3), domain.EvoProposal{ID: "evp-c", Status: domain.EvoProposalFailed, CandidateContent: "x", UpdatedAt: base.Add(time.Hour)})
	if got := sopFailedRetryCooldown(withCandidate); got != 10*time.Minute {
		t.Errorf("candidate failure should reset the streak, got %s", got)
	}
	released := append(failed(3), domain.EvoProposal{ID: "evp-r", Status: domain.EvoProposalReleased, UpdatedAt: base.Add(time.Hour)})
	if got := sopFailedRetryCooldown(released); got != 10*time.Minute {
		t.Errorf("a newer non-failed proposal should reset the streak, got %s", got)
	}
}
