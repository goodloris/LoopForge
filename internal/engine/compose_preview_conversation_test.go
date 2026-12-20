package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/gitwork"
	"agentflow/internal/repo"
)

func waitPreviewStatus(t *testing.T, e *Engine, id, status string) domain.PreviewEnvironment {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		env, _ := e.repo.PreviewEnvironment(id)
		if env.Status == status {
			return env
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s status = %s, want %s", id, env.Status, status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// cloneAt clones bare at branch into a fresh workspace root, as an agent
// does in a conversation workspace, and returns the root.
func cloneAt(t *testing.T, bare, branch string) string {
	t.Helper()
	root := t.TempDir()
	if out, err := exec.Command("git", "clone", "-q", "-b", branch, bare, filepath.Join(root, "app")).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, out)
	}
	return root
}

func TestConversationComposePreview(t *testing.T) {
	e, st := cvEEngine(t)
	cfg := previewTestConfig()
	e.SetComposePreview(cfg)
	if err := st.PutRunner(domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}); err != nil {
		t.Fatal(err)
	}
	bare, withSHA, _ := previewTestRepo(t)
	gate := make(chan struct{})
	fail := false
	fake := startFakePreviewRunner(t, e, func(task domain.RunnerTask) (string, string, string) {
		<-gate
		if fail {
			// Container logs can echo the injected password.
			return domain.RunnerTaskFailed, "", "compose up: boom PREVIEW_ADMIN_PASSWORD=" + task.Preview.Env["PREVIEW_ADMIN_PASSWORD"]
		}
		raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvReady, SHA: task.Preview.SHA})
		return domain.RunnerTaskSuccess, string(raw), ""
	})
	run := domain.Run{ID: "ws-conv", Kind: domain.RunKindWorkspace, Status: "waiting", Nodes: map[string]*domain.NodeRun{},
		ExecutionContext: domain.TelemetryContext{ProjectID: "proj", ResponsibleUserID: 1}}
	if err := st.PutRun(run); err != nil {
		t.Fatal(err)
	}
	root := cloneAt(t, bare, "with")
	repos := []domain.RepositoryContext{{RepositoryID: "repo-a", Name: "repo-a", CloneURL: bare, BaseBranch: "main", DefaultBranch: "main"}}
	request := func(issueID string) ConversationPreviewRequest {
		return ConversationPreviewRequest{ConversationID: "conv-1", ProjectID: "proj", IssueID: issueID, WorkspaceRunID: run.ID, RequesterID: 1, Repositories: repos,
			Checkouts: func(ctx context.Context, _ domain.Run) ([]gitwork.Checkout, error) {
				return gitwork.Checkouts(ctx, root), nil
			}}
	}
	ctx := context.Background()

	// Unbound conversation: keyed by the conversation, deploys the pushed
	// branch whose tip is the local head, in the background.
	res, err := e.StartConversationPreview(ctx, request(""))
	envID := domain.PreviewEnvID("conv-1", "repo-a")
	if err != nil || len(res.Items) != 1 || res.Items[0].ID != envID || res.Items[0].Status != domain.PreviewEnvDeploying || res.Items[0].ConversationID != "conv-1" || res.Items[0].Branch != "with" {
		t.Fatalf("start = %+v %v", res, err)
	}
	// The same conversation publishing again while it deploys is refused.
	if _, err := e.StartConversationPreview(ctx, request("")); !errors.As(err, new(PreviewEnvBusyError)) || !strings.Contains(err.Error(), "正在部署") {
		t.Fatalf("concurrent start err = %v", err)
	}
	gate <- struct{}{}
	env := waitPreviewStatus(t, e, envID, domain.PreviewEnvReady)
	if env.SHA != withSHA || env.AdminPassword == "" || env.LastRunID != run.ID {
		t.Fatalf("ready env = %+v", env)
	}
	tasks := fake.dispatched()
	if len(tasks) != 1 || tasks[0].Preview.Ref != "with" || tasks[0].Preview.SHA != withSHA || tasks[0].Invocation.GitHTTPUserID != 1 {
		t.Fatalf("tasks = %+v", tasks)
	}

	// A failed deploy is recorded on the environment.
	fail = true
	if _, err := e.StartConversationPreview(ctx, request("")); err != nil {
		t.Fatal(err)
	}
	gate <- struct{}{}
	if failed := waitPreviewStatus(t, e, envID, domain.PreviewEnvFailed); !strings.Contains(failed.LastError, "boom PREVIEW_ADMIN_PASSWORD=***") || strings.Contains(failed.LastError, env.AdminPassword) || failed.AdminPassword != env.AdminPassword {
		t.Fatalf("failed env = %+v", failed)
	}
	fail = false

	// Linked to a requirement later (Main Bot registering a PR): the
	// conversation workspace keeps its own environment and URL.
	res, err = e.StartConversationPreview(ctx, request("issue-1"))
	if err != nil || len(res.Items) != 1 || res.Items[0].ID != envID || res.Items[0].IssueID != "" || res.Items[0].URL != cfg.URL(envID) {
		t.Fatalf("bound start = %+v %v", res, err)
	}
	gate <- struct{}{}
	waitPreviewStatus(t, e, envID, domain.PreviewEnvReady)
	if _, ok := st.PreviewEnvironment(domain.PreviewEnvID("issue-1", "repo-a")); ok {
		t.Fatal("linking a requirement created a second environment")
	}

	// No compose file in the pushed commit: nothing is claimed.
	root = cloneAt(t, bare, "without")
	before := len(fake.dispatched())
	if _, err := e.StartConversationPreview(ctx, request("")); err == nil || errors.As(err, new(PreviewEnvBusyError)) || !strings.Contains(err.Error(), domain.PreviewDefaultComposeFile) {
		t.Fatalf("no compose err = %v", err)
	}
	// A local commit that was not pushed matches no remote branch.
	root = cloneAt(t, bare, "with")
	dir := filepath.Join(root, "app")
	testGit(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "--allow-empty", "-m", "local")
	if _, err := e.StartConversationPreview(ctx, request("")); err == nil || !strings.Contains(err.Error(), "当前分支 with 的最新提交还没推送") {
		t.Fatalf("unpushed err = %v", err)
	}
	if n := len(fake.dispatched()); n != before {
		t.Fatalf("refused deploys dispatched %d tasks", n-before)
	}

	// No run-level view of the conversation workspace carries a password.
	e.flushAllObservations()
	telemetry, err := st.QueryRunTelemetry(run.ID, "", "", 0, 0, false, false, 1000)
	if err != nil || len(telemetry.Events) == 0 {
		t.Fatalf("telemetry = %+v %v", telemetry, err)
	}
	raw, _ := json.Marshal(telemetry)
	for _, env := range st.PreviewEnvironmentsByConversation("conv-1", "issue-1") {
		if strings.Contains(string(raw), env.AdminPassword) {
			t.Fatal("conversation telemetry exposes the admin password")
		}
	}
}

