package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"agentflow/internal/domain"
)

// TestLoopPreviewCredential covers the 部署演示环境 step's credential: it is
// stamped on every environment the step deploys and set on the deploy task,
// and the step fails (instead of deploying without it) when the credential
// is disabled or deleted, the responsible user lost access, the LOOP is not
// the run project's, or the demo host is too old.
func TestLoopPreviewCredential(t *testing.T) {
	t.Setenv("AGENTFLOW_PROJECT_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	e, st := cvEEngine(t)
	ctx := context.Background()
	for _, name := range []string{"lp-owner", "lp-member"} {
		if err := st.PutUser(domain.User{LoginName: name}); err != nil {
			t.Fatal(err)
		}
	}
	owner, _ := st.UserByLoginName("lp-owner")
	member, _ := st.UserByLoginName("lp-member")
	project := domain.Project{ID: "proj", Name: "P", OwnerID: owner.ID, Members: []domain.ProjectMember{{UserID: member.ID, Role: "member"}}}
	if err := st.PutProject(project); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveProjectCredential(ctx, project.ID, "demo-cred", true, domain.ProjectCredentialInput{
		Name: "北包包", Kind: domain.ProjectCredentialEnvFile, Dotenv: "API_KEY=sk-demo-value\n",
	}); err != nil {
		t.Fatal(err)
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
	// Both repositories carry the compose file: one credential for both.
	run := previewTestRun(bare, "with", "with")
	run.WorkflowSnapshot.ProjectID = project.ID
	run.WorkflowSnapshot.Preview.CredentialID = "demo-cred"
	run.ExecutionContext.ResponsibleUserID = member.ID
	if _, err := e.deployComposePreviews(ctx, run, domain.PreviewDeployNodeID, cfg, runner, previewHeads(run, withSHA, withSHA)); err != nil {
		t.Fatal(err)
	}
	for _, repoID := range []string{"repo-a", "repo-b"} {
		env, _ := st.PreviewEnvironment(domain.PreviewEnvID("issue-1", repoID))
		if env.CredentialID != "demo-cred" || env.DeployedBy != member.ID {
			t.Fatalf("%s env = %+v", repoID, env)
		}
	}
	tasks := fake.dispatched()
	if len(tasks) != 2 {
		t.Fatalf("dispatched %d tasks", len(tasks))
	}
	for _, task := range tasks {
		if len(task.ProjectCredentialIDs) != 1 || task.ProjectCredentialIDs[0] != "demo-cred" {
			t.Fatalf("task credential ids = %v", task.ProjectCredentialIDs)
		}
		if raw, _ := json.Marshal(task); strings.Contains(string(raw), "sk-demo-value") {
			t.Fatal("deploy task carries the credential value")
		}
	}

	refused := func(name string, r domain.Run, host domain.Runner, want string) {
		t.Helper()
		before := len(fake.dispatched())
		_, err := e.deployComposePreviews(ctx, r, domain.PreviewDeployNodeID, cfg, host, previewHeads(r, withSHA, withSHA))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: err = %v, want %q", name, err, want)
		}
		if _, checkErr := e.LoopPreviewCredential(ctx, r, host); checkErr == nil {
			t.Fatalf("%s: LoopPreviewCredential accepted", name)
		}
		if len(fake.dispatched()) != before {
			t.Fatalf("%s: dispatched a deploy", name)
		}
	}
	old := runner
	old.RunnerVersion = "0.17.0"
	refused("old host", run, old, "0.17.1")
	foreign := run
	foreign.WorkflowSnapshot.ProjectID = "other"
	refused("other project's LOOP", foreign, runner, "复制到当前项目")
	outsider := run
	outsider.ExecutionContext.ResponsibleUserID = owner.ID + member.ID + 100
	refused("unknown responsible user", outsider, runner, "无权使用")
	project, _ = st.Project(project.ID)
	project.Members = []domain.ProjectMember{}
	if err := st.PutProject(project); err != nil {
		t.Fatal(err)
	}
	refused("member removed", run, runner, "lp-member 无权使用演示环境凭据「北包包」")
	project, _ = st.Project(project.ID)
	project.Members = []domain.ProjectMember{{UserID: member.ID, Role: "member"}}
	if err := st.PutProject(project); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveProjectCredential(ctx, project.ID, "demo-cred", false, domain.ProjectCredentialInput{Name: "北包包", Kind: domain.ProjectCredentialEnvFile, Disabled: true, Fields: []domain.ProjectCredentialVariableInput{{Name: "API_KEY", PreviousName: "API_KEY"}}}); err != nil {
		t.Fatal(err)
	}
	refused("disabled", run, runner, "「北包包」已停用")
	if err := st.DeleteProjectCredential(ctx, project.ID, "demo-cred"); err != nil {
		t.Fatal(err)
	}
	refused("deleted", run, runner, "已删除")

	// Without a credential, nothing is checked; a static contract ignores it.
	plain := run
	plain.WorkflowSnapshot.Preview = &domain.PreviewContract{Enabled: true, Kind: domain.PreviewKindCompose}
	if id, err := e.LoopPreviewCredential(ctx, plain, old); id != "" || err != nil {
		t.Fatalf("no credential = %q %v", id, err)
	}
	static := run
	static.WorkflowSnapshot.Preview = &domain.PreviewContract{Enabled: true, CredentialID: "demo-cred"}
	if id, err := e.LoopPreviewCredential(ctx, static, old); id != "" || err != nil {
		t.Fatalf("static contract = %q %v", id, err)
	}
}
