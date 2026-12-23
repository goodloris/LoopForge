package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"

	"github.com/gin-gonic/gin"
)

// TestPreviewCredentialSelectionAndClaim follows a conversation's preview
// credential from the creator's choice to the preview host's claim: only the
// creator chooses, transcript saves keep it, a project change clears it, a
// requester without credential access cannot deploy with it, and the claim
// resolves values only for the matching deploy claim and a deployer who may
// still use them. Values never reach the stored task or the list response.
func TestPreviewCredentialSelectionAndClaim(t *testing.T) {
	t.Setenv("AGENTFLOW_AUTH_REQUIRED", "true")
	t.Setenv("AGENTFLOW_PROJECT_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	users := map[string]domain.User{}
	for _, name := range []string{"pc-owner", "pc-member", "pc-viewer", "pc-outsider"} {
		if err := st.PutUser(domain.User{LoginName: name}); err != nil {
			t.Fatal(err)
		}
		users[name], _ = st.UserByLoginName(name)
	}
	project := domain.Project{ID: "pc-proj", Name: "P", OwnerID: users["pc-owner"].ID, Members: []domain.ProjectMember{
		{UserID: users["pc-member"].ID, Role: "member"}, {UserID: users["pc-viewer"].ID, Role: "viewer"},
	}}
	if err := st.PutProject(project); err != nil {
		t.Fatal(err)
	}
	if err := st.PutProject(domain.Project{ID: "pc-other", Name: "O", OwnerID: users["pc-member"].ID}); err != nil {
		t.Fatal(err)
	}
	member := users["pc-member"]
	if err := st.PutAssistantSession(member.ID, domain.AssistantSession{ID: "pc-conv", Title: "c", ProjectID: project.ID}); err != nil {
		t.Fatal(err)
	}
	secret := "sk-preview-secret-value"
	cred, err := st.SaveProjectCredential(t.Context(), project.ID, "pc-cred", true, domain.ProjectCredentialInput{
		Name: "北包包", Kind: domain.ProjectCredentialEnvFile, Dotenv: "API_KEY=" + secret + "\nPATH=/opt/app\nDEBUG=1\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	eng := engine.New(st, runtime.NewManager(t.TempDir()))
	api := New(st, eng, tracker.NewService(), "", "")
	d := &deps{repo: st, engine: eng}
	asst := &assistantHandlers{deps: d, api: api}
	h := &previewEnvHandlers{deps: d, assistant: asst, runs: &runsHandlers{deps: d}}
	call := func(user string, handler gin.HandlerFunc, method, body string) *httptest.ResponseRecorder {
		c, rec := workbenchContext(users[user], method, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "id", Value: "pc-conv"}}
		handler(c)
		return rec
	}
	choose := func(user, id string) *httptest.ResponseRecorder {
		return call(user, asst.sessionPreviewCredential, http.MethodPut, `{"credentialId":"`+id+`"}`)
	}

	// Only the creator chooses; an unknown credential is refused.
	if rec := choose("pc-owner", cred.ID); rec.Code != http.StatusNotFound {
		t.Fatalf("non-creator choice = %d %s", rec.Code, rec.Body.String())
	}
	if rec := choose("pc-member", "missing"); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown credential = %d %s", rec.Code, rec.Body.String())
	}
	if rec := choose("pc-member", cred.ID); rec.Code != http.StatusOK {
		t.Fatalf("creator choice = %d %s", rec.Code, rec.Body.String())
	}
	// A transcript save never changes it.
	saved, _ := st.AssistantSession(member.ID, "pc-conv")
	saved.PreviewCredentialID = ""
	saved.Title = "renamed"
	if err := st.PutAssistantSession(member.ID, saved); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AssistantSession(member.ID, "pc-conv"); got.PreviewCredentialID != cred.ID {
		t.Fatalf("transcript save changed the choice: %q", got.PreviewCredentialID)
	}

	// The list shows the choice and the creator may change it; nobody gets values.
	eng.SetComposePreview(engine.ComposePreviewConfig{RunnerID: "pc-host", BaseURL: "http://{id}.10-0-0-1.sslip.io:8088", Secret: []byte(strings.Repeat("k", 32))})
	host := domain.Runner{ID: "pc-host", Status: domain.RunnerStatusOnline, RunnerVersion: domain.RunnerVersionPreviewCredentials, PreviewHost: &domain.RunnerPreviewHost{EnvFileRaw: true}}
	if err := st.PutRunner(host); err != nil {
		t.Fatal(err)
	}
	rec := call("pc-member", h.conversationEnvs, http.MethodGet, "")
	var list previewEnvList
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || list.PreviewCredential == nil || list.PreviewCredential.Name != "北包包" ||
		!list.CanSelectCredential || len(list.PreviewCredential.Variables) != 3 || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("creator list = %d %s", rec.Code, rec.Body.String())
	}

	// A requester who may not use project credentials cannot deploy with it.
	conv, _ := st.AssistantSession(member.ID, "pc-conv")
	for user, want := range map[string]int{"pc-viewer": http.StatusForbidden, "pc-owner": 0, "pc-member": 0} {
		c, rec := workbenchContext(users[user], http.MethodPost, "/", bytes.NewBuffer(nil))
		id, defaults, status, problem := h.conversationPreviewCredential(c, conv, users[user].ID)
		if status != want || defaults || (want == 0) != (id == cred.ID && problem == "") {
			t.Fatalf("%s deploy check = %q %d %q (%s)", user, id, status, problem, rec.Body.String())
		}
	}

	// The claim: a deploying environment on the preview host, deployed by
	// the member with the credential.
	env := domain.PreviewEnvironment{ID: domain.PreviewEnvID("pc-conv", "repo"), ProjectID: project.ID, ConversationID: "pc-conv", RepositoryID: "repo",
		RunnerID: host.ID, Status: domain.PreviewEnvDeploying, CredentialID: cred.ID, DeployedBy: member.ID}
	if err := repo.SeedPreviewEnvironment(st, env, "nonce"); err != nil {
		t.Fatal(err)
	}
	task := domain.RunnerTask{ID: "pc-task", RunnerID: host.ID, Action: domain.RunnerTaskActionPreviewDeploy, Provider: "terminal", Status: domain.RunnerTaskQueued,
		Preview: &domain.RunnerPreviewSpec{EnvID: env.ID}, ProjectCredentialIDs: []string{cred.ID}}
	values, kind, err := eng.ResolvePreviewCredentialEnv(t.Context(), task, host)
	if err != nil || values["API_KEY"] != secret || values["PATH"] != "/opt/app" || kind != domain.ProjectCredentialEnvFile {
		t.Fatalf("resolve = %v %q %v", values, kind, err)
	}
	task.ProjectCredentialEnv, task.ProjectCredentialKind = values, kind
	if err := st.PutRunnerTask(task); err != nil {
		t.Fatal(err)
	}
	if stored, ok := st.RunnerTask(task.ID); !ok || len(stored.ProjectCredentialEnv) != 0 || stored.ProjectCredentialKind != "" || len(stored.ProjectCredentialIDs) != 1 {
		t.Fatalf("stored task carries credential values: %+v", stored)
	}
	task.ProjectCredentialEnv, task.ProjectCredentialKind = nil, ""
	for name, mutate := range map[string]func() (domain.RunnerTask, domain.Runner){
		"other runner": func() (domain.RunnerTask, domain.Runner) {
			r := host
			r.ID = "other"
			tk := task
			tk.RunnerID = "other"
			return tk, r
		},
		"other credential": func() (domain.RunnerTask, domain.Runner) {
			tk := task
			tk.ProjectCredentialIDs = []string{"x"}
			return tk, host
		},
		"old runner": func() (domain.RunnerTask, domain.Runner) {
			r := host
			r.RunnerVersion = domain.RunnerVersionUpstreamV045Sync
			return task, r
		},
		"no raw": func() (domain.RunnerTask, domain.Runner) {
			r := host
			r.PreviewHost = &domain.RunnerPreviewHost{}
			return task, r
		},
	} {
		tk, r := mutate()
		if _, _, err := eng.ResolvePreviewCredentialEnv(t.Context(), tk, r); err == nil {
			t.Errorf("%s: credential resolved", name)
		}
	}
	// The deployer leaves the project: the claim no longer resolves.
	project, _ = st.Project(project.ID)
	project.Members = []domain.ProjectMember{{UserID: users["pc-viewer"].ID, Role: "viewer"}}
	if err := st.PutProject(project); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.ResolvePreviewCredentialEnv(t.Context(), task, host); err == nil || !strings.Contains(err.Error(), "已无权使用") {
		t.Fatalf("removed deployer resolve err = %v", err)
	}

	// The card shows the injected credential and flags a later edit.
	time.Sleep(10 * time.Millisecond)
	env.Status, env.DeployedAt = domain.PreviewEnvReady, time.Now().UTC().Add(-time.Minute)
	if err := repo.SeedPreviewEnvironment(st, env, ""); err != nil {
		t.Fatal(err)
	}
	c, rec := workbenchContext(users["pc-owner"], http.MethodGet, "/", bytes.NewBuffer(nil))
	items := []domain.PreviewEnvironment{env}
	h.decorateCredentials(c, items, &conv)
	if items[0].Credential == nil || items[0].Credential.Name != "北包包" || !items[0].CredentialStale || items[0].DeployedByName != "pc-member" {
		t.Fatalf("decorated = %+v (%s)", items[0], rec.Body.String())
	}

	// Moving the conversation to another project clears the choice.
	conv.ProjectID = "pc-other"
	if err := st.PutAssistantSession(member.ID, conv); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AssistantSession(member.ID, "pc-conv"); got.PreviewCredentialID != "" {
		t.Fatalf("project change kept the choice %q", got.PreviewCredentialID)
	}
}