func TestConversationComposePreviewRefusals(t *testing.T) {
	e, st := cvEEngine(t)
	if _, err := e.StartConversationPreview(context.Background(), ConversationPreviewRequest{ConversationID: "c"}); err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Fatalf("disabled err = %v", err)
	}
	cfg := previewTestConfig()
	e.SetComposePreview(cfg)
	if err := st.PutRunner(domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartConversationPreview(context.Background(), ConversationPreviewRequest{ConversationID: "c", WorkspaceRunID: "missing"}); err == nil || !strings.Contains(err.Error(), "工作区") {
		t.Fatalf("missing workspace err = %v", err)
	}
	// A borrowed SOP that is still running deploys through its own node.
	sop := domain.Run{ID: "sop-running", Status: "running", Nodes: map[string]*domain.NodeRun{},
		Repositories: []domain.RepositoryContext{{RepositoryID: "r", Name: "r", CloneURL: "https://example.test/r.git", WorkBranch: "w"}}}
	if err := st.PutRun(sop); err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartConversationPreview(context.Background(), ConversationPreviewRequest{ConversationID: "c", WorkspaceRunID: sop.ID}); err == nil || !strings.Contains(err.Error(), "LOOP 正在执行") {
		t.Fatalf("running SOP err = %v", err)
	}
}

