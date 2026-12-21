package httpapi

import (
	"fmt"
	"strings"

	"agentflow/internal/domain"
	"github.com/gin-gonic/gin"
)

// Project credentials injected into compose previews
// (docs/proposals/compose-preview-environments.md §10): the conversation's
// choice, its check when a deploy starts, and the metadata shown with each
// environment. Values never leave the claim loop.

// previewCredentialRef is the credential's metadata for a preview card; a
// credential that no longer exists is shown as deleted.
func previewCredentialRef(id string, meta domain.ProjectCredential, found bool) *domain.PreviewCredentialRef {
	if id == "" {
		return nil
	}
	if !found {
		return &domain.PreviewCredentialRef{ID: id, Name: "已删除的凭据", Deleted: true, Variables: []string{}}
	}
	variables := meta.Variables
	if variables == nil {
		variables = []string{}
	}
	return &domain.PreviewCredentialRef{ID: meta.ID, Name: meta.Name, Kind: meta.Kind, Variables: variables, Disabled: meta.Disabled}
}

type previewCredentialLookup struct {
	meta  domain.ProjectCredential
	found bool
}

// decorateCredentials fills the credential, deployer and staleness view
// fields. session is the conversation listing them, or nil: then only a
// credential edited after the deploy marks an environment stale.
func (h *previewEnvHandlers) decorateCredentials(c *gin.Context, items []domain.PreviewEnvironment, session *domain.AssistantSession) {
	creds := map[string]previewCredentialLookup{}
	names := map[int64]string{}
	for i := range items {
		env := &items[i]
		if env.CredentialID != "" {
			key := env.ProjectID + "\x00" + env.CredentialID
			lookup, seen := creds[key]
			if !seen {
				meta, found, err := h.repo.ProjectCredential(c.Request.Context(), env.ProjectID, env.CredentialID)
				lookup = previewCredentialLookup{meta: meta, found: found && err == nil}
				creds[key] = lookup
			}
			env.Credential = previewCredentialRef(env.CredentialID, lookup.meta, lookup.found)
			if lookup.found && !env.DeployedAt.IsZero() && lookup.meta.UpdatedAt.After(env.DeployedAt) {
				env.CredentialStale = true
			}
		}
		if session != nil && env.ConversationID == session.ID && env.Status != domain.PreviewEnvDestroyed && env.CredentialID != session.PreviewCredentialID {
			env.CredentialStale = true
		}
		if env.DeployedBy > 0 {
			name, seen := names[env.DeployedBy]
			if !seen {
				if user, ok := h.repo.User(env.DeployedBy); ok {
					name = strings.TrimSpace(user.ChineseName)
					if name == "" {
						name = user.LoginName
					}
				}
				names[env.DeployedBy] = name
			}
			env.DeployedByName = name
		}
	}
}

// conversationPreviewCredential checks the conversation's preview credential
// for the user starting a deploy: it must belong to the conversation's
// project, be enabled, and the requester (who may not be the creator) must
// be allowed to use the project's credentials. It returns the credential id
// to inject, or a message and HTTP status.
func (h *previewEnvHandlers) conversationPreviewCredential(c *gin.Context, s domain.AssistantSession, userID int64) (string, int, string) {
	id := strings.TrimSpace(s.PreviewCredentialID)
	if id == "" {
		return "", 0, ""
	}
	if !sessionSupportsProjectCredentials(s) || s.ProjectID == "" {
		return "", 409, "当前会话不能使用演示环境凭据，请在「演示」面板改为「不注入凭据」"
	}
	meta, found, err := h.repo.ProjectCredential(c.Request.Context(), s.ProjectID, id)
	if err != nil {
		return "", 500, "读取演示环境凭据失败"
	}
	if !found {
		return "", 409, "本对话选定的演示环境凭据已删除，请在「演示」面板重新选择"
	}
	if meta.Disabled {
		return "", 409, fmt.Sprintf("本对话选定的演示环境凭据「%s」已停用，请在「演示」面板重新选择", meta.Name)
	}
	if use, _ := h.projectCredentialAccess(c.Request, s.ProjectID, userID); !use {
		return "", 403, fmt.Sprintf("你无权使用本对话选定的演示环境凭据「%s」", meta.Name)
	}
	return id, 0, ""
}
