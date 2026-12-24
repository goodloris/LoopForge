package runtime

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeKiroSource makes a kiro-cli database whose access token expires at
// expires and points AGENTFLOW_KIRO_DATA_DIR at it.
func writeKiroSource(t *testing.T, dir, expires string) {
	t.Helper()
	path := filepath.Join(dir, "data.sqlite3")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	token, _ := json.Marshal(map[string]any{"access_token": "at-" + expires, "expires_at": expires, "refresh_token": nil})
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS auth_kv (key TEXT PRIMARY KEY, value TEXT)`,
		`CREATE TABLE IF NOT EXISTS state (key TEXT PRIMARY KEY, value TEXT)`,
		`INSERT INTO auth_kv VALUES ('kirocli:odic:device-registration', '{}') ON CONFLICT(key) DO NOTHING`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO auth_kv VALUES ('kirocli:odic:token', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(token)); err != nil {
		t.Fatal(err)
	}
	t.Setenv(kiroDataDirEnv, dir)
}

func resetKiroLoginCopies(t *testing.T) {
	kiroLoginCopies.Lock()
	kiroLoginCopies.items = map[string]*kiroLoginCopy{}
	kiroLoginCopies.Unlock()
	t.Cleanup(func() {
		kiroLoginCopies.Lock()
		kiroLoginCopies.items = map[string]*kiroLoginCopy{}
		kiroLoginCopies.Unlock()
	})
}

// A copy made for a run follows the machine's login while the run lasts:
// a renewed token reaches it, a symlink planted in its place is replaced
// rather than followed, and a copy whose directory is gone is dropped.
func TestKiroLoginCopyFollowsMachineLogin(t *testing.T) {
	resetKiroLoginCopies(t)
	source := t.TempDir()
	writeKiroSource(t, source, "2026-12-24T02:00:00.000000Z")
	base := t.TempDir()
	home := AgentCLIHome{Base: base, Rel: "home"}
	copyPath := filepath.Join(base, "home", kiroCopyDataRel)
	if err := copyKiroLogin(home, kiroCopyDataRel); err != nil {
		t.Fatal(err)
	}
	expiry := func() string {
		t.Helper()
		got, err := kiroLoginExpiry(copyPath)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Unchanged login: nothing is written.
	before, _ := os.Stat(copyPath)
	syncKiroLoginCopies()
	if after, _ := os.Stat(copyPath); !os.SameFile(before, after) {
		t.Fatal("copy rewritten although the login did not change")
	}

	writeKiroSource(t, source, "2026-12-24T02:25:00.000000Z")
	syncKiroLoginCopies()
	if got := expiry(); got != "2026-12-24T02:25:00.000000Z" {
		t.Fatalf("copy expires %s, want the renewed token", got)
	}

	// The sandbox swaps the copy for a symlink to a file outside the home.
	outside := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, copyPath); err != nil {
		t.Fatal(err)
	}
	writeKiroSource(t, source, "2026-12-24T02:50:00.000000Z")
	syncKiroLoginCopies()
	if data, _ := os.ReadFile(outside); string(data) != "keep" {
		t.Fatalf("sync wrote through a symlink: %q", data)
	}
	if info, err := os.Lstat(copyPath); err != nil || !info.Mode().IsRegular() || expiry() != "2026-12-24T02:50:00.000000Z" {
		t.Fatalf("copy not replaced by a regular file: %v %v", info, err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(copyPath), ".loopforge-login-*")); len(leftovers) > 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}

	// The run's workspace is removed: the copy is not recreated.
	if err := os.RemoveAll(filepath.Join(base, "home", ".local")); err != nil {
		t.Fatal(err)
	}
	writeKiroSource(t, source, "2026-12-24T03:15:00.000000Z")
	syncKiroLoginCopies()
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatalf("copy recreated after its directory was removed: %v", err)
	}
	kiroLoginCopies.Lock()
	left := len(kiroLoginCopies.items)
	kiroLoginCopies.Unlock()
	if left != 0 {
		t.Fatalf("%d copies still followed", left)
	}
}

// TestKiroLiveLoginCopyOutlivesItsToken runs the real kiro-cli on a copy made
// by ApplyAgentCLICredential whose token is set to expire four minutes in,
// as a copy taken just before an external manager renews the machine's
// login would. The run lasts about five minutes; only the sync keeps it
// signed in. Gated: it spends credits and needs the machine's login.
func TestKiroLiveLoginCopyOutlivesItsToken(t *testing.T) {
	if os.Getenv("LOOPFORGE_KIRO_SMOKE") != "1" {
		t.Skip("set LOOPFORGE_KIRO_SMOKE=1 to run against the real kiro-cli")
	}
	resetKiroLoginCopies(t)
	previous := kiroLoginSyncInterval
	kiroLoginSyncInterval = 10 * time.Second
	t.Cleanup(func() { kiroLoginSyncInterval = previous })
	host, err := kiroLoginExpiry(kiroLoginDatabase())
	if err != nil || host == "" {
		t.Fatalf("machine login: %q %v", host, err)
	}
	soon := time.Now().UTC().Add(4 * time.Minute).Format("2006-01-02T15:04:05.000000Z")
	if soon >= host {
		t.Skipf("the machine's token expires at %s, too soon to tell a synced copy apart", host)
	}
	base := t.TempDir()
	home := AgentCLIHome{Base: base, Rel: "home"}
	homeEnv := home.Path()
	argv, env, err := ApplyAgentCLICredential(AgentCLIKiro, ProviderCredential{}, AgentCLIOptions{Sandboxed: true}, home, homeEnv, []string{"kiro-cli"})
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(homeEnv, kiroHostDataRel())
	db, err := sql.Open("sqlite", copyPath)
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := db.QueryRow(`SELECT value FROM auth_kv WHERE key = 'kirocli:odic:token'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var token map[string]any
	_ = json.Unmarshal([]byte(raw), &token)
	token["expires_at"] = soon
	updated, _ := json.Marshal(token)
	if _, err := db.Exec(`UPDATE auth_kv SET value = ? WHERE key = 'kirocli:odic:token'`, string(updated)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	kiroLoginCopies.Lock()
	for _, c := range kiroLoginCopies.items {
		c.written = soon
	}
	kiroLoginCopies.Unlock()

	work := filepath.Join(base, "ws")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	// argv is the platform's launcher around the kiro-cli argv.
	run := append(append([]string{}, argv...), "chat", "--v3", "--no-interactive", "--trust-all-tools",
		"Run the shell command 'sleep 50' six times, each as a separate tool call, one after another. After all six finish, reply with exactly DONE.")
	cmd := exec.Command(run[0], run[1:]...)
	cmd.Dir = work
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	out, err := cmd.CombinedOutput()
	logs, _ := filepath.Glob(filepath.Join(homeEnv, ".kiro", "logs", "*", "kiro.log"))
	failures := 0
	for _, path := range logs {
		data, _ := os.ReadFile(path)
		failures += strings.Count(string(data), "auth.refresh.host_callback_failed")
	}
	final, _ := kiroLoginExpiry(copyPath)
	t.Logf("copy expiry now %s (machine %s), refresh failures %d", final, host, failures)
	if err != nil || !strings.Contains(string(out), "DONE") {
		t.Fatalf("run did not finish: %v argv=%q\n%s", err, argv, truncateTail(string(out), 1500))
	}
	if failures > 0 || final <= soon {
		t.Fatalf("the copy was not kept on the machine's login: failures=%d expiry=%s", failures, final)
	}
}

func truncateTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