func TestConversationPreviewTeardown(t *testing.T) {
	e, st := cvEEngine(t)
	cfg := previewTestConfig()
	e.SetComposePreview(cfg)
	if err := st.PutRunner(domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}); err != nil {
		t.Fatal(err)
	}
	_ = startFakePreviewRunner(t, e, func(domain.RunnerTask) (string, string, string) {
		raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvDestroyed})
		return domain.RunnerTaskSuccess, string(raw), ""
	})
	for _, id := range []string{"live", "old", "archived", "deleted-now"} {
		if err := st.PutAssistantSession(1, domain.AssistantSession{ID: id, Title: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetAssistantSessionArchived(1, "archived", true); err != nil {
		t.Fatal(err)
	}
	if err := st.PutIssue(domain.Issue{ID: "open", ProjectID: "proj", Title: "open", Status: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := now.Add(-composePreviewConversationTTL - time.Hour)
	envs := map[string]domain.PreviewEnvironment{
		"pe-live":     {ConversationID: "live", Status: domain.PreviewEnvReady, DeployedAt: now},
		"pe-old":      {ConversationID: "old", Status: domain.PreviewEnvReady, DeployedAt: old},
		"pe-archived": {ConversationID: "archived", Status: domain.PreviewEnvReady, DeployedAt: now},
		"pe-gone":     {ConversationID: "gone", Status: domain.PreviewEnvFailed},
		// A requirement environment follows the requirement, not the conversation.
		"pe-issue": {ConversationID: "gone", IssueID: "open", Status: domain.PreviewEnvReady, DeployedAt: old},
		"pe-del":   {ConversationID: "deleted-now", Status: domain.PreviewEnvReady, DeployedAt: now},
	}
	for id, env := range envs {
		env.ID, env.RunnerID = id, cfg.RunnerID
		if err := repo.SeedPreviewEnvironment(st, env, ""); err != nil {
			t.Fatal(err)
		}
	}
	if started := e.SweepPreviewTeardowns(); started != 3 {
		t.Fatalf("sweep started %d", started)
	}
	for _, id := range []string{"pe-old", "pe-archived", "pe-gone"} {
		waitPreviewStatus(t, e, id, domain.PreviewEnvDestroyed)
	}
	for _, id := range []string{"pe-live", "pe-issue", "pe-del"} {
		if env, _ := st.PreviewEnvironment(id); env.Status != domain.PreviewEnvReady {
			t.Fatalf("%s = %s", id, env.Status)
		}
	}
	// Deleting a conversation tears its unbound environments down at once.
	if started := e.TeardownConversationPreviews("deleted-now"); started != 1 {
		t.Fatalf("delete teardown started %d", started)
	}
	waitPreviewStatus(t, e, "pe-del", domain.PreviewEnvDestroyed)
	if started := e.TeardownConversationPreviews("gone"); started != 0 {
		t.Fatalf("requirement environment torn down with its conversation")
	}
}

func TestConversationPreviewTeardownWithoutTTL(t *testing.T) {
	e, st := cvEEngine(t)
	cfg := previewTestConfig()
	e.SetComposePreview(cfg)
	e.SetComposePreviewConversationTTL(0)
	if err := st.PutRunner(domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}); err != nil {
		t.Fatal(err)
	}
	_ = startFakePreviewRunner(t, e, func(domain.RunnerTask) (string, string, string) {
		raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvDestroyed})
		return domain.RunnerTaskSuccess, string(raw), ""
	})
	for _, id := range []string{"old", "archived"} {
		if err := st.PutAssistantSession(1, domain.AssistantSession{ID: id, Title: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetAssistantSessionArchived(1, "archived", true); err != nil {
		t.Fatal(err)
	}
	if err := st.PutIssue(domain.Issue{ID: "done", ProjectID: "proj", Title: "done", Status: "done"}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-365 * 24 * time.Hour)
	envs := map[string]domain.PreviewEnvironment{
		// A year without a deploy: the live conversation keeps it.
		"pe-old": {ConversationID: "old", Status: domain.PreviewEnvReady, DeployedAt: old},
		// A finished requirement is kept while its conversation lives...
		"pe-issue-live": {ConversationID: "old", IssueID: "done", Status: domain.PreviewEnvReady, DeployedAt: old},
		// ...and follows the requirement once the conversation is archived.
		"pe-issue-archived": {ConversationID: "archived", IssueID: "done", Status: domain.PreviewEnvReady, DeployedAt: old},
		"pe-archived":       {ConversationID: "archived", Status: domain.PreviewEnvReady, DeployedAt: old},
	}
	for id, env := range envs {
		env.ID, env.RunnerID = id, cfg.RunnerID
		if err := repo.SeedPreviewEnvironment(st, env, ""); err != nil {
			t.Fatal(err)
		}
	}
	if started := e.SweepPreviewTeardowns(); started != 2 {
		t.Fatalf("sweep started %d", started)
	}
	for _, id := range []string{"pe-issue-archived", "pe-archived"} {
		waitPreviewStatus(t, e, id, domain.PreviewEnvDestroyed)
	}
	for _, id := range []string{"pe-old", "pe-issue-live"} {
		if env, _ := st.PreviewEnvironment(id); env.Status != domain.PreviewEnvReady {
			t.Fatalf("%s = %s", id, env.Status)
		}
	}
}

func TestLoadComposePreviewConversationTTL(t *testing.T) {
	for raw, want := range map[string]struct {
		ttl time.Duration
		ok  bool
	}{
		"":      {composePreviewConversationTTL, true},
		"0":     {0, true},
		"720h":  {720 * time.Hour, true},
		"0s":    {0, true},
		"-1h":   {composePreviewConversationTTL, false},
		"three": {composePreviewConversationTTL, false},
	} {
		t.Setenv("AGENTFLOW_COMPOSE_PREVIEW_CONVERSATION_TTL", raw)
		if ttl, ok := LoadComposePreviewConversationTTL(); ttl != want.ttl || ok != want.ok {
			t.Errorf("%q = %s %v, want %s %v", raw, ttl, ok, want.ttl, want.ok)
		}
	}
}

func TestPreviewRetentionOf(t *testing.T) {
	e, _ := cvEEngine(t)
	deployed := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	conv := domain.PreviewEnvironment{ConversationID: "c", DeployedAt: deployed}
	issue := domain.PreviewEnvironment{ConversationID: "c", IssueID: "i", DeployedAt: deployed}
	if got := e.PreviewRetentionOf(conv, true); got.Rule != PreviewRetentionConversationTTL || got.ExpiresAt == nil || !got.ExpiresAt.Equal(deployed.Add(composePreviewConversationTTL)) {
		t.Fatalf("default conversation = %+v", got)
	}
	if got := e.PreviewRetentionOf(issue, true); got.Rule != PreviewRetentionRequirement {
		t.Fatalf("default requirement = %+v", got)
	}
	deploying := conv
	deploying.Status = domain.PreviewEnvDeploying
	if got := e.PreviewRetentionOf(deploying, true); got.Rule != PreviewRetentionConversationTTL || got.ExpiresAt != nil {
		t.Fatalf("deploying conversation = %+v", got)
	}
	if got := e.PreviewRetentionOf(domain.PreviewEnvironment{LastRunID: "r"}, false); got.Rule != PreviewRetentionManual {
		t.Fatalf("run = %+v", got)
	}
	e.SetComposePreviewConversationTTL(0)
	if got := e.PreviewRetentionOf(conv, true); got.Rule != PreviewRetentionConversation || got.ExpiresAt != nil {
		t.Fatalf("no TTL conversation = %+v", got)
	}
	if got := e.PreviewRetentionOf(issue, true); got.Rule != PreviewRetentionConversation {
		t.Fatalf("no TTL live requirement conversation = %+v", got)
	}
	if got := e.PreviewRetentionOf(issue, false); got.Rule != PreviewRetentionRequirement {
		t.Fatalf("no TTL archived requirement conversation = %+v", got)
	}
}

func TestParseRemoteBranchTips(t *testing.T) {
	tips, head := parseRemoteBranchTips("ref: refs/heads/develop\tHEAD\naaa\tHEAD\naaa\trefs/heads/develop\nbbb\trefs/heads/feature\nccc\trefs/tags/v1\n")
	if head != "develop" || len(tips) != 2 || tips["feature"] != "bbb" {
		t.Fatalf("tips = %v head = %q", tips, head)
	}
	if _, head := parseRemoteBranchTips("aaa\trefs/heads/main\n"); head != "" {
		t.Fatalf("head without symref = %q", head)
	}
}

// Any pushed branch is published, the remote default branch included (a
// fresh clone previews the baseline). B1: the idle sweep cannot reclaim a
// workspace while a publish holds its lease.
func TestConversationPreviewRemoteDefaultAndLease(t *testing.T) {
	e, st := cvEEngine(t)
	cfg := previewTestConfig()
	e.SetComposePreview(cfg)
	if err := st.PutRunner(domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}); err != nil {
		t.Fatal(err)
	}
	bare, withSHA, _ := previewTestRepo(t)
	testGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/with")
	_ = startFakePreviewRunner(t, e, func(task domain.RunnerTask) (string, string, string) {
		raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvReady, SHA: task.Preview.SHA})
		return domain.RunnerTaskSuccess, string(raw), ""
	})
	run := domain.Run{ID: "ws-default", Kind: domain.RunKindWorkspace, Status: "waiting", Nodes: map[string]*domain.NodeRun{}, ExecutionContext: domain.TelemetryContext{ProjectID: "proj", ResponsibleUserID: 1}}
	if err := st.PutRun(run); err != nil {
		t.Fatal(err)
	}
	root := cloneAt(t, bare, "with")
	token, err := e.BeginConversationWorkspaceUse(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	reclaimed := true
	res, err := e.StartConversationPreview(context.Background(), ConversationPreviewRequest{ConversationID: "conv-d", ProjectID: "proj", WorkspaceRunID: run.ID, RequesterID: 1,
		// Registered as main: only the remote HEAD says "with" is the default.
		Repositories: []domain.RepositoryContext{{RepositoryID: "repo-a", Name: "repo-a", CloneURL: bare, BaseBranch: "main", DefaultBranch: "main"}},
		Checkouts: func(ctx context.Context, current domain.Run) ([]gitwork.Checkout, error) {
			// The idle sweep saves before it reclaims, and its save claim
			// is refused while the publish holds the lease.
			_, saveErr := st.BeginWorkspaceCheckpointSave(current.ID, time.Now().UTC())
			reclaimed = saveErr == nil
			return gitwork.Checkouts(ctx, root), nil
		}})
	if err != nil || len(res.Items) != 1 || res.Items[0].Branch != "with" {
		t.Fatalf("remote default branch = %+v %v", res, err)
	}
	if reclaimed {
		t.Fatal("idle sweep reclaimed a workspace during a publish")
	}
	// This engine has no workspace directory, so the release's save fails.
	_ = e.EndConversationWorkspaceUse(context.Background(), run.ID, token)
	if env := waitPreviewStatus(t, e, res.Items[0].ID, domain.PreviewEnvReady); env.SHA != withSHA {
		t.Fatalf("default branch deployed %s, want %s", env.SHA, withSHA)
	}
}

// S5: SOP node lines follow repository order.
func TestDeployComposePreviewsKeepsRepositoryOrder(t *testing.T) {
	e, st := cvEEngine(t)
	cfg := previewTestConfig()
	runner := domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}
	if err := st.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	bare, withSHA, _ := previewTestRepo(t)
	_ = startFakePreviewRunner(t, e, func(task domain.RunnerTask) (string, string, string) {
		raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvReady, SHA: task.Preview.SHA})
		return domain.RunnerTaskSuccess, string(raw), ""
	})
	run := previewTestRun(bare, "with", "with")
	heads := []domain.RunnerWorkBranchHead{{RepositoryID: "repo-b", Head: withSHA}} // repo-a unchanged
	out, err := e.deployComposePreviews(context.Background(), run, domain.PreviewDeployNodeID, cfg, runner, heads)
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Index(out, "repo-a：已跳过"), strings.Index(out, "- repo-b：http")
	if a < 0 || b < 0 || a > b {
		t.Fatalf("output order = %s", out)
	}
}

