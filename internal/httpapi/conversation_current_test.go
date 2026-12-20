package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"agentflow/internal/application"
	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/tracker"
)

// conversationCurrentTools are the operations whose path.id may be "current"
// (the conversation the call is made from). TestConversationCurrentToolsListed
// keeps it in step with the operation descriptions.
var conversationCurrentTools = []string{"preview_envs_list", "preview_envs_deploy"}

// Every operation that tells the model it accepts "current" is covered by
// TestConversationCurrentAcrossPaths.
func TestConversationCurrentToolsListed(t *testing.T) {
	for _, op := range application.PublicOperations() {
		if strings.Contains(op.Description, "or current") && !slices.Contains(conversationCurrentTools, op.Name) {
			t.Errorf("%s accepts current but is missing from conversationCurrentTools", op.Name)
		}
	}
	for _, name := range conversationCurrentTools {
		if _, ok := assistantPublicOperations[name]; !ok {
			t.Errorf("%s is not a public operation", name)
		}
	}
}

// One call reaches a conversation operation three ways: Main Bot calls the
// tool, the browser confirms a drafted call through /mcp (the conversation in
// X-AgentFlow-Chat-Session), or a client calls the HTTP route. Each way, with
// "current" or the real id, the operation sees the same conversation.
func TestConversationCurrentAcrossPaths(t *testing.T) {
	h, user, _ := chatSandboxFixture(t)
	const sessionID = "current-paths-chat"
	if err := h.repo.PutAssistantSession(user.ID, domain.AssistantSession{ID: sessionID, ProjectID: "workbench"}); err != nil {
		t.Fatal(err)
	}
	env := domain.PreviewEnvironment{ID: domain.PreviewEnvID(sessionID, "repo"), ProjectID: "workbench", ConversationID: sessionID, RepositoryID: "repo", Status: domain.PreviewEnvReady}
	if err := repo.SeedPreviewEnvironment(h.repo, env, ""); err != nil {
		t.Fatal(err)
	}
	api := New(h.repo, h.engine, tracker.NewService(), "", "")
	asst := &assistantHandlers{deps: h.deps, api: api}
	// What each tool answers once it found the conversation: the list shows
	// its environment; the deploy stops at the preview host, which this
	// instance does not configure.
	want := map[string]string{
		"preview_envs_list":   env.ID,
		"preview_envs_deploy": h.engine.ComposePreview().Problem(),
	}
	if want["preview_envs_deploy"] == "" {
		t.Fatal("the fixture configures a preview host; the deploy outcome needs another marker")
	}
	type path func(tool, id, conversation string) string
	paths := map[string]path{
		"main bot tool": func(tool, id, conversation string) string {
			ctx := withAssistantExecMode(withConversationSession(context.Background(), conversation), assistantExecMode{AutoWrite: true})
			text, err := asst.callAssistantPlatform(ctx, user, "workbench", assistantMCPCall{Tool: tool, Arguments: map[string]any{"path": map[string]any{"id": id}}})
			if err != nil {
				return err.Error()
			}
			return text
		},
		"confirmed draft (/mcp)": func(tool, id, conversation string) string {
			args, _ := json.Marshal(map[string]any{"path": map[string]any{"id": id}})
			body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + string(args) + `}}`
			c, rec := workbenchContext(user, http.MethodPost, "/mcp", bytes.NewBufferString(body))
			if conversation != "" {
				c.Request.Header.Set(chatSessionHeader, conversation)
			}
			api.ServeHTTP(rec, c.Request)
			return rec.Body.String()
		},
		"http route": func(tool, id, conversation string) string {
			op := assistantPublicOperations[tool]
			c, rec := workbenchContext(user, op.Method, strings.ReplaceAll(op.Path, "{id}", id), bytes.NewBuffer(nil))
			if conversation != "" {
				c.Request.Header.Set(chatSessionHeader, conversation)
			}
			api.ServeHTTP(rec, c.Request)
			return rec.Body.String()
		},
	}
	for _, tool := range conversationCurrentTools {
		for name, call := range paths {
			for _, id := range []string{"current", sessionID} {
				if out := call(tool, id, sessionID); !strings.Contains(out, want[tool]) || strings.Contains(out, "会话不存在") {
					t.Errorf("%s via %s with id %q = %s", tool, name, id, out)
				}
			}
			// The real id does not need the conversation context.
			if out := call(tool, sessionID, ""); !strings.Contains(out, want[tool]) {
				t.Errorf("%s via %s with the id and no conversation = %s", tool, name, out)
			}
			// "current" outside a conversation is refused, never guessed.
			if out := call(tool, "current", ""); strings.Contains(out, want[tool]) || !(strings.Contains(out, "会话不存在") || strings.Contains(out, "path.id")) {
				t.Errorf("%s via %s with current and no conversation = %s", tool, name, out)
			}
		}
		// Main Bot may also leave path.id empty.
		if out := paths["main bot tool"](tool, "", sessionID); !strings.Contains(out, want[tool]) {
			t.Errorf("%s via main bot tool with an empty id = %s", tool, out)
		}
	}
}
