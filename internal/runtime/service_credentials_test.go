package runtime

import (
	"strings"
	"testing"

	"agentflow/internal/domain"
)

func TestBindServiceCredentialMCPHeaders(t *testing.T) {
	server := domain.MCPServerDefinition{ID: "j", Name: "jira", Transport: "http", URL: "https://jira.example:443/mcp", AuthType: "credential", CredentialKind: "jira", CredentialScheme: "basic"}
	service := map[string]domain.ServiceCredential{"jira": {Kind: "jira", Origin: "https://jira.example", Username: "u", Secret: "p"}}
	out, _, err := BindServiceCredentialMCPHeaders(domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{server}}, service, map[string]string{"jira": "extra"}, true)
	if err != nil || out.MCPServers[0].Headers["Authorization"] != "Basic dTpw" {
		t.Fatalf("basic: %v %v", out.MCPServers, err)
	}

	bearer := server
	bearer.CredentialScheme = ""
	service["jira"] = domain.ServiceCredential{Kind: "jira", Origin: "https://jira.example", Secret: "tok"}
	out, _, err = BindServiceCredentialMCPHeaders(domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{bearer}}, service, nil, true)
	if err != nil || out.MCPServers[0].Headers["Authorization"] != "Bearer tok" {
		t.Fatalf("bearer: %v %v", out.MCPServers, err)
	}

	elsewhere := bearer
	elsewhere.URL = "https://evil.example/mcp"
	_, _, err = BindServiceCredentialMCPHeaders(domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{elsewhere}}, service, map[string]string{"jira": "extra"}, true)
	if err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("origin mismatch must not bind (nor fall back to Extra): %v", err)
	}
	out, dropped, err := BindServiceCredentialMCPHeaders(domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{elsewhere}}, service, nil, false)
	if err != nil || len(out.MCPServers) != 0 || len(dropped) != 1 {
		t.Fatalf("optional mismatch should drop: %v %v %v", out.MCPServers, dropped, err)
	}

	// A basic server never falls back to a bearer-only deployment Extra entry.
	if _, _, err := BindServiceCredentialMCPHeaders(domain.AgentAssetBundle{MCPServers: []domain.MCPServerDefinition{server}}, nil, map[string]string{"jira": "extra"}, true); err == nil {
		t.Fatal("basic server bound an Extra token")
	}
}

func TestServiceOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Jira.Example/mcp":  "https://jira.example",
		"http://h:80/x":             "http://h",
		"http://127.0.0.1:8766/mcp": "http://127.0.0.1:8766",
		"https://[::1]:8443/":       "https://[::1]:8443",
	} {
		if got, err := domain.ServiceOrigin(raw); err != nil || got != want {
			t.Errorf("ServiceOrigin(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"jira.example", "ftp://h", "https://u:p@h"} {
		if _, err := domain.ServiceOrigin(raw); err == nil {
			t.Errorf("ServiceOrigin(%q) accepted", raw)
		}
	}
}