// ls-remote asks for HEAD and branches only; other refs (pull heads, tags)
// are not branches and do not reach the result.
func TestRemoteBranchTipsListsHeadAndBranches(t *testing.T) {
	e, _ := cvEEngine(t)
	bare, withSHA, withoutSHA := previewTestRepo(t)
	testGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/without")
	testGit(t, bare, "update-ref", "refs/pull/1/head", withSHA)
	testGit(t, bare, "update-ref", "refs/tags/v1", withSHA)
	tips, head, err := e.remoteBranchTips(context.Background(), 0, domain.RepositoryContext{RepositoryID: "r", Name: "r", CloneURL: bare})
	if err != nil {
		t.Fatal(err)
	}
	if head != "without" || len(tips) != 2 || tips["with"] != withSHA || tips["without"] != withoutSHA {
		t.Fatalf("tips = %v head = %q", tips, head)
	}
}

// D1 (E2E): the agent clones the baseline branch, creates a new branch and
// pushes it, so baseline, new branch and other remote branches share one
// commit. The checked-out branch wins, the default branch included; a
// detached HEAD matching several remote branches returns the candidates, and
// an unpushed checkout is skipped instead of guessed.
func TestConversationPreviewPicksCheckedOutBranch(t *testing.T) {
	e, st := cvEEngine(t)
	cfg := previewTestConfig()
	e.SetComposePreview(cfg)
	if err := st.PutRunner(domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}); err != nil {
		t.Fatal(err)
	}
	bare, withSHA, _ := previewTestRepo(t)
	testGit(t, bare, "update-ref", "refs/heads/other-same", withSHA)
	_ = startFakePreviewRunner(t, e, func(task domain.RunnerTask) (string, string, string) {
		raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvReady, SHA: task.Preview.SHA})
		return domain.RunnerTaskSuccess, string(raw), ""
	})
	run := domain.Run{ID: "ws-pick", Kind: domain.RunKindWorkspace, Status: "waiting", Nodes: map[string]*domain.NodeRun{}, ExecutionContext: domain.TelemetryContext{ProjectID: "proj", ResponsibleUserID: 1}}
	if err := st.PutRun(run); err != nil {
		t.Fatal(err)
	}
	var root string
	start := func(conv string) (ConversationPreviewResult, error) {
		return e.StartConversationPreview(context.Background(), ConversationPreviewRequest{ConversationID: conv, ProjectID: "proj", WorkspaceRunID: run.ID, RequesterID: 1,
			Repositories: []domain.RepositoryContext{{RepositoryID: "repo-a", Name: "repo-a", CloneURL: bare, BaseBranch: "main", DefaultBranch: "main"}},
			Checkouts: func(ctx context.Context, _ domain.Run) ([]gitwork.Checkout, error) {
				return gitwork.Checkouts(ctx, root), nil
			}})
	}
	root = cloneAt(t, bare, "with")
	dir := filepath.Join(root, "app")
	testGit(t, dir, "checkout", "-q", "-b", "e2e/chat-preview")
	testGit(t, dir, "push", "-q", "origin", "e2e/chat-preview")
	res, err := start("conv-pick-1")
	if err != nil || len(res.Items) != 1 || res.Items[0].Branch != "e2e/chat-preview" {
		t.Fatalf("checked-out branch = %+v %v", res, err)
	}
	waitPreviewStatus(t, e, res.Items[0].ID, domain.PreviewEnvReady)

	// Detached HEAD: local heads with and e2e/chat-preview match three
	// remote branches; the caller is asked to choose.
	testGit(t, dir, "checkout", "-q", "--detach")
	_, err = start("conv-pick-2")
	var choice PreviewBranchChoiceError
	if !errors.As(err, &choice) || len(choice.Choices) != 1 || strings.Join(choice.Choices[0].Branches, ",") != "e2e/chat-preview,other-same,with" || !strings.Contains(err.Error(), "body.branch") {
		t.Fatalf("detached = %v", err)
	}

	// Checked out on the remote default branch: that branch is published,
	// even though other pushed branches share its commit.
	testGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/with")
	root = cloneAt(t, bare, "with")
	dir = filepath.Join(root, "app")
	testGit(t, dir, "branch", "pushed-side")
	testGit(t, dir, "push", "-q", "origin", "pushed-side")
	res, err = start("conv-pick-3")
	if err != nil || len(res.Items) != 1 || res.Items[0].Branch != "with" {
		t.Fatalf("default checkout = %+v %v", res, err)
	}
	waitPreviewStatus(t, e, res.Items[0].ID, domain.PreviewEnvReady)

	// A local commit on the default branch that is not pushed: skipped with
	// the reason, never deployed from an older remote commit.
	if err := os.WriteFile(filepath.Join(dir, "local.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", ".")
	testGit(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-qm", "local")
	res, err = start("conv-pick-4")
	if err == nil || len(res.Items) != 0 || !strings.Contains(err.Error(), "当前分支 with 的最新提交还没推送到远端") {
		t.Fatalf("unpushed default branch = %+v %v", res, err)
	}
}

// Several ambiguous repositories: one choice per repository, and
// Branches publishes each from its own branch (Branch still covers the rest).
func TestConversationPreviewBranchesPerRepository(t *testing.T) {
	e, st := cvEEngine(t)
	cfg := previewTestConfig()
	e.SetComposePreview(cfg)
	if err := st.PutRunner(domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}); err != nil {
		t.Fatal(err)
	}
	_ = startFakePreviewRunner(t, e, func(task domain.RunnerTask) (string, string, string) {
		raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvReady, SHA: task.Preview.SHA})
		return domain.RunnerTaskSuccess, string(raw), ""
	})
	run := domain.Run{ID: "ws-multi", Kind: domain.RunKindWorkspace, Status: "waiting", Nodes: map[string]*domain.NodeRun{}, ExecutionContext: domain.TelemetryContext{ProjectID: "proj", ResponsibleUserID: 1}}
	if err := st.PutRun(run); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	var repos []domain.RepositoryContext
	for _, name := range []string{"web", "api"} {
		bare, withSHA, _ := previewTestRepo(t)
		testGit(t, bare, "update-ref", "refs/heads/"+name+"-alt", withSHA)
		dir := filepath.Join(root, name)
		if out, err := exec.Command("git", "clone", "-q", "-b", "with", bare, dir).CombinedOutput(); err != nil {
			t.Fatalf("clone: %v %s", err, out)
		}
		testGit(t, dir, "branch", name+"-alt", "origin/"+name+"-alt")
		testGit(t, dir, "checkout", "-q", "--detach")
		repos = append(repos, domain.RepositoryContext{RepositoryID: "repo-" + name, Name: name, CloneURL: bare, BaseBranch: "main", DefaultBranch: "main"})
	}
	start := func(conv string, branch string, branches map[string]string) (ConversationPreviewResult, error) {
		return e.StartConversationPreview(context.Background(), ConversationPreviewRequest{ConversationID: conv, ProjectID: "proj", WorkspaceRunID: run.ID, RequesterID: 1,
			Repositories: repos, Branch: branch, Branches: branches,
			Checkouts: func(ctx context.Context, _ domain.Run) ([]gitwork.Checkout, error) {
				return gitwork.Checkouts(ctx, root), nil
			}})
	}
	_, err := start("conv-multi-1", "", nil)
	var choice PreviewBranchChoiceError
	if !errors.As(err, &choice) || len(choice.Choices) != 2 || choice.Choices[0].RepositoryID != "repo-web" || choice.Choices[1].RepositoryID != "repo-api" ||
		strings.Join(choice.Choices[0].Branches, ",") != "web-alt,with" || !strings.Contains(err.Error(), "body.branches") {
		t.Fatalf("choices = %+v %v", choice, err)
	}
	res, err := start("conv-multi-2", "", map[string]string{"repo-web": "web-alt", "repo-api": "with"})
	if err != nil || len(res.Items) != 2 {
		t.Fatalf("per-repository start = %+v %v", res, err)
	}
	got := map[string]string{}
	for _, item := range res.Items {
		got[item.RepositoryID] = item.Branch
	}
	if got["repo-web"] != "web-alt" || got["repo-api"] != "with" {
		t.Fatalf("branches = %v", got)
	}
	// Branch covers repositories without an entry in Branches.
	res, err = start("conv-multi-3", "with", map[string]string{"repo-api": "api-alt"})
	got = map[string]string{}
	for _, item := range res.Items {
		got[item.RepositoryID] = item.Branch
	}
	if err != nil || got["repo-web"] != "with" || got["repo-api"] != "api-alt" {
		t.Fatalf("mixed = %v %v", got, err)
	}
}

