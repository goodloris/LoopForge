package repo

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"agentflow/internal/domain"
)

// Member-visible variables and access notes are stored with the
// credential; only visible values are ever decrypted for cards.
func TestProjectCredentialVisibleValues(t *testing.T) {
	t.Setenv("AGENTFLOW_PROJECT_CREDENTIAL_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	st, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	ctx := t.Context()
	if err := st.PutProject(domain.Project{ID: "vis-proj", Name: "vis"}); err != nil {
		t.Fatal(err)
	}
	user, pw, secret := "admin", "demo-pw", "sk-live"
	input := domain.ProjectCredentialInput{Name: "demo", Kind: domain.ProjectCredentialEnvFile, Fields: []domain.ProjectCredentialVariableInput{
		{Name: "DEMO_USER", Value: &user}, {Name: "DEMO_PASSWORD", Value: &pw}, {Name: "API_KEY", Value: &secret},
	}, VisibleVariables: []string{"DEMO_PASSWORD", "DEMO_USER"}, AccessNotes: "  登录 {{DEMO_USER}} / {{DEMO_PASSWORD}}  "}
	meta, err := st.SaveProjectCredential(ctx, "vis-proj", "vis-1", true, input)
	if err != nil {
		t.Fatal(err)
	}
	// Visible names follow the variable order; notes are trimmed.
	if !slices.Equal(meta.VisibleVariables, []string{"DEMO_USER", "DEMO_PASSWORD"}) || meta.AccessNotes != "登录 {{DEMO_USER}} / {{DEMO_PASSWORD}}" {
		t.Fatalf("metadata = %+v", meta)
	}
	values, got, found, err := st.ProjectCredentialVisibleValues(ctx, "vis-proj", "vis-1")
	if err != nil || !found || got.AccessNotes != meta.AccessNotes || values["DEMO_PASSWORD"] != pw || values["DEMO_USER"] != user {
		t.Fatalf("visible = %v %+v %v %v", values, got, found, err)
	}
	if _, ok := values["API_KEY"]; ok {
		t.Fatal("a secret variable was returned as visible")
	}

	// Renaming a visible variable keeps it visible under the new name; an
	// update without visibleVariables makes every variable secret again.
	input.Fields = []domain.ProjectCredentialVariableInput{{Name: "DEMO_LOGIN", PreviousName: "DEMO_USER"}, {Name: "DEMO_PASSWORD"}, {Name: "API_KEY"}}
	input.VisibleVariables, input.AccessNotes = []string{"DEMO_LOGIN"}, "用 {{DEMO_LOGIN}}"
	if meta, err = st.SaveProjectCredential(ctx, "vis-proj", "vis-1", false, input); err != nil || !slices.Equal(meta.VisibleVariables, []string{"DEMO_LOGIN"}) {
		t.Fatalf("rename = %+v %v", meta, err)
	}
	if values, _, _, _ = st.ProjectCredentialVisibleValues(ctx, "vis-proj", "vis-1"); values["DEMO_LOGIN"] != user || len(values) != 1 {
		t.Fatalf("after rename = %v", values)
	}
	input.Fields = []domain.ProjectCredentialVariableInput{{Name: "DEMO_LOGIN"}, {Name: "DEMO_PASSWORD"}, {Name: "API_KEY"}}
	input.VisibleVariables, input.AccessNotes = nil, ""
	if meta, err = st.SaveProjectCredential(ctx, "vis-proj", "vis-1", false, input); err != nil || len(meta.VisibleVariables) != 0 || meta.VisibleVariables == nil {
		t.Fatalf("cleared = %+v %v", meta, err)
	}

	// Notes may only reference visible variables.
	input.AccessNotes = "{{API_KEY}}"
	if _, err := st.SaveProjectCredential(ctx, "vis-proj", "vis-1", false, input); err == nil || !strings.Contains(err.Error(), "成员可见") {
		t.Fatalf("secret reference accepted: %v", err)
	}
	if _, _, found, _ := st.ProjectCredentialVisibleValues(ctx, "other", "vis-1"); found {
		t.Fatal("credential found through another project")
	}
}
