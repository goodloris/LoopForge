package domain

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// MCP credential schemes. The scheme belongs to the MCP definition: it says
// how the platform turns a user's saved service credential into the
// Authorization header. Empty means bearer (the original behaviour).
const (
	MCPCredentialSchemeBearer = "bearer"
	MCPCredentialSchemeBasic  = "basic"
	// MCPCredentialSchemeOAuth: each user connects through the MCP server's
	// OAuth authorization (browser sign-in); the platform refreshes the token.
	MCPCredentialSchemeOAuth = "oauth"
)

// ServiceCredentialFormatOAuth marks a saved credential obtained through OAuth.
const ServiceCredentialFormatOAuth = "oauth"

var serviceCredentialKindPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ServiceCredential is one user's credential for an external service that
// HTTP MCP servers declare with AuthType "credential" and CredentialKind.
// Origin pins it to the MCP server it may be sent to, so a different MCP
// reusing the same kind cannot receive it. Secret is never returned by the
// HTTP API.
type ServiceCredential struct {
	Kind     string `json:"kind"`
	Origin   string `json:"origin"`
	Username string `json:"username,omitempty"`
	// Secret is the password or token; for OAuth it is the current access token.
	Secret string `json:"secret,omitempty"`
	// Format is "oauth" for a credential connected through OAuth.
	Format string `json:"format,omitempty"`
	// ExpiresAt is when an OAuth access token expires.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	UpdatedAt time.Time  `json:"updatedAt,omitempty"`
	// OAuth holds the refresh token and client registration. It never leaves
	// the platform: not in API responses, not sent to execution machines.
	OAuth *ServiceCredentialOAuth `json:"-"`
}

// ServiceOAuthClient is what the authorization code and refresh grants need
// for one MCP server: discovered endpoints and the registered client.
type ServiceOAuthClient struct {
	Resource              string `json:"res,omitempty"`
	AuthorizationEndpoint string `json:"ae"`
	TokenEndpoint         string `json:"te"`
	ClientID              string `json:"cid"`
	ClientSecret          string `json:"cs,omitempty"`
	AuthMethod            string `json:"am,omitempty"`
	RedirectURI           string `json:"ru"`
}

type ServiceCredentialOAuth struct {
	Client       ServiceOAuthClient `json:"client"`
	RefreshToken string             `json:"refresh,omitempty"`
}

// NormalizeServiceCredentialKind lowercases and checks a credential kind.
func NormalizeServiceCredentialKind(kind string) (string, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if !serviceCredentialKindPattern.MatchString(kind) {
		return "", fmt.Errorf("凭据名称只能包含小写字母、数字、点、下划线和连字符，最多 64 个字符")
	}
	return kind, nil
}

// ServiceOrigin reduces an http(s) URL to scheme://host[:port], lowercased and
// without the default port. Both the MCP URL and the saved credential go
// through it, so they compare equal exactly when they address the same server.
func ServiceOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("服务地址必须是 http(s):// 开头的完整地址，且不能包含用户名或密码")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("服务地址只支持 http 或 https")
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host, nil
}

// AuthorizationHeader renders the credential for scheme. Basic is the
// standard base64("username:secret") with no trailing newline.
func (c ServiceCredential) AuthorizationHeader(scheme string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "", MCPCredentialSchemeBearer:
		if c.Secret == "" {
			return "", fmt.Errorf("服务凭据 %q 缺少令牌：请在「个人设置 → 服务凭据」中补充", c.Kind)
		}
		return "Bearer " + c.Secret, nil
	case MCPCredentialSchemeBasic:
		if c.Username == "" || c.Secret == "" {
			return "", fmt.Errorf("服务凭据 %q 需要用户名和密码：请在「个人设置 → 服务凭据」中补充", c.Kind)
		}
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(c.Username+":"+c.Secret)), nil
	case MCPCredentialSchemeOAuth:
		if c.Secret == "" {
			return "", fmt.Errorf("服务凭据 %q 的授权已失效：请在「个人设置 → 服务凭据」重新连接", c.Kind)
		}
		return "Bearer " + c.Secret, nil
	default:
		return "", fmt.Errorf("不支持的凭据格式 %q", scheme)
	}
}

// NeededServiceCredentials keeps only the credentials that the given servers
// bind (AuthType "credential"), so an execution machine never receives a
// user's other service credentials. It returns nil when none is needed.
func NeededServiceCredentials(all map[string]ServiceCredential, servers ...[]MCPServerDefinition) map[string]ServiceCredential {
	var out map[string]ServiceCredential
	for _, list := range servers {
		for _, server := range list {
			if !strings.EqualFold(strings.TrimSpace(server.AuthType), "credential") {
				continue
			}
			kind := strings.ToLower(strings.TrimSpace(server.CredentialKind))
			if credential, ok := all[kind]; ok {
				if out == nil {
					out = map[string]ServiceCredential{}
				}
				out[kind] = credential
			}
		}
	}
	return out
}