// A conversation that ended up with two environments for one repository
// (one keyed by the conversation, one by the requirement Main Bot linked)
// keeps publishing to the one it deployed last, whichever key it has, and
// keeps its URL and password. The leftover goes only once the pinned one is
// ready: after a failed deploy the conversation still has a working preview.
// An environment an SOP run redeployed since, before the publish or while it
// deployed, is the SOP's and is left alone.
func TestConversationPreviewKeepsPinnedEnvironment(t *testing.T) {
	convKey, issueKey := domain.PreviewEnvID("conv-pin", "repo-a"), domain.PreviewEnvID("issue-pin", "repo-a")
	for name, tc := range map[string]struct {
		newer, older string
		takeover     bool // an SOP run redeploys the leftover during the deploy
	}{
		"requirement key deployed last":  {newer: issueKey, older: convKey},
		"conversation key deployed last": {newer: convKey, older: issueKey},
		"leftover taken over by an SOP":  {newer: convKey, older: issueKey, takeover: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, st := cvEEngine(t)
			cfg := previewTestConfig()
			e.SetComposePreview(cfg)
			if err := st.PutRunner(domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionComposePreview}); err != nil {
				t.Fatal(err)
			}
			bare, withSHA, _ := previewTestRepo(t)
			var failDeploy, takeover atomic.Bool
			fake := startFakePreviewRunner(t, e, func(task domain.RunnerTask) (string, string, string) {
				if task.Action == domain.RunnerTaskActionPreviewTeardown {
					raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvDestroyed})
					return domain.RunnerTaskSuccess, string(raw), ""
				}
				if failDeploy.Load() {
					return domain.RunnerTaskFailed, "", "compose up: boom"
				}
				if takeover.Load() && task.Preview.EnvID == tc.newer {
					// An SOP run of the requirement redeploys the leftover
					// through the regular claim while this deploy runs.
					sopEnv := domain.PreviewEnvironment{ID: tc.older, ProjectID: "proj", IssueID: "issue-pin", RepositoryID: "repo-a", RunnerID: cfg.RunnerID, LastRunID: "sop-pin", Branch: "with", URL: cfg.URL(tc.older), AdminPassword: "x"}
					if _, ok, err := st.ClaimPreviewEnvironmentDeploy(sopEnv, "sop-nonce", time.Now().Add(-time.Hour)); err != nil || !ok {
						t.Errorf("SOP claim = %v %v", ok, err)
					}
					if ok, err := st.FinishPreviewEnvironmentDeploy(tc.older, "sop-nonce", domain.PreviewEnvReady, task.Preview.SHA, ""); err != nil || !ok {
						t.Errorf("SOP finish = %v %v", ok, err)
					}
				}
				raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvReady, SHA: task.Preview.SHA})
				return domain.RunnerTaskSuccess, string(raw), ""
			})
			ws := domain.Run{ID: "ws-pin", Kind: domain.RunKindWorkspace, Status: "waiting", Nodes: map[string]*domain.NodeRun{},
				ExecutionContext: domain.TelemetryContext{ProjectID: "proj", IssueID: "issue-pin", ResponsibleUserID: 1}}
			sop := domain.Run{ID: "sop-pin", Status: "succeeded", Nodes: map[string]*domain.NodeRun{}, ExecutionContext: domain.TelemetryContext{ProjectID: "proj", IssueID: "issue-sop"}}
			for _, run := range []domain.Run{ws, sop} {
				if err := st.PutRun(run); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now().UTC()
			sopKey := domain.PreviewEnvID("issue-sop", "repo-b")
			issueOf := map[string]string{convKey: "", issueKey: "issue-pin"}
			for _, env := range []domain.PreviewEnvironment{
				{ID: tc.older, RepositoryID: "repo-a", LastRunID: ws.ID, DeployedAt: now.Add(-2 * time.Hour)},
				{ID: tc.newer, RepositoryID: "repo-a", LastRunID: ws.ID, DeployedAt: now.Add(-time.Hour), AdminPassword: "kept-pw"},
				{ID: sopKey, IssueID: "issue-sop", RepositoryID: "repo-b", LastRunID: sop.ID, DeployedAt: now},
			} {
				if env.IssueID == "" {
					env.IssueID = issueOf[env.ID]
				}
				env.ProjectID, env.ConversationID, env.RunnerID, env.Status, env.URL = "proj", "conv-pin", cfg.RunnerID, domain.PreviewEnvReady, cfg.URL(env.ID)
				if err := repo.SeedPreviewEnvironment(st, env, ""); err != nil {
					t.Fatal(err)
				}
			}
			pins, superseded := e.conversationEnvPins("conv-pin")
			if len(pins) != 1 || pins["repo-a"] != tc.newer || len(superseded["repo-a"]) != 1 || superseded["repo-a"][0].ID != tc.older {
				t.Fatalf("pins = %v superseded = %v", pins, superseded)
			}
			root := cloneAt(t, bare, "with")
			publish := func() {
				t.Helper()
				res, err := e.StartConversationPreview(context.Background(), ConversationPreviewRequest{ConversationID: "conv-pin", ProjectID: "proj", IssueID: "issue-pin", WorkspaceRunID: ws.ID, RequesterID: 1,
					Repositories: []domain.RepositoryContext{{RepositoryID: "repo-a", Name: "repo-a", CloneURL: bare, BaseBranch: "main", DefaultBranch: "main"}},
					Checkouts: func(ctx context.Context, _ domain.Run) ([]gitwork.Checkout, error) {
						return gitwork.Checkouts(ctx, root), nil
					}})
				if err != nil || len(res.Items) != 1 || res.Items[0].ID != tc.newer {
					t.Fatalf("start = %+v %v", res, err)
				}
			}

			// A failed deploy keeps the leftover: it is the preview that works.
			failDeploy.Store(true)
			publish()
			waitPreviewStatus(t, e, tc.newer, domain.PreviewEnvFailed)
			noTeardownFor := func(id string, settle time.Duration) {
				t.Helper()
				for deadline := time.Now().Add(settle); ; time.Sleep(10 * time.Millisecond) {
					for _, task := range fake.dispatched() {
						if task.Action == domain.RunnerTaskActionPreviewTeardown && task.Preview.EnvID == id {
							t.Fatalf("teardown dispatched for %s: %+v", id, task)
						}
					}
					if time.Now().After(deadline) {
						break
					}
				}
				if env, _ := st.PreviewEnvironment(id); env.Status != domain.PreviewEnvReady {
					t.Fatalf("%s = %+v", id, env)
				}
			}
			noTeardownFor(tc.older, 300*time.Millisecond)

			// A ready deploy keeps the pinned URL and password and removes the leftover.
			failDeploy.Store(false)
			takeover.Store(tc.takeover)
			publish()
			ready := waitPreviewStatus(t, e, tc.newer, domain.PreviewEnvReady)
			if ready.SHA != withSHA || ready.URL != cfg.URL(tc.newer) || ready.AdminPassword != "kept-pw" || ready.IssueID != "" || ready.Branch != "with" {
				t.Fatalf("pinned env = %+v", ready)
			}
			if tc.takeover {
				noTeardownFor(tc.older, 300*time.Millisecond)
			} else {
				waitPreviewStatus(t, e, tc.older, domain.PreviewEnvDestroyed)
			}
			if env, _ := st.PreviewEnvironment(sopKey); env.Status != domain.PreviewEnvReady {
				t.Fatalf("SOP environment = %+v", env)
			}
			for _, task := range fake.dispatched() {
				if task.Preview.EnvID == sopKey {
					t.Fatalf("SOP environment touched: %+v", task)
				}
			}
		})
	}
}
