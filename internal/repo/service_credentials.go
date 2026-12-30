package repo

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"agentflow/internal/domain"

	"gorm.io/gorm"
)

var (
	ErrServiceCredentialSecretRequired = errors.New("请填写密码或令牌")
	ErrServiceCredentialUsername       = errors.New("用户名不能包含冒号")
	// ErrServiceCredentialRebind keeps a stored secret from following an MCP
	// to a new address unless the user types it again.
	ErrServiceCredentialRebind = errors.New("MCP 地址变了，请重新输入密码或令牌后再保存")
	// ErrServiceCredentialReconnect: an OAuth credential is renewed by
	// connecting again, not by keeping a blank secret.
	ErrServiceCredentialReconnect = errors.New("这个凭据通过授权连接，请点「连接」重新授权")
)

func serviceCredentialAAD(userID int64, kind, origin, username, format string) string {
	aad := "service-credential|" + strconv.FormatInt(userID, 10) + "|" + kind + "|" + origin + "|" + username
	if format != "" {
		aad += "|" + format
	}
	return aad
}

// serviceOAuthPayload is the sealed value of an OAuth service credential.
type serviceOAuthPayload struct {
	Access string                        `json:"access"`
	OAuth  domain.ServiceCredentialOAuth `json:"oauth"`
}

// ServiceCredentials lists the user's service credentials without secrets.
func (r *UsersRepo) ServiceCredentials(userID int64) ([]domain.ServiceCredential, error) {
	var rows []serviceCredentialRow
	if err := r.DB.Omit("ciphertext").Where("user_id = ?", userID).Order("kind").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]domain.ServiceCredential, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.ServiceCredential{Kind: row.Kind, Origin: row.Origin, Username: row.Username, Format: row.Format, ExpiresAt: row.ExpiresAt, UpdatedAt: row.Updated})
	}
	return out, nil
}

// SaveServiceCredential creates or replaces the user's credential of
// input.Kind. An empty Secret keeps the stored one; because the seal binds the
// origin and username, the stored secret is opened and sealed again.
func (r *UsersRepo) SaveServiceCredential(userID int64, input domain.ServiceCredential) (domain.ServiceCredential, error) {
	kind, err := domain.NormalizeServiceCredentialKind(input.Kind)
	if err != nil {
		return domain.ServiceCredential{}, err
	}
	origin, err := domain.ServiceOrigin(input.Origin)
	if err != nil {
		return domain.ServiceCredential{}, err
	}
	username := strings.TrimSpace(input.Username)
	if strings.Contains(username, ":") {
		return domain.ServiceCredential{}, ErrServiceCredentialUsername
	}
	keyring := r.credentialKeyring()
	if keyring == nil {
		return domain.ServiceCredential{}, ErrCredentialKeyMissing
	}
	secret := input.Secret
	if secret == "" {
		existing, ok, err := r.serviceCredential(userID, kind)
		if err != nil {
			return domain.ServiceCredential{}, err
		}
		if !ok {
			return domain.ServiceCredential{}, ErrServiceCredentialSecretRequired
		}
		if existing.Format == domain.ServiceCredentialFormatOAuth {
			return domain.ServiceCredential{}, ErrServiceCredentialReconnect
		}
		if existing.Origin != origin {
			return domain.ServiceCredential{}, ErrServiceCredentialRebind
		}
		secret = existing.Secret
	}
	sealed, err := keyring.Seal([]byte(secret), serviceCredentialAAD(userID, kind, origin, username, ""))
	if err != nil {
		return domain.ServiceCredential{}, err
	}
	row := serviceCredentialRow{UserID: userID, Kind: kind, Origin: origin, Username: username, Secret: sealed, Updated: time.Now().UTC()}
	if err := r.DB.Save(&row).Error; err != nil {
		return domain.ServiceCredential{}, err
	}
	return domain.ServiceCredential{Kind: kind, Origin: origin, Username: username, UpdatedAt: row.Updated}, nil
}

