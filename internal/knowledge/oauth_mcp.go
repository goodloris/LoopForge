package knowledge

import (
	"context"
	"time"

	"agentflow/internal/domain"
)

// MCPOAuthToken is the result of a token exchange or refresh.
type MCPOAuthToken struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    *time.Time
}

// PrepareMCPOAuth discovers the authorization server of an MCP endpoint
// (RFC 9728 and RFC 8414) and registers a client for redirectURI (RFC 7591).
// It reuses the SSRF-guarded client of the knowledge connectors.
func PrepareMCPOAuth(ctx context.Context, endpoint, redirectURI, clientName string) (domain.ServiceOAuthClient, error) {
	resource, err := DiscoverProtectedResource(ctx, endpoint, ProbeWWWAuthenticate(ctx, endpoint))
	if err != nil {
		return domain.ServiceOAuthClient{}, err
	}
	server, err := DiscoverAuthServer(ctx, resource.AuthorizationServers[0])
	if err != nil {
		return domain.ServiceOAuthClient{}, err
	}
	if server.RegistrationEndpoint == "" {
		return domain.ServiceOAuthClient{}, errNoRegistration
	}
	reg, err := RegisterClient(ctx, server.RegistrationEndpoint, redirectURI, clientName)
	if err != nil {
		return domain.ServiceOAuthClient{}, err
	}
	return domain.ServiceOAuthClient{
		Resource: resource.Resource, AuthorizationEndpoint: server.AuthorizationEndpoint, TokenEndpoint: server.TokenEndpoint,
		ClientID: reg.ClientID, ClientSecret: reg.ClientSecret, AuthMethod: reg.TokenEndpointAuthMethod, RedirectURI: redirectURI,
	}, nil
}

type mcpOAuthError string

func (e mcpOAuthError) Error() string { return string(e) }

const errNoRegistration = mcpOAuthError("该 MCP 的授权服务器不支持动态客户端注册，无法自动接入")

// NewMCPOAuthPKCE returns an S256 code verifier and its challenge.
func NewMCPOAuthPKCE() (verifier, challenge string, err error) { return newPKCE() }

// ExchangeMCPOAuthCode trades an authorization code for tokens.
func ExchangeMCPOAuthCode(ctx context.Context, client domain.ServiceOAuthClient, code, verifier string) (MCPOAuthToken, error) {
	resp, err := exchangeToken(ctx, tokenRequest{
		TokenURL: client.TokenEndpoint, Code: code, RedirectURI: client.RedirectURI, CodeVerifier: verifier,
		ClientID: client.ClientID, ClientSecret: client.ClientSecret, AuthMethod: client.AuthMethod, Resource: client.Resource,
	})
	if err != nil {
		return MCPOAuthToken{}, err
	}
	return MCPOAuthToken{AccessToken: resp.AccessToken, RefreshToken: resp.RefreshToken, ExpiresAt: tokenExpiry(resp, time.Now())}, nil
}

// RefreshMCPOAuthToken uses a refresh token. A provider that does not rotate
// refresh tokens keeps the previous one.
func RefreshMCPOAuthToken(ctx context.Context, client domain.ServiceOAuthClient, refresh string) (MCPOAuthToken, error) {
	resp, err := refreshToken(ctx, tokenRequest{
		TokenURL: client.TokenEndpoint, RefreshToken: refresh,
		ClientID: client.ClientID, ClientSecret: client.ClientSecret, AuthMethod: client.AuthMethod, Resource: client.Resource,
	})
	if err != nil {
		return MCPOAuthToken{}, err
	}
	if resp.RefreshToken == "" {
		resp.RefreshToken = refresh
	}
	return MCPOAuthToken{AccessToken: resp.AccessToken, RefreshToken: resp.RefreshToken, ExpiresAt: tokenExpiry(resp, time.Now())}, nil
}
