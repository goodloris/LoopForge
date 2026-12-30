package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/knowledge"
	"agentflow/internal/repo"

	"github.com/gin-gonic/gin"
)

const mcpOAuthCallbackPath = "/api/mcp-oauth/callback"

// Replaced in tests.
var (
	mcpOAuthPrepare  = knowledge.PrepareMCPOAuth
	mcpOAuthExchange = knowledge.ExchangeMCPOAuthCode
)

// mcpOAuthState travels sealed through the browser (repo.SealMCPOAuthState):
// it binds the callback to the user, credential and MCP origin, and carries
// the PKCE verifier and the registered client, so no server-side session is
// needed and any replica can finish the flow.
type mcpOAuthState struct {
	UserID   int64                     `json:"u"`
	Kind     string                    `json:"k"`
	Origin   string                    `json:"o"`
	Verifier string                    `json:"v"`
	Client   domain.ServiceOAuthClient `json:"c"`
	Expires  int64                     `json:"e"`
}

// connectServiceCredentialOAuth starts the OAuth connection of the signed-in
// user's service credential for one credential-authenticated MCP server and
// returns the authorization URL to open.
func (h *usersHandlers) connectServiceCredentialOAuth(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	user, ok := h.requestUser(c.Request, false)
	if err != nil || !ok || user.ID != id {
		c.JSON(http.StatusForbidden, gin.H{"error": "只能管理当前登录用户的服务凭据"})
		return
	}
	var input struct {
		MCPID string `json:"mcpId"`
	}
	if !decodeLimit(c, &input, 4<<10) {
		return
	}
	kind, err := domain.NormalizeServiceCredentialKind(c.Param("kind"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	server, ok := h.oauthMCPServer(c.Request, user.ID, strings.TrimSpace(input.MCPID), kind)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "找不到使用这个凭据名称、凭据格式为 OAuth 的 MCP"})
		return
	}
	origin, err := domain.ServiceOrigin(server.URL)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	redirectURI := h.publicBaseURL(c.Request) + mcpOAuthCallbackPath
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	client, reused := domain.ServiceOAuthClient{}, false
	// Reconnecting reuses the registered client instead of registering anew.
	if existing, found := h.repo.ServiceCredentialSecrets(user.ID)[kind]; found && existing.OAuth != nil && existing.Origin == origin && existing.OAuth.Client.RedirectURI == redirectURI && existing.OAuth.Client.ClientID != "" {
		client, reused = existing.OAuth.Client, true
	}
	if !reused {
		if client, err = mcpOAuthPrepare(ctx, server.URL, redirectURI, "Loopool"); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "无法接入该 MCP 的 OAuth 授权：" + err.Error()})
			return
		}
	}
	verifier, challenge, err := knowledge.NewMCPOAuthPKCE()
	if err != nil {
		respond(c, err)
		return
	}
	plain, _ := json.Marshal(mcpOAuthState{UserID: user.ID, Kind: kind, Origin: origin, Verifier: verifier, Client: client, Expires: time.Now().Add(10 * time.Minute).Unix()})
	state, err := h.repo.SealMCPOAuthState(plain)
	if err != nil {
		respondServiceCredentialError(c, err)
		return
	}
	query := url.Values{"response_type": {"code"}, "client_id": {client.ClientID}, "redirect_uri": {redirectURI}, "state": {state},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	if scopes := strings.TrimSpace(server.CredentialScopes); scopes != "" {
		query.Set("scope", scopes)
	}
	if client.Resource != "" {
		query.Set("resource", client.Resource)
	}
	sep := "?"
	if strings.Contains(client.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"authorizeUrl": client.AuthorizationEndpoint + sep + query.Encode()})
}

// mcpOAuthCallback finishes the connection: it checks that the browser that
// returns belongs to the user who started it, exchanges the code and stores
// the tokens.
func (h *usersHandlers) mcpOAuthCallback(c *gin.Context) {
	fail := func(status int, message string) {
		c.Data(status, "text/html; charset=utf-8", []byte("<!doctype html><meta charset=utf-8><title>服务凭据连接失败</title><h1>服务凭据连接失败</h1><p>"+html.EscapeString(message)+"</p><p><a href='/#/settings'>返回个人配置</a></p>"))
	}
	plain, err := h.repo.OpenMCPOAuthState(c.Query("state"))
	var state mcpOAuthState
	if err != nil || json.Unmarshal(plain, &state) != nil || time.Now().Unix() > state.Expires {
		fail(http.StatusBadRequest, "授权链接已失效，请回到个人配置重新点「连接」。")
		return
	}
	if user, ok := h.requestUser(c.Request, false); !ok || user.ID != state.UserID {
		fail(http.StatusForbidden, "请在发起连接的浏览器中、用同一个平台账号完成授权。")
		return
	}
	if e := strings.TrimSpace(c.Query("error")); e != "" {
		fail(http.StatusBadRequest, "授权未完成："+firstNonBlank(c.Query("error_description"), e))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	token, err := mcpOAuthExchange(ctx, state.Client, c.Query("code"), state.Verifier)
	if err != nil || token.AccessToken == "" {
		message := "换取访问令牌失败"
		if err != nil {
			message += "：" + err.Error()
		}
		fail(http.StatusBadGateway, message)
		return
	}
	credential := domain.ServiceCredential{Kind: state.Kind, Origin: state.Origin, Secret: token.AccessToken, ExpiresAt: token.ExpiresAt,
		OAuth: &domain.ServiceCredentialOAuth{Client: state.Client, RefreshToken: token.RefreshToken}}
	if err := h.repo.SaveServiceCredentialOAuth(state.UserID, credential); err != nil {
		if errors.Is(err, repo.ErrCredentialKeyMissing) {
			fail(http.StatusServiceUnavailable, "平台未配置凭据加密密钥，请联系管理员。")
			return
		}
		fail(http.StatusInternalServerError, "保存凭据失败。")
		return
	}
	c.Redirect(http.StatusFound, "/#/settings")
}

// oauthMCPServer finds an OAuth credential MCP the user may see. With an
// explicit id it must match; otherwise the first one declaring the kind.
func (h *usersHandlers) oauthMCPServer(r *http.Request, userID int64, id, kind string) (domain.MCPServerDefinition, bool) {
	allowed, _ := h.visibleProjectIDSet(r)
	for _, server := range visibleMCPServersForUser(h.visibleProjectMCPServers(r, h.repo.MCPServers()), userID, allowed) {
		if id != "" && server.ID != id {
			continue
		}
		if server.Transport == "http" && strings.EqualFold(server.AuthType, "credential") &&
			strings.EqualFold(server.CredentialScheme, domain.MCPCredentialSchemeOAuth) && strings.EqualFold(strings.TrimSpace(server.CredentialKind), kind) {
			return server, true
		}
	}
	return domain.MCPServerDefinition{}, false
}

// publicBaseURL is where the browser reaches the platform: the address set
// in 平台管理, then AGENTFLOW_PUBLIC_URL, then the request's own origin.
func (h *usersHandlers) publicBaseURL(r *http.Request) string {
	if stored := strings.TrimRight(strings.TrimSpace(h.repo.PlatformSettings().PublicURL), "/"); stored != "" {
		return stored
	}
	if env := strings.TrimRight(strings.TrimSpace(os.Getenv("AGENTFLOW_PUBLIC_URL")), "/"); env != "" {
		return env
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
