package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

const kiroLoginExpiredStderr = "Error: Auth refresh callback failed: Internal error: You are not logged in. Please log in with `kiro-cli login`. (code -32000)"

// fakeExpiringKiroCLI installs a kiro-cli that fails the first `fails` runs
// the way kiro-cli 3.4.0 did when its login copy could not be refreshed, and
// answers later runs. It returns the file collecting one byte per run.
func fakeExpiringKiroCLI(t *testing.T, fails int, progress ...bool) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	final, _ := json.Marshal(map[string]any{"type": "runFinished", "data": map[string]any{"sessionId": "sess_expiring", "status": "success", "stopReason": "end_turn", "finalText": "已完成"}})
	// A failing run that made progress first called a tool.
	step := ""
	if len(progress) > 0 && progress[0] {
		step = `printf '%s\n' '{"type":"sessionUpdate","data":{"sessionId":"sess_expiring","update":{"sessionUpdate":"tool_call","toolCallId":"run_command_toolu_1","title":"Run tests","rawInput":{"command":"go test ./..."}}}}'
  `
	}
	script := `#!/bin/sh
printf x >> '` + runs + `'
n=$(wc -c < '` + runs + `')
if [ "$n" -le ` + strconv.Itoa(fails) + ` ]; then
  printf '%s\n' '{"type":"runStarted","data":{"payloadSchema":"acp","engine":"v3"}}'
  ` + step + `  echo '` + kiroLoginExpiredStderr + `' >&2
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

// A second expiry after a segment that did nothing is not retried again and
// is reported as an executor login failure, not a generic generation failure.
func TestKiroTurnLoginExpiryWithoutProgressRetriedOnlyOnce(t *testing.T) {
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

// Each segment that made progress before its login expired is resumed again,
// so a long turn survives several expiries (#122).
func TestKiroTurnResumesAgainAfterProgress(t *testing.T) {
	defer func(previous func() bool) { kiroCLIInstalled = previous }(kiroCLIInstalled)
	kiroCLIInstalled = func() bool { return true }
	runs := fakeExpiringKiroCLI(t, 3, true)
	h, user := workbenchFixture(t)
	if code, body := kiroChatTurn(t, h, user, "kiro-expiry-progress"); code != 200 || !strings.Contains(body, "已完成") {
		t.Fatalf("turn after three expiries with progress = %d %s", code, body)
	}
	if n := kiroRunCount(t, runs); n != 4 {
		t.Fatalf("kiro-cli runs = %d, want three resumes", n)
	}
}

// Resumes stop at assistantKiroLoginMaxRetries even when every segment made
// progress.
func TestKiroTurnLoginExpiryRetriesAreBounded(t *testing.T) {
	defer func(previous func() bool) { kiroCLIInstalled = previous }(kiroCLIInstalled)
	kiroCLIInstalled = func() bool { return true }
	runs := fakeExpiringKiroCLI(t, 50, true)
	h, user := workbenchFixture(t)
	code, body := kiroChatTurn(t, h, user, "kiro-expiry-bounded")
	if code == 200 || !strings.Contains(body, "Kiro CLI 登录已失效") {
		t.Fatalf("unbounded or misclassified: %d %s", code, body)
	}
	if n := kiroRunCount(t, runs); n != 1+assistantKiroLoginMaxRetries {
		t.Fatalf("kiro-cli runs = %d, want %d", n, 1+assistantKiroLoginMaxRetries)
	}
}

// kiro-cli 3.14.0's answer when the current login cannot resume a journal,
// for example one created under the account the machine used before.
const kiroNotLoggedInStderr = "Not logged in. Set the KIRO_API_KEY environment variable or run `kiro-cli login` first."

// fakeKiroCLIRefusingResume installs a kiro-cli that answers new sessions and
// fails every --resume-id run like kiro-cli 3.14.0 after the machine's login
// was switched to another account. With freshFails it also fails new
// sessions, as a login that is really gone does. It returns the file that
// collects "resume" or "fresh" per run.
func fakeKiroCLIRefusingResume(t *testing.T, freshFails bool) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	final, _ := json.Marshal(map[string]any{"type": "runFinished", "data": map[string]any{"sessionId": "sess_new_account", "status": "success", "stopReason": "end_turn", "finalText": "已完成"}})
	freshExit := "0"
	if freshFails {
		freshExit = "1"
	}
	script := `#!/bin/sh
if [ "$1" = --version ]; then echo 'kiro-cli 3.14.0'; exit 0; fi
kind=fresh
for a; do if [ "$a" = --resume-id ]; then kind=resume; fi; done
echo "$kind" >> '` + runs + `'
if [ "$kind" = resume ] || [ ` + freshExit + ` = 1 ]; then
  printf '%s\n' '{"type":"runStarted","data":{"payloadSchema":"acp","engine":"v3"}}'
  echo '` + kiroNotLoggedInStderr + `' >&2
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

