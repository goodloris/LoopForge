package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentflow/internal/domain"
)

func TestServiceCredentialsAreHydratedOnlyOnAuthenticatedRunnerClaim(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	runnerID, session := registerTestRunner(t, f.h)
	const secret, other = "runner-jira-password", "unrelated-service-secret"
	for _, c := range []domain.ServiceCredential{
		{Kind: "jira", Origin: "https://jira-mcp.example", Username: "alice", Secret: secret},
		{Kind: "wiki", Origin: "https://wiki-mcp.example", Secret: other},
	} {
		if _, err := f.s.SaveServiceCredential(f.user.ID, c); err != nil {
			t.Fatal(err)
		}
	}
	jira := domain.MCPServerDefinition{ID: "jira", Name: "jira", Transport: "http", URL: "https://jira-mcp.example/mcp", AuthType: "credential", CredentialKind: "jira", CredentialScheme: "basic"}
	claim := func(version, taskID string) (domain.RunnerTask, *http.Response, string) {
		t.Helper()
		runner, _ := f.s.Runner(runnerID)
		runner.RunnerVersion = version
		if err := f.s.PutRunner(runner); err != nil {
			t.Fatal(err)
		}
		task := domain.RunnerTask{ID: taskID, RunnerID: runnerID, Provider: "mock", Invocation: &domain.RunnerInvocation{
			ServiceCredentialUserID: f.user.ID,
			ServiceCredentials:      f.s.ServiceCredentialSecrets(f.user.ID),
			Assets:                  domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{jira}},
		}}
		if err := f.s.PutRunnerTask(task); err != nil {
			t.Fatal(err)
		}
		stored, _ := f.s.RunnerTask(task.ID)
		if stored.Invocation.ServiceCredentialUserID != f.user.ID || stored.Invocation.ServiceCredentials != nil {
			t.Fatal("the queue must persist only the responsible user reference")
		}
		public, _ := json.Marshal(domain.PublicRunnerTask(task))
		if strings.Contains(string(public), secret) || strings.Contains(string(public), "serviceCredentialUserId") {
			t.Fatal("management responses exposed service credentials")
		}
		resp := requestWithHeaders(t, f.h, http.MethodPost, "/api/runners/tasks/claim", map[string]any{
			"availableRuntimes": []string{"mock"}, "noWait": true,
		}, map[string]string{"Authorization": "Bearer " + session})
		var claimed struct {
			Task domain.RunnerTask `json:"task"`
		}
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &claimed) != nil {
			t.Fatalf("claim: HTTP %d %s", resp.Code, resp.Body.String())
		}
		if claimed.Task.Invocation.ServiceCredentialUserID != 0 || strings.Contains(resp.Body.String(), other) {
			t.Fatalf("claim leaked the user id or an unneeded credential: %s", resp.Body.String())
		}
		stored, _ = f.s.RunnerTask(task.ID)
		if stored.Invocation.ServiceCredentials != nil {
			t.Fatal("hydrated credentials were written back into the queue")
		}
		return claimed.Task, resp.Result(), resp.Body.String()
	}

	task, resp, _ := claim(domain.RunnerVersionServiceCredentials, "service-credential-task")
	got := task.Invocation.ServiceCredentials["jira"]
	if resp.Header.Get("Cache-Control") != "no-store" || got.Secret != secret || got.Username != "alice" || len(task.Invocation.ServiceCredentials) != 1 {
		t.Fatalf("supporting runner got %+v", task.Invocation.ServiceCredentials)
	}

	if old, _, body := claim(domain.RunnerVersionUpstreamV046Sync, "service-credential-old"); old.Invocation.ServiceCredentials != nil || strings.Contains(body, secret) {
		t.Fatal("a runner without service credential support received them")
	}
}
