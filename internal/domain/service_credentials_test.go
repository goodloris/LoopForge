package domain

import "testing"

func TestNeededServiceCredentials(t *testing.T) {
	all := map[string]ServiceCredential{"jira": {Kind: "jira"}, "wiki": {Kind: "wiki"}}
	servers := []MCPServerDefinition{
		{AuthType: "credential", CredentialKind: "Jira"},
		{AuthType: "github-token", CredentialKind: "wiki"},
		{AuthType: "credential", CredentialKind: "missing"},
	}
	got := NeededServiceCredentials(all, servers, nil)
	if len(got) != 1 || got["jira"].Kind != "jira" {
		t.Fatalf("got %v", got)
	}
	if NeededServiceCredentials(all, []MCPServerDefinition{{Name: "plain"}}) != nil {
		t.Fatal("no credential MCP must send nothing")
	}
}
