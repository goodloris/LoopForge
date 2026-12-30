package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"agentflow/internal/domain"
	"agentflow/internal/repo"

	"github.com/gin-gonic/gin"
)

type serviceCredentialInput struct {
	Kind     string `json:"kind"`
	Origin   string `json:"origin"`
	Username string `json:"username"`
	Secret   string `json:"secret"`
}

// serviceCredentials lists, saves (PUT) or deletes the signed-in user's
// service credentials. Responses never contain secrets.
func (h *usersHandlers) serviceCredentials(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "valid user id is required"})
		return
	}
	if user, ok := h.requestUser(c.Request, false); !ok || user.ID != id {
		c.JSON(http.StatusForbidden, gin.H{"error": "只能管理当前登录用户的服务凭据"})
		return
	}
	switch c.Request.Method {
	case http.MethodPut:
		var input serviceCredentialInput
		if !decodeLimit(c, &input, 16<<10) {
			return
		}
		if _, err := domain.NormalizeServiceCredentialKind(input.Kind); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if _, err := domain.ServiceOrigin(input.Origin); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if _, err := h.repo.SaveServiceCredential(id, domain.ServiceCredential{Kind: input.Kind, Origin: input.Origin, Username: input.Username, Secret: input.Secret}); err != nil {
			respondServiceCredentialError(c, err)
			return
		}
	case http.MethodDelete:
		if _, err := domain.NormalizeServiceCredentialKind(c.Param("kind")); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := h.repo.DeleteServiceCredential(id, c.Param("kind")); err != nil {
			respondServiceCredentialError(c, err)
			return
		}
	}
	creds, err := h.repo.ServiceCredentials(id)
	if err != nil {
		respond(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, creds)
}

func respondServiceCredentialError(c *gin.Context, err error) {
	if errors.Is(err, repo.ErrCredentialKeyMissing) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "平台未配置凭据加密密钥，暂时无法保存服务凭据，请联系管理员", "code": "credential_key_missing"})
		return
	}
	if errors.Is(err, repo.ErrServiceCredentialSecretRequired) || errors.Is(err, repo.ErrServiceCredentialUsername) || errors.Is(err, repo.ErrServiceCredentialRebind) || errors.Is(err, repo.ErrServiceCredentialReconnect) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	respond(c, err)
}
