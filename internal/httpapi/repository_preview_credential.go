package httpapi

import (
	"net/http"
	"strings"

	"agentflow/internal/domain"
	"github.com/gin-gonic/gin"
)

// applyRepositoryPreviewCredential sets v.PreviewCredentialID, the
// repository's default demo environment credential, from the request
// (nil keeps the stored value). A credential belongs to one project, so
// moving the repository to another project clears it. Choosing one needs
// use access to the project's credentials and an enabled credential of the
// repository's project. It answers the request and returns false on a
// refusal.
func (h *catalogHandlers) applyRepositoryPreviewCredential(c *gin.Context, v *domain.Repository, existing domain.Repository, exists bool, requested *string) bool {
	switch {
	case requested != nil:
		v.PreviewCredentialID = strings.TrimSpace(*requested)
	case exists && existing.ProjectID == v.ProjectID:
		v.PreviewCredentialID = existing.PreviewCredentialID
	default:
		v.PreviewCredentialID = ""
	}
	id := v.PreviewCredentialID
	unchanged := exists && id == existing.PreviewCredentialID && existing.ProjectID == v.ProjectID
	if id == "" || requested == nil || unchanged {
		return true
	}
	user, ok := h.requestUser(c.Request, true)
	if authRequired() && (!ok || user.ID <= 0) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录后选择演示环境凭据"})
		return false
	}
	if ok && user.ID > 0 {
		if use, _ := h.projectCredentialAccess(c.Request, v.ProjectID, user.ID); !use {
			c.JSON(http.StatusForbidden, gin.H{"error": "你无权使用该项目的凭据"})
			return false
		}
	}
	meta, found, err := h.repo.ProjectCredential(c.Request.Context(), v.ProjectID, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取项目凭据失败"})
		return false
	}
	if !found || meta.Disabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "演示环境凭据不存在、已停用或不属于仓库所在项目"})
		return false
	}
	return true
}
