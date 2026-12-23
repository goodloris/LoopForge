package httpapi

import (
	"fmt"
	"log"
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
	// access is the card's access block; nil when nothing is visible.
	access *domain.PreviewAccess
}

// previewAccess builds the access block from a credential's access notes
// and member-visible values. A reference to a variable that is no longer
// visible stays literal text.
func previewAccess(meta domain.ProjectCredential, values map[string]string) *domain.PreviewAccess {
	if len(meta.VisibleVariables) == 0 && strings.TrimSpace(meta.AccessNotes) == "" {
		return nil
	}
	out := &domain.PreviewAccess{Variables: []domain.PreviewAccessVariable{}}
	for _, name := range meta.VisibleVariables {
		if value, ok := values[name]; ok {
			out.Variables = append(out.Variables, domain.PreviewAccessVariable{Name: name, Value: value})
		}
	}
	for _, segment := range domain.ParseAccessNotes(meta.AccessNotes) {
		if value, ok := values[segment.Variable]; ok && segment.Variable != "" {
			out.Notes = append(out.Notes, domain.PreviewAccessSegment{Variable: segment.Variable, Value: value})
			continue
		}
		text := segment.Text
		if segment.Variable != "" {
			text = "{{" + segment.Variable + "}}"
		}
		out.Notes = append(out.Notes, domain.PreviewAccessSegment{Text: text})
	}
	return out
}

// expectedConversationCredential is the credential the conversation's
// next deploy of repositoryID injects: its own choice, none, or the
// repository default.
func (h *previewEnvHandlers) expectedConversationCredential(s domain.AssistantSession, repositoryID string) string {
	switch id := strings.TrimSpace(s.PreviewCredentialID); id {
	case domain.PreviewCredentialNone:
		return ""
	case "":
		if s.ProjectID == "" || !sessionSupportsProjectCredentials(s) {
			return ""
		}
		if r, ok := h.repo.Repository(repositoryID); ok && r.ProjectID == s.ProjectID {
			return strings.TrimSpace(r.PreviewCredentialID)
		}
		return ""
	default:
		return id
	}
}

// decorateCredentials fills the credential, access, deployer and staleness
// view fields, and CanOpen for ready environments (redactForOutsider
// clears access and CanOpen for callers who do not read the project).
// session is the conversation listing them, or nil: then only a credential
// edited after the deploy marks an environment stale.
func (h *previewEnvHandlers) decorateCredentials(c *gin.Context, items []domain.PreviewEnvironment, session *domain.AssistantSession) {
	creds := map[string]previewCredentialLookup{}
	names := map[int64]string{}
	for i := range items {
		env := &items[i]
		env.CanOpen = env.Status == domain.PreviewEnvReady
		if env.CredentialID != "" {
			key := env.ProjectID + "\x00" + env.CredentialID
			lookup, seen := creds[key]
			if !seen {
				values, meta, found, err := h.repo.ProjectCredentialVisibleValues(c.Request.Context(), env.ProjectID, env.CredentialID)
				if err != nil && found {
					// Metadata is still shown; the values are not.
					log.Printf("demo environment credential %s: %v", env.CredentialID, err)
					values = nil
				}
				lookup = previewCredentialLookup{meta: meta, found: found}
				if found && (err == nil || len(meta.VisibleVariables) == 0) {
					lookup.access = previewAccess(meta, values)
				}
				creds[key] = lookup
			}
			env.Credential = previewCredentialRef(env.CredentialID, lookup.meta, lookup.found)
			if env.Status != domain.PreviewEnvDestroyed && env.Status != domain.PreviewEnvDestroying {
				env.Access = lookup.access
			}
			if lookup.found && !env.DeployedAt.IsZero() && lookup.meta.UpdatedAt.After(env.DeployedAt) {
				env.CredentialStale = true
			}
		}
		if session != nil && env.ConversationID == session.ID && env.Status != domain.PreviewEnvDestroyed && env.CredentialID != h.expectedConversationCredential(*session, env.RepositoryID) {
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
// to inject, whether repository defaults apply (no choice made), or a
// message and HTTP status. Repository defaults are checked by the engine
// per repository.
func (h *previewEnvHandlers) conversationPreviewCredential(c *gin.Context, s domain.AssistantSession, userID int64) (string, bool, int, string) {
	id := strings.TrimSpace(s.PreviewCredentialID)
	switch id {
	case domain.PreviewCredentialNone:
		return "", false, 0, ""
	case "":
		return "", s.ProjectID != "" && sessionSupportsProjectCredentials(s), 0, ""
	}
	if !sessionSupportsProjectCredentials(s) || s.ProjectID == "" {
		return "", false, 409, "当前会话不能使用演示环境凭据，请在「演示」面板改为「不注入凭据」"
	}
	meta, found, err := h.repo.ProjectCredential(c.Request.Context(), s.ProjectID, id)
	if err != nil {
		return "", false, 500, "读取演示环境凭据失败"
	}
	if !found {
		return "", false, 409, "本对话选定的演示环境凭据已删除，请在「演示」面板重新选择"
	}
	if meta.Disabled {
		return "", false, 409, fmt.Sprintf("本对话选定的演示环境凭据「%s」已停用，请在「演示」面板重新选择", meta.Name)
	}
	if use, _ := h.projectCredentialAccess(c.Request, s.ProjectID, userID); !use {
		return "", false, 403, fmt.Sprintf("你无权使用本对话选定的演示环境凭据「%s」", meta.Name)
	}
	return id, false, 0, ""
}

// previewRepositoryCredential is a project repository's default demo
// environment credential, listed for the conversation's credential picker.
type previewRepositoryCredential struct {
	RepositoryID   string                       `json:"repositoryId"`
	RepositoryName string                       `json:"repositoryName"`
	Credential     *domain.PreviewCredentialRef `json:"credential"`
}

// repositoryCredentials lists the project's repositories that have a
// default demo environment credential.
func (h *previewEnvHandlers) repositoryCredentials(c *gin.Context, projectID string) []previewRepositoryCredential {
	var out []previewRepositoryCredential
	for _, r := range projectRepositories(h.repo.Repositories(), projectID) {
		id := strings.TrimSpace(r.PreviewCredentialID)
		if id == "" {
			continue
		}
		meta, found, err := h.repo.ProjectCredential(c.Request.Context(), projectID, id)
		out = append(out, previewRepositoryCredential{RepositoryID: r.ID, RepositoryName: r.Name, Credential: previewCredentialRef(id, meta, found && err == nil)})
	}
	return out
}
