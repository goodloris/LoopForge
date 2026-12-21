package httpapi

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/locale"
	"agentflow/internal/repo"
	"github.com/gin-gonic/gin"
)

func sessionSupportsProjectCredentials(session domain.AssistantSession) bool {
	return !session.Shared && session.RunID == "" && session.Source != domain.AssistantSourceSOPDesigner
}

func (h *assistantHandlers) validateSessionProjectCredentials(c *gin.Context, session domain.AssistantSession, userID int64) bool {
	use, _ := h.projectCredentialAccess(c.Request, session.ProjectID, userID)
	if !sessionSupportsProjectCredentials(session) || (len(session.ProjectCredentialIDs) > 0 && !use) {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅有权限的普通项目会话可以绑定项目凭据"})
		return false
	}
	if _, err := h.repo.ProjectCredentialVariableNames(c.Request.Context(), session.ProjectID, session.ProjectCredentialIDs); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return false
	}
	return true
}

type assistantProjectCredentialNotes struct {
	initial string
	changes string
}

func (h *assistantHandlers) sessionProjectCredentialContext(c *gin.Context, session domain.AssistantSession, userID int64) (assistantProjectCredentialNotes, map[string]domain.AssistantProjectCredentialObservation, bool) {
	if !sessionSupportsProjectCredentials(session) {
		c.JSON(http.StatusForbidden, gin.H{"error": "当前会话不能使用项目凭据"})
		return assistantProjectCredentialNotes{}, nil, false
	}
	observedAt := time.Now().UTC()
	if use, _ := h.projectCredentialAccess(c.Request, session.ProjectID, userID); !use {
		observations := make(map[string]domain.AssistantProjectCredentialObservation, len(session.ProjectCredentialIDs))
		changed := false
		for _, id := range session.ProjectCredentialIDs {
			previous := session.ProjectCredentialObservations[id]
			changed = changed || previous.Status != domain.AssistantProjectCredentialAccessDenied
			previous.Status = domain.AssistantProjectCredentialAccessDenied
			previous.ObservedAt = observedAt
			observations[id] = previous
		}
		if !changed {
			return assistantProjectCredentialNotes{}, observations, true
		}
		return assistantProjectCredentialNotes{changes: "\n本轮无权使用已绑定的项目凭据。继续处理用户请求，仅在任务确实需要凭据时说明。\n"}, observations, true
	}
	items, err := h.repo.AvailableProjectCredentialMetadata(c.Request.Context(), session.ProjectID, session.ProjectCredentialIDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return assistantProjectCredentialNotes{}, nil, false
	}
	notes, observations := conversationProjectCredentialContext(session, items, observedAt)
	return notes, observations, true
}

func conversationProjectCredentialContext(session domain.AssistantSession, items []domain.ProjectCredential, observedAt time.Time) (assistantProjectCredentialNotes, map[string]domain.AssistantProjectCredentialObservation) {
	observations := make(map[string]domain.AssistantProjectCredentialObservation, len(session.ProjectCredentialIDs))
	var available, updated, unavailable []string
	changed := false
	for _, item := range items {
		previous, seen := session.ProjectCredentialObservations[item.ID]
		observations[item.ID] = domain.AssistantProjectCredentialObservation{
			Variables: item.Variables, UpdatedAt: item.UpdatedAt, ObservedAt: observedAt,
		}
		available = append(available, item.Variables...)
		changed = changed || !seen || previous.Status != domain.AssistantProjectCredentialAvailable
		if !previous.UpdatedAt.IsZero() && (!previous.UpdatedAt.Equal(item.UpdatedAt) || !slices.Equal(previous.Variables, item.Variables)) {
			changed = true
			updated = append(updated, item.Variables...)
			// Renamed variables from this binding may still be in the model's history.
			unavailable = append(unavailable, previous.Variables...)
		}
	}
	unknownBinding := false
	for _, id := range session.ProjectCredentialIDs {
		if _, ok := observations[id]; ok {
			continue
		}
		previous := session.ProjectCredentialObservations[id]
		if previous.Status != domain.AssistantProjectCredentialUnavailable {
			changed = true
			unavailable = append(unavailable, previous.Variables...)
			unknownBinding = unknownBinding || len(previous.Variables) == 0
		}
		previous.Status = domain.AssistantProjectCredentialUnavailable
		previous.ObservedAt = observedAt
		observations[id] = previous
	}
	var prompts assistantProjectCredentialNotes
	var notes []string
	if len(available) > 0 {
		slices.Sort(available)
		line := "项目凭据的环境变量为 " + strings.Join(available, "、") + "。需要时在项目工作区通过进程环境使用，以进程实际环境为准，避免输出值。"
		prompts.initial = "\n" + line + "\n"
		notes = append(notes, line)
	}
	if !changed {
		return prompts, observations
	}
	unavailable = slices.DeleteFunc(unavailable, func(name string) bool { return slices.Contains(available, name) })
	slices.Sort(updated)
	slices.Sort(unavailable)
	unavailable = slices.Compact(unavailable)
	if len(updated) > 0 {
		notes = append(notes, "项目凭据环境变量 "+strings.Join(updated, "、")+" 的配置已更新，请使用当前环境中的值。")
	}
	if len(unavailable) > 0 {
		notes = append(notes, "项目凭据环境变量 "+strings.Join(unavailable, "、")+" 本轮已不可用。")
	}
	if unknownBinding {
		notes = append(notes, "有已绑定的项目凭据本轮不可用。")
	}
	if len(updated) > 0 || len(unavailable) > 0 || unknownBinding {
		notes = append(notes, "继续处理用户请求，仅在任务确实需要不可用的凭据时说明。")
	}
	prompts.changes = "\n" + strings.Join(notes, "\n") + "\n"
	return prompts, observations
}

