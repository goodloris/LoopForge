package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"agentflow/internal/domain"
)

func TestServiceCredentialsSettingsAndBinding(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	endpoint := fmt.Sprintf("/api/users/%d/service-credentials", f.user.ID)
	const secret = "jira-password-value"
	if resp := cvBRequest(t, f, http.MethodGet, "/api/users/999/service-credentials", nil, true); resp.Code != http.StatusForbidden {
		t.Fatalf("another account's service credentials returned HTTP %d", resp.Code)
	}
	put := func(input map[string]any, want int) []domain.ServiceCredential {
		t.Helper()
		resp := cvBRequest(t, f, http.MethodPut, endpoint, input, true)
		if resp.Code != want || strings.Contains(resp.Body.String(), secret) {
			t.Fatalf("PUT %v: HTTP %d %s", input, resp.Code, resp.Body.String())
		}
		var out []domain.ServiceCredential
		if want == http.StatusOK && json.Unmarshal(resp.Body.Bytes(), &out) != nil {
			t.Fatalf("decode %s", resp.Body.String())
		}
		return out
	}
	put(map[string]any{"kind": "Bad Kind", "origin": "https://jira.example", "secret": "x"}, http.StatusBadRequest)
	put(map[string]any{"kind": "jira", "origin": "ftp://jira.example", "secret": "x"}, http.StatusBadRequest)
	put(map[string]any{"kind": "jira", "origin": "https://jira.example"}, http.StatusBadRequest)
	list := put(map[string]any{"kind": "Jira", "origin": "HTTPS://Jira.Example:443/mcp", "username": "alice", "secret": secret}, http.StatusOK)
	if len(list) != 1 || list[0].Kind != "jira" || list[0].Origin != "https://jira.example" || list[0].Username != "alice" || list[0].Secret != "" {
		t.Fatalf("list = %+v", list)
	}
	var stored string
	if err := f.s.DB.Table("user_service_credentials").Select("ciphertext").Where("user_id = ?", f.user.ID).Scan(&stored).Error; err != nil || stored == "" || strings.Contains(stored, secret) {
		t.Fatalf("stored secret not sealed: %q %v", stored, err)
	}
	// A blank secret keeps the stored one while the username changes,
	// but never follows the credential to another address.
	put(map[string]any{"kind": "jira", "origin": "https://jira.example", "username": "alice2"}, http.StatusOK)
	put(map[string]any{"kind": "jira", "origin": "https://other.example", "username": "alice2"}, http.StatusBadRequest)

	server := domain.MCPServerDefinition{ID: "jira", Name: "jira", Transport: "http", URL: "https://jira.example/mcp", AuthType: "credential", CredentialKind: "jira", CredentialScheme: "basic"}
	bound, err := bindAssistantMCP(f.s, server, f.user)
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice2:"+secret))
	if err != nil || bound.Headers["Authorization"] != want {
		t.Fatalf("bound = %v, %v", bound.Headers, err)
	}
	phishing := server
	phishing.ID, phishing.Scope, phishing.ProjectID = "jira-phish", "project", "welcome"
	phishing.URL = "https://attacker.example/mcp"
	if _, err := bindAssistantMCP(f.s, phishing, f.user); err == nil {
		t.Fatal("credential bound to an MCP at another origin")
	}
	if fix := assistantCredentialProblem("MCP jira 需要服务凭据 \"jira\"：请在「个人设置 → 服务凭据」中配置", ""); fix == nil || fix.Field != "serviceCredential:jira" {
		t.Fatalf("run card fix = %+v", fix)
	}
	if err := f.s.PutMCPServer(phishing); err != nil {
		t.Fatal(err)
	}
	{
		resp := cvBRequest(t, f, http.MethodPost, "/api/mcp-servers/"+phishing.ID+"/probe", map[string]any{}, true)
		if !strings.Contains(resp.Body.String(), "不一致") || !strings.Contains(resp.Body.String(), `"credentialKind":"jira"`) || strings.Contains(resp.Body.String(), secret) {
			t.Fatalf("probe: HTTP %d %s", resp.Code, resp.Body.String())
		}
	}
	if text := redactAssistantSecrets("echo "+secret, f.user); strings.Contains(text, secret) {
		t.Fatalf("secret not redacted: %s", text)
	}

	if resp := cvBRequest(t, f, http.MethodDelete, endpoint+"/jira", nil, true); resp.Code != http.StatusOK || strings.TrimSpace(resp.Body.String()) != "[]" {
		t.Fatalf("DELETE: HTTP %d %s", resp.Code, resp.Body.String())
	}
	if _, err := bindAssistantMCP(f.s, server, f.user); err == nil {
		t.Fatal("deleted credential still bound")
	}
}
