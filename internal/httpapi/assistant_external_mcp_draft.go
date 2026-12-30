package httpapi

import (
	"encoding/json"
	"errors"
	"strings"

	"agentflow/internal/domain"
)

// externalMCPDraftTool is the draft tool of an external MCP write held for
// a Bot sender's confirmation. Only the gateway creates these drafts.
const externalMCPDraftTool = "external_mcp_call"

type externalMCPDraftBody struct {
	Server    string         `json:"server"`
	Name      string         `json:"name,omitempty"`
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// externalMCPDraftCall rebuilds the held call. The server must still be an
// external MCP the user can reach in the project: confirming never widens
// what the sender could call directly, and never reaches platform tools.
func (h *assistantHandlers) externalMCPDraftCall(user domain.User, projectID string, d assistantDraft) (assistantMCPCall, error) {
	var body externalMCPDraftBody
	if json.Unmarshal(d.Body, &body) != nil || strings.TrimSpace(body.Server) == "" || strings.TrimSpace(body.Tool) == "" {
		return assistantMCPCall{}, errors.New("外部 MCP 草稿内容无效，没有执行")
	}
	if assistantPlatformServer(body.Server) {
		return assistantMCPCall{}, errors.New("外部 MCP 草稿不能调用平台工具")
	}
	if _, ok := h.lookupAssistantMCP(projectID, user.ID, body.Server); !ok {
		return assistantMCPCall{}, errors.New("这个外部 MCP 已删除或你已无权使用，没有执行")
	}
	return assistantMCPCall{Server: body.Server, Tool: body.Tool, Arguments: body.Arguments}, nil
}

// externalMCPDraftSummary names the server and tool, with the arguments the
// sender is confirming (hidden fields stay hidden).
func externalMCPDraftSummary(d assistantDraft) string {
	var body externalMCPDraftBody
	if json.Unmarshal(d.Body, &body) != nil {
		return "外部 MCP 写入"
	}
	line := "外部写入 " + firstNonEmpty(body.Name, body.Server) + " · " + body.Tool
	if len(body.Arguments) > 0 {
		raw, _ := json.Marshal(body.Arguments)
		shown, _ := redactNativeApprovalInputFields(raw, domain.User{})
		line += "：" + truncateRunes(string(shown), 300)
	}
	return line
}