// kiroSessionOnOldAccount runs a first turn, then records the project
// conversation's native session as one an earlier turn left on the account the
// machine used before, so the next turn resumes it.
func kiroSessionOnOldAccount(t *testing.T, h *assistantHandlers, user domain.User, id string) {
	t.Helper()
	if code, body := kiroChatTurn(t, h, user, id); code != 200 {
		t.Fatalf("first turn = %d %s", code, body)
	}
	saved, ok := h.repo.AssistantSession(user.ID, id)
	if !ok {
		t.Fatalf("session %s not saved", id)
	}
	root := assistantSharedSessionRoot(id)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(assistantNativeCheckpoint{SessionID: "afdnoldaccount", Ready: true, HistoryRevision: saved.HistoryRevision, MessageHashes: assistantMessageHashes(saved.Messages)})
	if err := os.WriteFile(filepath.Join(root, "session.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentCLISessionsPath(root), []byte(`{"kiro:afdnoldaccount":"sess_old_account"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// kiroFollowUpTurn sends the next user message after the stored transcript.
func kiroFollowUpTurn(t *testing.T, h *assistantHandlers, user domain.User, id string) (int, string) {
	t.Helper()
	saved, _ := h.repo.AssistantSession(user.ID, id)
	messages := append(append([]assistantMessage{}, saved.Messages...), assistantMessage{Role: "user", Content: "继续"})
	body, _ := json.Marshal(assistantRequest{ProjectID: "workbench", SessionID: id, Executor: runtime.AgentCLIKiro, Model: "auto", Messages: messages})
	c, w := workbenchContext(user, "POST", "/api/assistant/chat", bytes.NewBuffer(body))
	h.chat(c)
	return w.Code, w.Body.String()
}

func kiroRunKinds(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("kiro-cli did not run: %v", err)
	}
	return strings.Join(strings.Fields(string(data)), ",")
}

// After the machine's login moves to another account, the existing native
// session cannot be resumed while a new one works. The turn retries the
// resume once on the current login, then rebuilds the native session from
// the platform transcript instead of failing every later turn.
func TestKiroTurnStartsFreshSessionWhenResumeStaysLoggedOut(t *testing.T) {
	defer func(previous func() bool) { kiroCLIInstalled = previous }(kiroCLIInstalled)
	kiroCLIInstalled = func() bool { return true }
	runs := fakeKiroCLIRefusingResume(t, false)
	h, user := workbenchFixture(t)
	kiroSessionOnOldAccount(t, h, user, "kiro-switched-account")
	if err := os.Remove(runs); err != nil {
		t.Fatal(err)
	}
	if code, body := kiroFollowUpTurn(t, h, user, "kiro-switched-account"); code != 200 || !strings.Contains(body, "已完成") {
		t.Fatalf("turn after the account switch = %d %s", code, body)
	}
	if got := kiroRunKinds(t, runs); got != "resume,resume,fresh" {
		t.Fatalf("kiro-cli runs = %s, want two resumes and one fresh session", got)
	}
	data, err := os.ReadFile(filepath.Join(assistantSharedSessionRoot("kiro-switched-account"), "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var checkpoint assistantNativeCheckpoint
	if err := json.Unmarshal(data, &checkpoint); err != nil || checkpoint.SessionID == "afdnoldaccount" || !checkpoint.Ready {
		t.Fatalf("checkpoint still points at the old session: %s", data)
	}
}

// A login that is really gone also fails the fresh session; the turn then
// stops after it and reports the expired login.
func TestKiroTurnFreshSessionAfterLoggedOutResumeIsBounded(t *testing.T) {
	defer func(previous func() bool) { kiroCLIInstalled = previous }(kiroCLIInstalled)
	kiroCLIInstalled = func() bool { return true }
	fakeKiroCLIRefusingResume(t, false)
	h, user := workbenchFixture(t)
	kiroSessionOnOldAccount(t, h, user, "kiro-logged-out")
	runs := fakeKiroCLIRefusingResume(t, true)
	code, body := kiroFollowUpTurn(t, h, user, "kiro-logged-out")
	if code == 200 || !strings.Contains(body, "Kiro CLI 登录已失效") {
		t.Fatalf("broken login not reported: %d %s", code, body)
	}
	if got := kiroRunKinds(t, runs); got != "resume,resume,fresh" {
		t.Fatalf("kiro-cli runs = %s, want two resumes and one fresh session", got)
	}
}
