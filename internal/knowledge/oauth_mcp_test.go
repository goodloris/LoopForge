package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMCPOAuthPrepareExchangeRefresh(t *testing.T) {
	oauthAllowLoopbackForTest = true
	t.Cleanup(func() { oauthAllowLoopbackForTest = false })
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp", resource_metadata="`+base+`/.well-known/oauth-protected-resource/api/mcp"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/api/mcp", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": base + "/api/mcp", "authorization_servers": []string{base}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": base, "authorization_endpoint": base + "/oauth/authorize",
			"token_endpoint": base + "/oauth/token", "registration_endpoint": base + "/oauth/register"})
	})
	mux.HandleFunc("/oauth/register", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "cid", "token_endpoint_auth_method": "none"})
	})
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if r.Form.Get("code") != "c" || r.Form.Get("code_verifier") != "v" || r.Form.Get("client_id") != "cid" || r.Form.Get("resource") != base+"/api/mcp" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "a1", "refresh_token": "r1", "expires_in": 3600})
		case "refresh_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "a2", "expires_in": 3600})
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	base = srv.URL
	ctx := context.Background()
	client, err := PrepareMCPOAuth(ctx, base+"/api/mcp", "https://loopool.example/api/mcp-oauth/callback", "Loopool")
	if err != nil || client.ClientID != "cid" || client.TokenEndpoint != base+"/oauth/token" || client.Resource != base+"/api/mcp" {
		t.Fatalf("prepare = %+v, %v", client, err)
	}
	token, err := ExchangeMCPOAuthCode(ctx, client, "c", "v")
	if err != nil || token.AccessToken != "a1" || token.RefreshToken != "r1" || token.ExpiresAt == nil {
		t.Fatalf("exchange = %+v, %v", token, err)
	}
	token, err = RefreshMCPOAuthToken(ctx, client, "r1")
	if err != nil || token.AccessToken != "a2" || token.RefreshToken != "r1" {
		t.Fatalf("refresh kept refresh token? %+v, %v", token, err)
	}
}