// SaveServiceCredentialOAuth stores (or refreshes) an OAuth credential. The
// access token, refresh token and client registration are sealed together.
func (r *UsersRepo) SaveServiceCredentialOAuth(userID int64, credential domain.ServiceCredential) error {
	kind, err := domain.NormalizeServiceCredentialKind(credential.Kind)
	if err != nil {
		return err
	}
	origin, err := domain.ServiceOrigin(credential.Origin)
	if err != nil {
		return err
	}
	keyring := r.credentialKeyring()
	if keyring == nil {
		return ErrCredentialKeyMissing
	}
	payload := serviceOAuthPayload{Access: credential.Secret}
	if credential.OAuth != nil {
		payload.OAuth = *credential.OAuth
	}
	plain, _ := json.Marshal(payload)
	format := domain.ServiceCredentialFormatOAuth
	sealed, err := keyring.Seal(plain, serviceCredentialAAD(userID, kind, origin, "", format))
	if err != nil {
		return err
	}
	row := serviceCredentialRow{UserID: userID, Kind: kind, Origin: origin, Secret: sealed, Format: format, ExpiresAt: credential.ExpiresAt, Updated: time.Now().UTC()}
	return r.DB.Save(&row).Error
}

// SealMCPOAuthState and OpenMCPOAuthState protect the OAuth state parameter:
// it carries the PKCE verifier and client through the browser, so it must be
// confidential and bound to its purpose.
func (r *UsersRepo) SealMCPOAuthState(plain []byte) (string, error) {
	if r.credentialKeyring() == nil {
		return "", ErrCredentialKeyMissing
	}
	return r.credentialKeyring().Seal(plain, "mcp-oauth-state")
}

func (r *UsersRepo) OpenMCPOAuthState(sealed string) ([]byte, error) {
	if r.credentialKeyring() == nil {
		return nil, ErrCredentialKeyMissing
	}
	return r.credentialKeyring().Open(sealed, "mcp-oauth-state")
}

func (r *UsersRepo) DeleteServiceCredential(userID int64, kind string) error {
	kind, err := domain.NormalizeServiceCredentialKind(kind)
	if err != nil {
		return err
	}
	return r.DB.Where("user_id = ? AND kind = ?", userID, kind).Delete(&serviceCredentialRow{}).Error
}

// DeleteUserServiceCredentials removes every service credential of a user.
// ponytail: the platform has no user deletion yet; call this from it once it exists.
func (r *UsersRepo) DeleteUserServiceCredentials(userID int64) error {
	return r.DB.Where("user_id = ?", userID).Delete(&serviceCredentialRow{}).Error
}

// ServiceCredentialSecrets opens the user's credentials for binding into MCP
// headers. Rows that fail to open are skipped so the caller reports the
// credential as missing instead of sending a wrong one.
func (r *UsersRepo) ServiceCredentialSecrets(userID int64) map[string]domain.ServiceCredential {
	if userID <= 0 || r.credentialKeyring() == nil {
		return nil
	}
	var rows []serviceCredentialRow
	if err := r.DB.Where("user_id = ?", userID).Find(&rows).Error; err != nil {
		return nil
	}
	out := make(map[string]domain.ServiceCredential, len(rows))
	for _, row := range rows {
		if credential, err := r.openServiceCredential(row); err == nil {
			out[row.Kind] = credential
		}
	}
	return out
}

func (r *UsersRepo) serviceCredential(userID int64, kind string) (domain.ServiceCredential, bool, error) {
	var row serviceCredentialRow
	err := r.DB.Where("user_id = ? AND kind = ?", userID, kind).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.ServiceCredential{}, false, nil
	}
	if err != nil {
		return domain.ServiceCredential{}, false, err
	}
	credential, err := r.openServiceCredential(row)
	return credential, err == nil, err
}

func (r *UsersRepo) openServiceCredential(row serviceCredentialRow) (domain.ServiceCredential, error) {
	plain, err := r.credentialKeyring().Open(row.Secret, serviceCredentialAAD(row.UserID, row.Kind, row.Origin, row.Username, row.Format))
	if err != nil {
		return domain.ServiceCredential{}, err
	}
	out := domain.ServiceCredential{Kind: row.Kind, Origin: row.Origin, Username: row.Username, Format: row.Format, ExpiresAt: row.ExpiresAt, UpdatedAt: row.Updated}
	if row.Format != domain.ServiceCredentialFormatOAuth {
		out.Secret = string(plain)
		return out, nil
	}
	var payload serviceOAuthPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return domain.ServiceCredential{}, err
	}
	out.Secret, out.OAuth = payload.Access, &payload.OAuth
	return out, nil
}
