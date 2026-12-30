package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/knowledge"
	"agentflow/internal/servicecred"
)

func TestServiceCredentialOAuthConnectRefreshAndReconnect(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	server := domain.MCPServerDefinition{ID: "metabase", Name: "metabase", Scope: "personal", OwnerUserID: f.user.ID, Transport: "http",
		URL: "https://metabase.example/api/metabase-mcp", AuthType: "credential", CredentialKind: "metabase",
		CredentialScheme: "oauth", CredentialScopes: "agent:content:read agent:query:run"}
	if err := f.s.PutMCPServer(server); err != nil {
		t.Fatal(err)
	}
	registered := 0
	mcpOAuthPrepare = func(_ context.Context, endpoint, redirectURI, _ string) (domain.ServiceOAuthClient, error) {
		registered++
		if endpoint != server.URL || !strings.HasSuffix(redirectURI, mcpOAuthCallbackPath) {
			t.Fatalf("prepare(%q, %q)", endpoint, redirectURI)
		}
		return domain.ServiceOAuthClient{AuthorizationEndpoint: "https://metabase.example/oauth/authorize", TokenEndpoint: "https://metabase.example/oauth/token",
			ClientID: "client-1", RedirectURI: redirectURI, Resource: server.URL}, nil
	}
	var verifier string
	mcpOAuthExchange = func(_ context.Context, client domain.ServiceOAuthClient, code, v string) (knowledge.MCPOAuthToken, error) {
		if code != "the-code" || client.ClientID != "client-1" {
			t.Fatalf("exchange(%q, %+v)", code, client)
		}
		verifier = v
		exp := time.Now().Add(time.Hour)
		return knowledge.MCPOAuthToken{AccessToken: "access-1", RefreshToken: "refresh-1", ExpiresAt: &exp}, nil
	}
	t.Cleanup(func() {
		mcpOAuthPrepare, mcpOAuthExchange, servicecred.Refresh = knowledge.PrepareMCPOAuth, knowledge.ExchangeMCPOAuthCode, knowledge.RefreshMCPOAuthToken
	})

	connect := func() url.Values {
		t.Helper()
		resp := cvBRequest(t, f, http.MethodPost, fmt.Sprintf("/api/users/%d/service-credentials/metabase/oauth", f.user.ID), map[string]any{"mcpId": "metabase"}, true)
		var out struct{ AuthorizeURL string }
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &out) != nil {
			t.Fatalf("connect: HTTP %d %s", resp.Code, resp.Body.String())
		}
		u, _ := url.Parse(out.AuthorizeURL)
		return u.Query()
	}
	q := connect()
	if q.Get("client_id") != "client-1" || q.Get("scope") != server.CredentialScopes || q.Get("code_challenge_method") != "S256" || q.Get("resource") != server.URL || q.Get("state") == "" {
		t.Fatalf("authorize query = %v", q)
	}
	if resp := cvBRequest(t, f, http.MethodGet, mcpOAuthCallbackPath+"?code=the-code&state="+url.QueryEscape(q.Get("state")+"x"), nil, true); resp.Code != http.StatusBadRequest {
		t.Fatalf("tampered state: HTTP %d", resp.Code)
	}
	if resp := cvBRequest(t, f, http.MethodGet, mcpOAuthCallbackPath+"?code=the-code&state="+url.QueryEscape(q.Get("state")), nil, true); resp.Code != http.StatusFound {
		t.Fatalf("callback: HTTP %d %s", resp.Code, resp.Body.String())
	}
	if verifier == "" {
		t.Fatal("PKCE verifier not sent")
	}
	list := cvBRequest(t, f, http.MethodGet, fmt.Sprintf("/api/users/%d/service-credentials", f.user.ID), nil, true).Body.String()
	if !strings.Contains(list, `"format":"oauth"`) || strings.Contains(list, "access-1") || strings.Contains(list, "refresh-1") {
		t.Fatalf("list = %s", list)
	}
	bound, err := bindAssistantMCP(f.s, server, f.user)
	if err != nil || bound.Headers["Authorization"] != "Bearer access-1" {
		t.Fatalf("bound = %v, %v", bound.Headers, err)
	}

	// Reconnecting reuses the registered client.
	connect()
	if registered != 1 {
		t.Fatalf("registered %d clients", registered)
	}

	// An expiring token is refreshed and saved.
	cred := f.s.ServiceCredentialSecrets(f.user.ID)["metabase"]
	past := time.Now().Add(-time.Minute)
	cred.ExpiresAt = &past
	if err := f.s.SaveServiceCredentialOAuth(f.user.ID, cred); err != nil {
		t.Fatal(err)
	}
	servicecred.Refresh = func(_ context.Context, client domain.ServiceOAuthClient, refresh string) (knowledge.MCPOAuthToken, error) {
		if refresh != "refresh-1" || client.ClientID != "client-1" {
			t.Fatalf("refresh(%+v, %q)", client, refresh)
		}
		exp := time.Now().Add(time.Hour)
		return knowledge.MCPOAuthToken{AccessToken: "access-2", RefreshToken: "refresh-2", ExpiresAt: &exp}, nil
	}
	if bound, err := bindAssistantMCP(f.s, server, f.user); err != nil || bound.Headers["Authorization"] != "Bearer access-2" {
		t.Fatalf("after refresh: %v, %v", bound.Headers, err)
	}
	if got := f.s.ServiceCredentialSecrets(f.user.ID)["metabase"]; got.Secret != "access-2" || got.OAuth.RefreshToken != "refresh-2" {
		t.Fatalf("refreshed token not saved: %+v", got)
	}

	// A failed refresh asks the user to reconnect instead of sending an expired token.
	cred = f.s.ServiceCredentialSecrets(f.user.ID)["metabase"]
	cred.ExpiresAt = &past
	_ = f.s.SaveServiceCredentialOAuth(f.user.ID, cred)
	servicecred.Refresh = func(context.Context, domain.ServiceOAuthClient, string) (knowledge.MCPOAuthToken, error) {
		return knowledge.MCPOAuthToken{}, fmt.Errorf("invalid_grant")
	}
	if _, err := bindAssistantMCP(f.s, server, f.user); err == nil || !strings.Contains(err.Error(), "重新连接") {
		t.Fatalf("expired credential bound: %v", err)
	}
	if fix := assistantCredentialProblem(func() string { _, err := bindAssistantMCP(f.s, server, f.user); return err.Error() }(), ""); fix == nil || fix.Field != "serviceCredential:metabase" {
		t.Fatalf("run card fix = %+v", fix)
	}
}