func (h *assistantHandlers) sessionProjectCredentials(c *gin.Context) {
	user, ok := h.requestUser(c.Request, true)
	if !ok || user.ID <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
		return
	}
	session, ok := h.repo.AssistantSession(user.ID, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
		return
	}
	var body struct {
		IDs []string `json:"projectCredentialIds"`
	}
	if !decode(c, &body) {
		return
	}
	if body.IDs == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提供 projectCredentialIds，空数组表示清除绑定"})
		return
	}
	session.ProjectCredentialIDs = body.IDs
	if !h.validateSessionProjectCredentials(c, session, user.ID) {
		return
	}
	if err := h.repo.SetAssistantSessionProjectCredentials(user.ID, session.ID, session.ProjectID, body.IDs); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	stored, _ := h.repo.AssistantSession(user.ID, session.ID)
	c.JSON(http.StatusOK, stored)
}

func (s *AgentToolSession) recordProjectCredentialValues(env map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, value := range env {
		if !slices.Contains(s.projectCredentialValues, value) {
			s.projectCredentialValues = append(s.projectCredentialValues, value)
		}
	}
}

func (s *AgentToolSession) projectSecrets() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.projectCredentialValues)
}

func maskProjectSecrets(text string, secrets []string) string {
	for _, value := range secrets {
		if value != "" {
			text = strings.ReplaceAll(text, value, "[redacted]")
		}
	}
	return text
}

// sessionPreviewCredential sets the project credential injected into the
// conversation's compose previews (docs/proposals/compose-preview-environments.md
// §10.3). Only the conversation's creator may choose it, among enabled
// credentials of the conversation's project they may use; an empty id
// injects none. Not an MCP operation: Main Bot cannot change it.
func (h *assistantHandlers) sessionPreviewCredential(c *gin.Context) {
	user, ok := h.requestUser(c.Request, true)
	if !ok || user.ID <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
		return
	}
	session, ok := h.repo.AssistantSession(user.ID, c.Param("id"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "会话不存在"})
		return
	}
	var body struct {
		CredentialID *string `json:"credentialId"`
	}
	if !decode(c, &body) {
		return
	}
	if body.CredentialID == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提供 credentialId：空字符串表示使用仓库默认凭据，none 表示不注入凭据"})
		return
	}
	id := strings.TrimSpace(*body.CredentialID)
	if id != "" && id != domain.PreviewCredentialNone {
		if !sessionSupportsProjectCredentials(session) || session.ProjectID == "" {
			c.JSON(http.StatusForbidden, gin.H{"error": "只有项目里的普通会话可以选择演示环境凭据"})
			return
		}
		if use, _ := h.projectCredentialAccess(c.Request, session.ProjectID, user.ID); !use {
			c.JSON(http.StatusForbidden, gin.H{"error": "你无权使用该项目的凭据"})
			return
		}
		meta, found, err := h.repo.ProjectCredential(c.Request.Context(), session.ProjectID, id)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取项目凭据失败"})
			return
		}
		if !found || meta.Disabled {
			c.JSON(http.StatusBadRequest, gin.H{"error": repo.ErrProjectCredentialUnavailable.Error()})
			return
		}
	}
	if err := h.repo.SetAssistantSessionPreviewCredential(user.ID, session.ID, session.ProjectID, id); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"previewCredentialId": id})
}

