package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"agentflow/internal/domain"
)

func TestBotExternalMCPWriteBecomesConfirmableDraft(t *testing.T) {
	for name, mode := range map[string]assistantExecMode{
		"confirm": {BotDrafts: true},
		"tiered":  {AutoWrite: true, ConfirmDangerous: true, BotDrafts: true},
	} {
		t.Run(name, func(t *testing.T) {
			h, owner, speaker, _, conv := sharedWorkbenchFixture(t)
			s, calls := mcpApprovalSession(t, h.repo, owner.ID, speaker, conv.ID, conv.ProjectID, "", domain.AssistantModePlatform)
			s.ExecMode, s.ChatSessionID = mode, "" // a Bot turn has no web approval card
			var request agentToolRPCRequest
			if err := json.Unmarshal([]byte(mcpApprovalWriteRequest), &request); err != nil {
				t.Fatal(err)
			}
			resp := (&agentToolGateway{deps: h.deps}).handleRPC(withAgentToolToken(context.Background(), s.Token), s, request)
			if raw, _ := json.Marshal(resp); !strings.Contains(string(raw), "没有执行") {
				t.Fatalf("held write reply = %s", raw)
			}
			select {
			case call := <-calls:
				t.Fatalf("upstream called before confirmation: %s", call)
			default:
			}
			drafts := s.takeExternalDrafts()
			if len(drafts) != 1 || drafts[0].Tool != externalMCPDraftTool {
				t.Fatalf("drafts = %+v", drafts)
			}
			if line := botDraftSummaryText(drafts[0]); !strings.Contains(line, "TAPD · proxy_execute_tool") || !strings.Contains(line, "approved title") || strings.Contains(line, "example value") {
				t.Fatalf("summary = %s", line)
			}
			applied := h.applyAssistantDrafts(context.Background(), speaker, conv.ProjectID, drafts)
			if len(applied) != 1 || !applied[0].Saved {
				t.Fatalf("confirmed draft not executed: %+v", applied)
			}
			if call := <-calls; !strings.Contains(string(call), "stories_update") {
				t.Fatalf("upstream call = %s", call)
			}
		})
	}
}

func TestExternalMCPDraftCannotReachPlatformOrBeAuthoredByModel(t *testing.T) {
	h, _, speaker, _, conv := sharedWorkbenchFixture(t)
	body, _ := json.Marshal(externalMCPDraftBody{Server: "agentflow", Tool: "issues_delete"})
	applied := h.applyAssistantDrafts(context.Background(), speaker, conv.ProjectID, []assistantDraft{{Tool: externalMCPDraftTool, Body: body}})
	if applied[0].Saved || applied[0].SaveError == "" {
		t.Fatalf("platform tool reached through external draft: %+v", applied[0])
	}
	if err := validateAssistantDraft(&assistantDraft{Tool: externalMCPDraftTool, Body: body}, conv.ProjectID); err == nil {
		t.Fatal("model-authored external MCP draft accepted")
	}
	if !mcpToolMayDestroy(nil) || !mcpToolMayDestroy(json.RawMessage(`{"readOnlyHint":false}`)) || mcpToolMayDestroy(json.RawMessage(`{"destructiveHint":false}`)) {
		t.Fatal("destructiveHint default must be true")
	}
}
