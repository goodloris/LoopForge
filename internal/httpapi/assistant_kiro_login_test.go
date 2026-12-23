package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

const kiroLoginExpiredStderr = "Error: Auth refresh callback failed: Internal error: You are not logged in. Please log in with `kiro-cli login`. (code -32000)"

// fakeExpiringKiroCLI installs a kiro-cli that fails the first `fails` runs
// the way kiro-cli 3.4.0 did when its login copy could not be refreshed, and
// answers later runs. It returns the file collecting one byte per run.
func fakeExpiringKiroCLI(t *testing.T, fails int) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	final, _ := json.Marshal(map[string]any{"type": "runFinished", "data": map[string]any{"sessionId": "sess_expiring", "status": "success", "stopReason": "end_turn", "finalText": "已完成"}})
	script := `#!/bin/sh
printf x >> '` + runs + `'
n=$(wc -c < '` + runs + `')
if [ "$n" -le ` + string(rune('0'+fails)) + ` ]; then
  printf '%s\n' '{"type":"runStarted","data":{"payloadSchema":"acp","engine":"v3"}}'
  echo '` + kiroLoginExpiredStderr + `' >&2
  exit 1
fi
printf '%s\n' '` + string(final) + `'
`
	bin := filepath.Join(dir, "kiro-cli")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTFLOW_KIRO_BIN", bin)
	t.Setenv("AGENTFLOW_KIRO_DATA_DIR", "")
	return runs
}

func kiroChatTurn(t *testing.T, h *assistantHandlers, user domain.User, id string) (int, string) {
	t.Helper()
	body, _ := json.Marshal(assistantRequest{ProjectID: "workbench", SessionID: id, Executor: runtime.AgentCLIKiro, Model: "auto",
		Messages: []assistantMessage{{Role: "user", Content: "继续实施"}}})
	c, w := workbenchContext(user, "POST", "/api/assistant/chat", bytes.NewBuffer(body))
	h.chat(c)
	return w.Code, w.Body.String()
}

func kiroRunCount(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("kiro-cli did not run: %v", err)
	}
	return len(data)
}

// A Kiro turn whose login expires mid-run resumes once on a fresh copy of
// the login instead of failing the whole turn.
func TestKiroTurnRetriesOnceAfterLoginExpiry(t *testing.T) {
	defer func(previous func() bool) { kiroCLIInstalled = previous }(kiroCLIInstalled)
	kiroCLIInstalled = func() bool { return true }
	runs := fakeExpiringKiroCLI(t, 1)
	h, user := workbenchFixture(t)
	if code, body := kiroChatTurn(t, h, user, "kiro-expiry-once"); code != 200 || !strings.Contains(body, "已完成") {
		t.Fatalf("turn after one expiry = %d %s", code, body)
	}
	if n := kiroRunCount(t, runs); n != 2 {
		t.Fatalf("kiro-cli runs = %d, want the failed run and one retry", n)
	}
}

// A second expiry in the same turn is not retried again and is reported as
// an executor login failure, not a generic generation failure.
func TestKiroTurnLoginExpiryRetriedOnlyOnce(t *testing.T) {
	defer func(previous func() bool) { kiroCLIInstalled = previous }(kiroCLIInstalled)
	kiroCLIInstalled = func() bool { return true }
	runs := fakeExpiringKiroCLI(t, 2)
	h, user := workbenchFixture(t)
	code, body := kiroChatTurn(t, h, user, "kiro-expiry-twice")
	if code == 200 {
		t.Fatalf("turn with two expiries succeeded: %s", body)
	}
	if !strings.Contains(body, "Kiro CLI 登录已失效") {
		t.Fatalf("failure not classified as an expired Kiro login: %d %s", code, body)
	}
	if n := kiroRunCount(t, runs); n != 2 {
		t.Fatalf("kiro-cli runs = %d, want exactly one retry", n)
	}
}

func TestKiroLoginExpiryClassification(t *testing.T) {
	for _, text := range []string{
		"Auth refresh callback failed: Internal error: You are not logged in. Please log in with `kiro-cli login`. (code -32000); stderr=Warning: x",
		"TokenExpiredError: token expired",
	} {
		if !runtime.KiroLoginExpired(text) {
			t.Fatalf("not recognized: %q", text)
		}
		f := classifyAssistantFailure(context.Background(), errors.New(text))
		if f.Code != "EXECUTOR_LOGIN_EXPIRED" || !strings.Contains(f.Suggestion, "kiro-cli login") {
			t.Fatalf("classified %q as %+v", text, f)
		}
	}
	// Our own refusal for a machine without any login is a setup problem,
	// not an expiry, and a provider 401 stays an authentication failure.
	for _, text := range []string{"Kiro CLI 未登录：请在执行机器上运行 kiro-cli login（订阅登录）", "HTTP 401 unauthorized"} {
		if runtime.KiroLoginExpired(text) {
			t.Fatalf("misread as expiry: %q", text)
		}
	}
}