// previewCredentialNoteVariables caps the variable names listed in the
// preview credential note.
const previewCredentialNoteVariables = 50

// sessionPreviewCredentialNote tells Main Bot which credential the
// conversation's compose previews inject, so it writes the right ${VAR} in
// the compose file. Names only; empty without a usable choice.
func (h *assistantHandlers) sessionPreviewCredentialNote(c *gin.Context, session domain.AssistantSession, language locale.Language) string {
	if session.PreviewCredentialID == domain.PreviewCredentialNone || session.ProjectID == "" || !sessionSupportsProjectCredentials(session) {
		return ""
	}
	if session.PreviewCredentialID == "" {
		return h.repositoryPreviewCredentialNote(c, session.ProjectID, language)
	}
	meta, found, err := h.repo.ProjectCredential(c.Request.Context(), session.ProjectID, session.PreviewCredentialID)
	if err != nil {
		return ""
	}
	if !found || meta.Disabled {
		return language.Text("\n本对话选定的演示环境凭据已不可用，部署演示环境会失败；如需凭据，请用户在「演示」面板重新选择。\n",
			"\nThe demo environment credential chosen for this conversation is unavailable, so deploying a demo environment fails; ask the user to choose another in the 演示 (Demo) panel if one is needed.\n")
	}
	names := meta.Variables
	more := ""
	if len(names) > previewCredentialNoteVariables {
		more = language.Text(fmt.Sprintf(" 等（共 %d 个）", len(names)), fmt.Sprintf(" and more (%d in total)", len(names)))
		names = names[:previewCredentialNoteVariables]
	}
	return language.Text(
		fmt.Sprintf("\n演示环境凭据：部署演示环境时注入项目凭据「%s」，变量 %s%s。它们只进入演示环境的容器的环境并可在 compose 中用 ${VAR} 插值，不在工作区进程环境里；不要把值写进仓库、日志或页面。\n", meta.Name, strings.Join(names, "、"), more),
		fmt.Sprintf("\nDemo environment credential: deploying a demo environment injects the project credential %q with variables %s%s. They reach only the demo environment containers' environment and ${VAR} interpolation in the compose file, not the workspace processes; never write the values into the repository, logs or pages.\n", meta.Name, strings.Join(names, ", "), more),
	)
}

// repositoryPreviewCredentialNote tells Main Bot which default credential
// each project repository's demo environment injects, for a conversation
// left on the repository defaults. Names only; empty when no repository has
// a usable default.
func (h *assistantHandlers) repositoryPreviewCredentialNote(c *gin.Context, projectID string, language locale.Language) string {
	var lines []string
	for _, r := range projectRepositories(h.repo.Repositories(), projectID) {
		id := strings.TrimSpace(r.PreviewCredentialID)
		if id == "" {
			continue
		}
		meta, found, err := h.repo.ProjectCredential(c.Request.Context(), projectID, id)
		if err != nil || !found || meta.Disabled {
			continue
		}
		names := meta.Variables
		more := ""
		if len(names) > previewCredentialNoteVariables {
			more = language.Text(fmt.Sprintf(" 等（共 %d 个）", len(names)), fmt.Sprintf(" and more (%d in total)", len(names)))
			names = names[:previewCredentialNoteVariables]
		}
		lines = append(lines, language.Text(
			fmt.Sprintf("- %s：凭据「%s」，变量 %s%s", r.Name, meta.Name, strings.Join(names, "、"), more),
			fmt.Sprintf("- %s: credential %q, variables %s%s", r.Name, meta.Name, strings.Join(names, ", "), more),
		))
	}
	if len(lines) == 0 {
		return ""
	}
	return language.Text(
		"\n演示环境凭据：部署演示环境时按仓库注入项目凭据：\n"+strings.Join(lines, "\n")+"\n它们只进入演示环境的容器的环境并可在 compose 中用 ${VAR} 插值，不在工作区进程环境里；不要把值写进仓库、日志或页面。\n",
		"\nDemo environment credentials: deploying a demo environment injects a project credential per repository:\n"+strings.Join(lines, "\n")+"\nThey reach only the demo environment containers' environment and ${VAR} interpolation in the compose file, not the workspace processes; never write the values into the repository, logs or pages.\n",
	)
}
