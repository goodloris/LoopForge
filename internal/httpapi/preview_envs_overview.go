package httpapi

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"

	"github.com/gin-gonic/gin"
)

// Global compose preview environment list (GET /api/preview-envs): every
// environment that still holds containers on the preview host, with what
// deployed it and the rule that will tear it down, so administrators and
// project members can find and clean up long-lived ones.

// Sources of a preview environment, as listed.
const (
	previewEnvSourceIssue        = "issue"
	previewEnvSourceConversation = "conversation"
	previewEnvSourceRun          = "run"
)

// previewEnvOverviewItem is one listed environment. ConversationTitle is only
// filled for the conversation's creator or a project-shared conversation.
type previewEnvOverviewItem struct {
	domain.PreviewEnvironment
	Source            string                  `json:"source"`
	Retention         engine.PreviewRetention `json:"retention"`
	ProjectName       string                  `json:"projectName,omitempty"`
	RepositoryName    string                  `json:"repositoryName,omitempty"`
	IssueTitle        string                  `json:"issueTitle,omitempty"`
	ConversationTitle string                  `json:"conversationTitle,omitempty"`
	ConversationOwner string                  `json:"conversationOwner,omitempty"`
	ConversationLive  bool                    `json:"conversationLive,omitempty"`
	CanDestroy        bool                    `json:"canDestroy"`
}

type previewEnvOverview struct {
	Enabled   bool   `json:"enabled"`
	Public    bool   `json:"public"`
	Reason    string `json:"reason,omitempty"`
	AdminUser string `json:"adminUser"`
	// ConversationTTLSeconds is how long a conversation environment lives
	// after its last deploy; 0 means as long as its conversation.
	ConversationTTLSeconds int64                    `json:"conversationTtlSeconds"`
	Items                  []previewEnvOverviewItem `json:"items"`
}

// all lists the live environments (not destroyed) the caller may read:
// platform administrators see every one, others those of projects they read
// and project-less ones of runs they are responsible for. Optional filters:
// projectId, source (issue, conversation, run) and rule (a retention rule).
// Newest deploy first.
func (h *previewEnvHandlers) all(c *gin.Context) {
	projectID := strings.TrimSpace(c.Query("projectId"))
	source := strings.TrimSpace(c.Query("source"))
	rule := strings.TrimSpace(c.Query("rule"))
	viewer, signedIn := h.requestUser(c.Request, true)
	var viewerID int64
	if signedIn && viewer != nil {
		viewerID = viewer.ID
	}

	projects := map[string]domain.Project{}
	project := func(id string) (domain.Project, bool) {
		if p, ok := projects[id]; ok {
			return p, p.ID != ""
		}
		p, _ := h.repo.Project(id)
		projects[id] = p
		return p, p.ID != ""
	}
	owners := map[int64]string{}
	ownerName := func(id int64) string {
		if name, ok := owners[id]; ok {
			return name
		}
		name := ""
		if u, ok := h.repo.User(id); ok {
			name = u.ChineseName
			if name == "" {
				name = u.LoginName
			}
		}
		owners[id] = name
		return name
	}
	repoNames := map[string]string{}
	repoName := func(id string) string {
		if name, ok := repoNames[id]; ok {
			return name
		}
		r, _ := h.repo.Repository(id)
		repoNames[id] = r.Name
		return r.Name
	}
	issueTitles := map[string]string{}
	issueTitle := func(id string) string {
		if title, ok := issueTitles[id]; ok {
			return title
		}
		issue, _ := h.repo.Issue(id)
		issueTitles[id] = issue.Title
		return issue.Title
	}
	admin := h.isPlatformAdmin(c.Request)

	items := []previewEnvOverviewItem{}
	for _, env := range h.repo.LivePreviewEnvironments() {
		if projectID != "" && env.ProjectID != projectID {
			continue
		}
		item := previewEnvOverviewItem{PreviewEnvironment: env, Source: previewEnvSourceRun}
		switch {
		case env.IssueID != "":
			item.Source = previewEnvSourceIssue
		case env.ConversationID != "":
			item.Source = previewEnvSourceConversation
		}
		if source != "" && item.Source != source {
			continue
		}
		// envReader once per environment: it gates the row, the password
		// and, for project-less environments, destroying.
		if !h.envReader(c, env) {
			continue
		}
		creator := false
		if env.ConversationID != "" {
			// Metadata only: never load the transcript for a list row.
			if s, ok := h.repo.AssistantSessionMetadata(env.ConversationID); ok {
				item.ConversationLive = !s.Archived
				item.ConversationOwner = ownerName(s.UserID)
				owns := viewerID > 0 && s.UserID == viewerID
				// conversationCreator: the creator of an unbound environment's conversation.
				creator = owns && env.IssueID == ""
				if owns || !authRequired() || (repo.ProjectSharedAssistantSession(s) && s.ProjectID == env.ProjectID) {
					item.ConversationTitle = s.Title
				}
			}
		}
		item.Retention = h.engine.PreviewRetentionOf(env, item.ConversationLive)
		if rule != "" && item.Retention.Rule != rule {
			continue
		}
		if p, ok := project(env.ProjectID); ok {
			item.ProjectName = p.Name
		}
		item.RepositoryName = repoName(env.RepositoryID)
		if env.IssueID != "" {
			item.IssueTitle = issueTitle(env.IssueID)
		}
		item.CanDestroy = h.canDestroy(c, env, creator, signedIn, admin, viewerID)
		items = append(items, item)
	}
	envs := make([]domain.PreviewEnvironment, len(items))
	for i := range items {
		envs[i] = items[i].PreviewEnvironment
	}
	h.decorateCredentials(c, envs, nil)
	for i := range items {
		items[i].PreviewEnvironment = envs[i]
	}
	sort.SliceStable(items, func(i, j int) bool {
		return previewOverviewTime(items[i].PreviewEnvironment).After(previewOverviewTime(items[j].PreviewEnvironment))
	})
	reason := h.engine.ComposePreview().Problem()
	c.JSON(http.StatusOK, previewEnvOverview{
		Enabled: reason == "", Public: reason == "" && h.publicOn(), Reason: reason, AdminUser: engine.PreviewAdminUser,
		ConversationTTLSeconds: int64(h.engine.ComposePreviewConversationTTL() / time.Second),
		Items:                  items,
	})
}

// canDestroy mirrors destroy's checks without answering the request, for an
// environment the caller already passed envReader on. creator is
// conversationCreator, computed from the conversation metadata the list
// already read. Like requireProjectWriter, service tokens (no request user)
// may destroy.
func (h *previewEnvHandlers) canDestroy(c *gin.Context, env domain.PreviewEnvironment, creator, signedIn, admin bool, userID int64) bool {
	if creator || env.ProjectID == "" {
		return true
	}
	if !authRequired() || !signedIn || admin {
		return true
	}
	return userID > 0 && h.projectWriterAllowed(c, env.ProjectID, userID)
}

func previewOverviewTime(env domain.PreviewEnvironment) time.Time {
	if !env.DeployedAt.IsZero() {
		return env.DeployedAt
	}
	return env.UpdatedAt
}
