package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"

	"github.com/gin-gonic/gin"
)

// TestRepositoryPreviewCredentialSetting: the project owner picks a default
// demo environment credential on a repository; other saves keep it, moving
// the repository clears it, and only an enabled credential of the
// repository's project is accepted. A conversation then lists it and may
// opt out with "none".
func TestRepositoryPreviewCredentialSetting(t *testing.T) {
	t.Setenv("AGENTFLOW_AUTH_REQUIRED", "true")
	t.Setenv("AGENTFLOW_PROJECT_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.PutUser(domain.User{LoginName: "rc-owner"}); err != nil {
		t.Fatal(err)
	}
	owner, _ := st.UserByLoginName("rc-owner")
	for _, id := range []string{"rc-proj", "rc-other"} {
		if err := st.PutProject(domain.Project{ID: id, Name: id, OwnerID: owner.ID}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ project, id string }{{"rc-proj", "rc-cred"}, {"rc-other", "rc-foreign"}} {
		if _, err := st.SaveProjectCredential(t.Context(), c.project, c.id, true, domain.ProjectCredentialInput{Name: c.id, Kind: domain.ProjectCredentialEnvFile, Dotenv: "DEMO_PASSWORD=x\n"}); err != nil {
			t.Fatal(err)
		}
	}
	eng := engine.New(st, runtime.NewManager(t.TempDir()))
	d := &deps{repo: st, engine: eng}
	h := &catalogHandlers{deps: d}
	save := func(body string) (int, string) {
		c, rec := workbenchContext(owner, http.MethodPut, "/api/repositories", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		h.repositories(c)
		return rec.Code, rec.Body.String()
	}
	stored := func() string {
		r, _ := st.Repository("rc-repo")
		return r.PreviewCredentialID
	}
	base := `"id":"rc-repo","name":"app","provider":"github","cloneUrl":"https://github.com/example/app.git"`
	if code, body := save(`{` + base + `,"projectId":"rc-proj","previewCredentialId":"rc-cred"}`); code != http.StatusOK || stored() != "rc-cred" {
		t.Fatalf("set = %d %s (%q)", code, body, stored())
	}
	if code, body := save(`{` + base + `,"projectId":"rc-proj","defaultBranch":"dev"}`); code != http.StatusOK || stored() != "rc-cred" {
		t.Fatalf("other save = %d %s (%q)", code, body, stored())
	}
	if code, _ := save(`{` + base + `,"projectId":"rc-proj","previewCredentialId":"rc-foreign"}`); code != http.StatusBadRequest || stored() != "rc-cred" {
		t.Fatalf("foreign credential = %d (%q)", code, stored())
	}

	// The conversation picker lists the default; "none" opts out of it.
	if err := st.PutAssistantSession(owner.ID, domain.AssistantSession{ID: "rc-conv", Title: "c", ProjectID: "rc-proj"}); err != nil {
		t.Fatal(err)
	}
	api := New(st, eng, tracker.NewService(), "", "")
	asst := &assistantHandlers{deps: d, api: api}
	ph := &previewEnvHandlers{deps: d, assistant: asst, runs: &runsHandlers{deps: d}}
	call := func(handler gin.HandlerFunc, method, body string) (int, string) {
		c, rec := workbenchContext(owner, method, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "id", Value: "rc-conv"}}
		handler(c)
		return rec.Code, rec.Body.String()
	}
	listMode := func() previewEnvList {
		_, body := call(ph.conversationEnvs, http.MethodGet, "")
		var out previewEnvList
		_ = json.Unmarshal([]byte(body), &out)
		return out
	}
	if got := listMode(); got.PreviewCredentialMode != "default" || len(got.RepositoryCredentials) != 1 || got.RepositoryCredentials[0].Credential.Name != "rc-cred" {
		t.Fatalf("default list = %+v", got)
	}
	conv, _ := st.AssistantSession(owner.ID, "rc-conv")
	c, _ := workbenchContext(owner, http.MethodPost, "/", bytes.NewBuffer(nil))
	if id, defaults, status, _ := ph.conversationPreviewCredential(c, conv, owner.ID); id != "" || !defaults || status != 0 {
		t.Fatalf("default deploy check = %q %v %d", id, defaults, status)
	}
	if code, body := call(asst.sessionPreviewCredential, http.MethodPut, `{"credentialId":"none"}`); code != http.StatusOK {
		t.Fatalf("choose none = %d %s", code, body)
	}
	if got := listMode(); got.PreviewCredentialMode != "none" {
		t.Fatalf("none list = %+v", got)
	}
	conv, _ = st.AssistantSession(owner.ID, "rc-conv")
	if id, defaults, status, _ := ph.conversationPreviewCredential(c, conv, owner.ID); id != "" || defaults || status != 0 {
		t.Fatalf("none deploy check = %q %v %d", id, defaults, status)
	}
	// Main Bot is told about repository defaults only when they apply.
	if note := asst.sessionPreviewCredentialNote(c, conv, "zh"); note != "" {
		t.Fatalf("none note = %q", note)
	}
	conv.PreviewCredentialID = ""
	if note := asst.sessionPreviewCredentialNote(c, conv, "zh"); !strings.Contains(note, "app：凭据「rc-cred」，变量 DEMO_PASSWORD") {
		t.Fatalf("default note = %q", note)
	}

	// Moving the repository to another project clears the default.
	if code, body := save(`{` + base + `,"projectId":"rc-other"}`); code != http.StatusOK || stored() != "" {
		t.Fatalf("move = %d %s (%q)", code, body, stored())
	}
}