// TestEnvFileCredentialSandboxBinding: an env-file credential may use
// sandbox reserved names, and is then refused as a sandbox credential.
func TestEnvFileCredentialSandboxBinding(t *testing.T) {
	t.Setenv("AGENTFLOW_PROJECT_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.PutProject(domain.Project{ID: "sb-proj", Name: "P"}); err != nil {
		t.Fatal(err)
	}
	reserved, err := st.SaveProjectCredential(t.Context(), "sb-proj", "sb-reserved", true, domain.ProjectCredentialInput{Name: "r", Kind: domain.ProjectCredentialEnvFile, Dotenv: "PATH=/x\n"})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := st.SaveProjectCredential(t.Context(), "sb-proj", "sb-plain", true, domain.ProjectCredentialInput{Name: "p", Kind: domain.ProjectCredentialEnvFile, Dotenv: "API_KEY=abcdefgh\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ProjectCredentialVariableNames(t.Context(), "sb-proj", []string{reserved.ID}); err == nil || !strings.Contains(err.Error(), "不能用于沙箱") {
		t.Fatalf("reserved env-file bound to a sandbox: %v", err)
	}
	if names, err := st.ProjectCredentialVariableNames(t.Context(), "sb-proj", []string{plain.ID}); err != nil || len(names) != 1 {
		t.Fatalf("plain env-file sandbox binding = %v %v", names, err)
	}
	// The kind is fixed after creation; per-field edits keep other values.
	if _, err := st.SaveProjectCredential(t.Context(), "sb-proj", plain.ID, false, domain.ProjectCredentialInput{Name: "p", Kind: domain.ProjectCredentialCustom,
		Fields: []domain.ProjectCredentialVariableInput{{Name: "API_KEY"}}}); err == nil {
		t.Fatal("kind changed")
	}
	v := "two"
	if _, err := st.SaveProjectCredential(t.Context(), "sb-proj", plain.ID, false, domain.ProjectCredentialInput{Name: "p", Kind: domain.ProjectCredentialEnvFile,
		Fields: []domain.ProjectCredentialVariableInput{{Name: "API_KEY"}, {Name: "SECOND", Value: &v}}}); err != nil {
		t.Fatal(err)
	}
	values, _, err := st.ResolvePreviewCredentialEnv(t.Context(), "sb-proj", plain.ID)
	if err != nil || values["API_KEY"] != "abcdefgh" || values["SECOND"] != "two" {
		t.Fatalf("edited values = %v %v", values, err)
	}
	multi := "a\nb"
	if _, err := st.SaveProjectCredential(t.Context(), "sb-proj", plain.ID, false, domain.ProjectCredentialInput{Name: "p", Kind: domain.ProjectCredentialEnvFile,
		Fields: []domain.ProjectCredentialVariableInput{{Name: "API_KEY", Value: &multi}}}); err == nil {
		t.Fatal("multi-line env-file value accepted")
	}
}

// TestWorkflowPreviewCredentialValidation covers saving a LOOP whose
// 部署演示环境 step picks a credential: project LOOPs only, savers who may use
// the project's credentials, and an enabled credential of that project.
func TestWorkflowPreviewCredentialValidation(t *testing.T) {
	t.Setenv("AGENTFLOW_AUTH_REQUIRED", "true")
	t.Setenv("AGENTFLOW_PROJECT_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	users := map[string]domain.User{}
	for _, name := range []string{"wc-owner", "wc-viewer"} {
		if err := st.PutUser(domain.User{LoginName: name}); err != nil {
			t.Fatal(err)
		}
		users[name], _ = st.UserByLoginName(name)
	}
	for _, p := range []domain.Project{
		{ID: "wc-proj", Name: "P", OwnerID: users["wc-owner"].ID, Members: []domain.ProjectMember{{UserID: users["wc-viewer"].ID, Role: "viewer"}}},
		{ID: "wc-other", Name: "O", OwnerID: users["wc-owner"].ID},
	} {
		if err := st.PutProject(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ project, id string }{{"wc-proj", "wc-cred"}, {"wc-other", "wc-foreign"}} {
		if _, err := st.SaveProjectCredential(t.Context(), c.project, c.id, true, domain.ProjectCredentialInput{Name: c.id, Kind: domain.ProjectCredentialEnvFile, Dotenv: "API_KEY=x\n"}); err != nil {
			t.Fatal(err)
		}
	}
	eng := engine.New(st, runtime.NewManager(t.TempDir()))
	h := &catalogHandlers{deps: &deps{repo: st, engine: eng}}
	check := func(user string, wf domain.WorkflowDefinition) (bool, int, string) {
		c, rec := workbenchContext(users[user], http.MethodPut, "/api/workflows", bytes.NewBuffer(nil))
		ok := h.validateWorkflowProjectCredentials(c, wf)
		return ok, rec.Code, rec.Body.String()
	}
	wf := func(credentialID string, kind string) domain.WorkflowDefinition {
		return domain.WorkflowDefinition{ID: "wc-flow", ProjectID: "wc-proj", Preview: &domain.PreviewContract{Enabled: true, Kind: kind, CredentialID: credentialID}}
	}
	if ok, code, body := check("wc-owner", wf("wc-cred", domain.PreviewKindCompose)); !ok {
		t.Fatalf("owner save = %d %s", code, body)
	}
	if ok, code, _ := check("wc-viewer", wf("wc-cred", domain.PreviewKindCompose)); ok || code != http.StatusForbidden {
		t.Fatalf("viewer save = %v %d", ok, code)
	}
	if ok, code, _ := check("wc-owner", wf("wc-foreign", domain.PreviewKindCompose)); ok || code != http.StatusBadRequest {
		t.Fatalf("other project's credential = %v %d", ok, code)
	}
	generic := wf("wc-cred", domain.PreviewKindCompose)
	generic.Generic = true
	if ok, code, _ := check("wc-owner", generic); ok || code != http.StatusBadRequest {
		t.Fatalf("generic template = %v %d", ok, code)
	}
	if _, err := st.SaveProjectCredential(t.Context(), "wc-proj", "wc-cred", false, domain.ProjectCredentialInput{Name: "wc-cred", Kind: domain.ProjectCredentialEnvFile, Disabled: true,
		Fields: []domain.ProjectCredentialVariableInput{{Name: "API_KEY", PreviousName: "API_KEY"}}}); err != nil {
		t.Fatal(err)
	}
	if ok, _, body := check("wc-owner", wf("wc-cred", domain.PreviewKindCompose)); ok || !strings.Contains(body, "已停用") {
		t.Fatalf("disabled credential = %v %s", ok, body)
	}
	// A static contract or no credential is not checked, even for a viewer.
	if ok, _, _ := check("wc-viewer", wf("wc-cred", domain.PreviewKindStatic)); !ok {
		t.Fatal("static contract checked")
	}
	if ok, _, _ := check("wc-viewer", wf("", domain.PreviewKindCompose)); !ok {
		t.Fatal("empty credential checked")
	}
}
