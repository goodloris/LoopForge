package httpapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/runtime"
)

// A rebuilt chat history must still start Kiro CLI: the prompt file lies in
// the conversation root next to kiro-system.md, so Docker sees it through the
// root mount and a runner receives it with the synchronized assets.
func TestAssistantKiroOversizedPromptUsesConversationFile(t *testing.T) {
	prompt := strings.Repeat("完整历史", 600<<10/12)
	for _, workspace := range []bool{false, true} {
		root := t.TempDir()
		config := filepath.Join(root, "mcp.json")
		if err := os.WriteFile(config, []byte(`{"mcpServers":{"agentflow_session":{"url":"http://127.0.0.1/mcp"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		inv, err := prepareAssistantAgentCLIInvocation(runtime.AgentCLIKiro, assistantEngineInvocationOpts{Root: root, Config: config, Prompt: prompt, SystemPrompt: "系统", SessionID: "s1", Workspace: workspace})
		if err != nil {
			t.Fatalf("workspace=%v: %v", workspace, err)
		}
		name := runtime.AgentCLIKiro + "-prompt.md"
		file := filepath.Join(root, name)
		referenced := false
		for _, arg := range inv.command.Argv {
			if !runtime.PromptFitsArgv(len(arg)) {
				t.Fatalf("workspace=%v: argv element of %d bytes", workspace, len(arg))
			}
			referenced = referenced || strings.Contains(arg, file)
		}
		if !referenced {
			t.Fatalf("workspace=%v: argv does not reference %s: %q", workspace, file, inv.command.Argv)
		}
		data, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(data), prompt) {
			t.Fatalf("workspace=%v: prompt file incomplete: %d bytes, %v", workspace, len(data), err)
		}
		if allowed, rewrite := runtime.ConversationAsset(name); !allowed || !rewrite {
			t.Fatalf("%s is not synchronized to an execution machine", name)
		}
		files, err := conversationInputFiles(root)
		if err != nil {
			t.Fatal(err)
		}
		synced := false
		for _, f := range files {
			synced = synced || (f.Path == name && f.Rewrite && string(f.Data) == string(data))
		}
		if !synced {
			t.Fatalf("workspace=%v: %s missing from the execution machine sync list", workspace, name)
		}
	}
}
