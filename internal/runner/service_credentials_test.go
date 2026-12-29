package runner

import (
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

func TestInvocationMCPTargetBindsServiceCredentials(t *testing.T) {
	d := &Daemon{}
	jira := domain.MCPServerDefinition{ID: "jira", Name: "jira", Transport: "http", URL: "https://jira-mcp.example/mcp", AuthType: "credential", CredentialKind: "jira", CredentialScheme: "basic"}
	inv := &domain.RunnerInvocation{ServiceCredentials: map[string]domain.ServiceCredential{
		"jira": {Kind: "jira", Origin: "https://jira-mcp.example", Username: "u", Secret: "p"},
	}}
	bound, _, err := runtime.PrepareMCPServers(domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{jira}}, d.invocationMCPTarget(true, inv))
	if err != nil || bound.MCPServers[0].Headers["Authorization"] != "Basic dTpw" {
		t.Fatalf("bound = %v, %v", bound.MCPServers, err)
	}
	if _, _, err := runtime.PrepareMCPServers(domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{jira}}, d.invocationMCPTarget(true, &domain.RunnerInvocation{})); err == nil {
		t.Fatal("an agent invocation without the credential must fail")
	}
}
