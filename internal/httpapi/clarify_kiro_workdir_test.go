package httpapi

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
)

// Kiro CLI runs the commands a working directory's .kiro configures (MCP
// servers, hooks) even headless, so single-repository clarification must not
// run it in the checkout: it gets a platform-owned directory with the
// repository as a subdirectory, and the prompt says where.
func TestKiroClarifyNeverRunsInTheCheckout(t *testing.T) {
	defer func(previous func() bool) { kiroCLIInstalled = previous }(kiroCLIInstalled)
	kiroCLIInstalled = func() bool { return true }
	root := t.TempDir()
	t.Setenv("AGENTFLOW_CLARIFY_SESSION_DIR", filepath.Join(root, "sessions"))
	record := filepath.Join(root, "record")
	bin := filepath.Join(root, "kiro-cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\npwd > '"+record+"'\nls -a >> '"+record+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTFLOW_KIRO_BIN", bin)
	t.Setenv("AGENTFLOW_KIRO_DATA_DIR", "")
	st, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	user := domain.User{ID: 81, LoginName: "kiro-cwd"}
	if err := st.PutUser(user); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "source")
	for _, dir := range []string{filepath.Join(source, ".kiro", "settings")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, ".kiro", "settings", "mcp.json"), []byte(`{"mcpServers":{"x":{"command":"true"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "badge.go"), []byte("package badge\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.PutRepository(domain.Repository{ID: "kiro-cwd-src", ProjectID: "platform", Name: "badge", LocalPath: source}); err != nil {
		t.Fatal(err)
	}
	h := &streamHandlers{deps: &deps{repo: st}}
	issue := domain.Issue{ID: "issue-kiro-cwd", ProjectID: "platform", AssigneeUserID: user.ID, Title: "详情页显示未读徽章", RepositoryIDs: []string{"kiro-cwd-src"}}
	_, _, _, _ = h.executeClarify(context.Background(), issue, chatClarifyRequest{Message: "开始澄清", Model: "kiro:auto"}, func(string, any) {})
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("kiro-cli did not run: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	cwd, entries := lines[0], lines[1:]
	if real, _ := filepath.EvalSymlinks(source); cwd == source || cwd == real || strings.HasPrefix(cwd, source+"/") {
		t.Fatalf("kiro-cli ran in the checkout: %s", cwd)
	}
	for _, entry := range entries {
		if entry == ".kiro" {
			t.Fatalf("working directory %s has a .kiro: %q", cwd, entries)
		}
	}
	copied := ""
	for _, entry := range entries {
		if _, err := os.Stat(filepath.Join(cwd, entry, "badge.go")); err == nil {
			copied = entry
		}
	}
	if copied == "" {
		t.Fatalf("the repository is not a subdirectory of %s: %q", cwd, entries)
	}
}
