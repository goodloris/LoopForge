package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"agentflow/internal/domain"
)

// TestRepositoryPreviewCredential covers the repository default: a LOOP
// step without its own credential injects each repository's default
// (repo-a has one, repo-b none), the step's own credential wins over it,
// and an unusable default fails that repository's deploy instead of
// deploying without it.
func TestRepositoryPreviewCredential(t *testing.T) {
	t.Setenv("AGENTFLOW_PROJECT_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	e, st := cvEEngine(t)
	ctx := context.Background()
	if err := st.PutUser(domain.User{LoginName: "rd-member"}); err != nil {
		t.Fatal(err)
	}
	member, _ := st.UserByLoginName("rd-member")
	project := domain.Project{ID: "proj", Name: "P", Members: []domain.ProjectMember{{UserID: member.ID, Role: "member"}}}
	if err := st.PutProject(project); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"repo-default", "step-cred"} {
		if _, err := st.SaveProjectCredential(ctx, project.ID, id, true, domain.ProjectCredentialInput{
			Name: id, Kind: domain.ProjectCredentialEnvFile, Dotenv: "DEMO_PASSWORD=" + id + "-value\n",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []domain.Repository{{ID: "repo-a", ProjectID: project.ID, Name: "repo-a", PreviewCredentialID: "repo-default"}, {ID: "repo-b", ProjectID: project.ID, Name: "repo-b"}} {
		if err := st.PutRepository(r); err != nil {
			t.Fatal(err)
		}
	}
	cfg := previewTestConfig()
	runner := domain.Runner{ID: cfg.RunnerID, Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionPreviewCredentials,
		PreviewHost: &domain.RunnerPreviewHost{EnvFileRaw: true}}
	if err := st.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	bare, withSHA, _ := previewTestRepo(t)
	fake := startFakePreviewRunner(t, e, func(task domain.RunnerTask) (string, string, string) {
		raw, _ := json.Marshal(domain.RunnerPreviewResult{Status: domain.PreviewEnvReady, SHA: task.Preview.SHA})
		return domain.RunnerTaskSuccess, string(raw), ""
	})
	run := previewTestRun(bare, "with", "with")
	run.WorkflowSnapshot.ProjectID = project.ID
	run.ExecutionContext.ResponsibleUserID = member.ID
	credentialOf := func(repoID string) string {
		env, _ := st.PreviewEnvironment(domain.PreviewEnvID("issue-1", repoID))
		return env.CredentialID
	}
	out, err := e.deployComposePreviews(ctx, run, domain.PreviewDeployNodeID, cfg, runner, previewHeads(run, withSHA, withSHA))
	if err != nil {
		t.Fatal(err)
	}
	if credentialOf("repo-a") != "repo-default" || credentialOf("repo-b") != "" {
		t.Fatalf("credentials = %q %q", credentialOf("repo-a"), credentialOf("repo-b"))
	}
	if !strings.Contains(out, "访问方式见演示环境卡片") || strings.Contains(out, "repo-default-value") {
		t.Fatalf("output = %s", out)
	}
	tasks := fake.dispatched()
	if len(tasks) != 2 || len(tasks[0].ProjectCredentialIDs) != 1 || tasks[0].ProjectCredentialIDs[0] != "repo-default" || len(tasks[1].ProjectCredentialIDs) != 0 {
		t.Fatalf("tasks = %+v", tasks)
	}

	// The step's own credential wins for every repository.
	step := run
	step.ID = "run-step"
	step.WorkflowSnapshot.Preview = &domain.PreviewContract{Enabled: true, Kind: domain.PreviewKindCompose, CredentialID: "step-cred"}
	if _, err := e.deployComposePreviews(ctx, step, domain.PreviewDeployNodeID, cfg, runner, previewHeads(step, withSHA, withSHA)); err != nil {
		t.Fatal(err)
	}
	if credentialOf("repo-a") != "step-cred" || credentialOf("repo-b") != "step-cred" {
		t.Fatalf("step credentials = %q %q", credentialOf("repo-a"), credentialOf("repo-b"))
	}

	// A disabled default fails repo-a only; repo-b still deploys.
	if _, err := st.SaveProjectCredential(ctx, project.ID, "repo-default", false, domain.ProjectCredentialInput{Name: "repo-default", Kind: domain.ProjectCredentialEnvFile, Disabled: true, Fields: []domain.ProjectCredentialVariableInput{{Name: "DEMO_PASSWORD"}}}); err != nil {
		t.Fatal(err)
	}
	again := run
	again.ID = "run-again"
	before := len(fake.dispatched())
	if _, err := e.deployComposePreviews(ctx, again, domain.PreviewDeployNodeID, cfg, runner, previewHeads(again, withSHA, withSHA)); err == nil || !strings.Contains(err.Error(), "repo-a：仓库设置的演示环境凭据「repo-default」已停用") {
		t.Fatalf("disabled default err = %v", err)
	}
	if n := len(fake.dispatched()) - before; n != 1 {
		t.Fatalf("dispatched %d deploys, want repo-b only", n)
	}

	// A repository moved to another project does not inject its default here.
	if err := st.PutProject(domain.Project{ID: "elsewhere", Name: "E"}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutRepository(domain.Repository{ID: "repo-a", ProjectID: "elsewhere", Name: "repo-a", PreviewCredentialID: "repo-default"}); err != nil {
		t.Fatal(err)
	}
	if id, err := e.composePreviewCredential(ctx, composePreviewOwner{ProjectID: project.ID, UserID: member.ID, RepositoryDefaults: true}, runner, domain.RepositoryContext{RepositoryID: "repo-a"}); id != "" || err != nil {
		t.Fatalf("foreign repository default = %q %v", id, err)
	}
	// Conversations that chose "none" never get the default.
	if id, err := e.composePreviewCredential(ctx, composePreviewOwner{ProjectID: "elsewhere", UserID: member.ID}, runner, domain.RepositoryContext{RepositoryID: "repo-a"}); id != "" || err != nil {
		t.Fatalf("no defaults = %q %v", id, err)
	}
}
