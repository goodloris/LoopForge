package runtime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeKiroLease writes a lease (or lock) the way kiro-cli 3.x stamps one.
func writeKiroLease(t *testing.T, root, name, hostID string) string {
	t.Helper()
	path := filepath.Join(root, "home", ".kiro", "session-leases", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{
		"v": 1, "pid": 4242, "parentPid": 4200, "instanceId": "a1", "hostId": hostID,
		"acquiredAt": "2026-12-20T00:00:00.000Z", "token": "t1", "clientName": "Kiro CLI (non-interactive)",
	})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeConversationSupervisorState(t *testing.T, root, status string) {
	t.Helper()
	path := filepath.Join(root, "home", "tmp", "process-1.pid")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"pid":7,"start":"1","status":"`+status+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveStaleKiroSessionLease(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	const session = "sess_7c1d"
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	t.Run("lease and lock from a stopped workspace container are removed", func(t *testing.T) {
		root := t.TempDir()
		lease := writeKiroLease(t, root, session+".lease", "1b68ecf901e0")
		lock := writeKiroLease(t, root, session+".lease.lock", "1b68ecf901e0")
		writeConversationSupervisorState(t, root, "done")
		if err := removeStaleKiroSessionLease(root, session); err != nil {
			t.Fatal(err)
		}
		if exists(lease) || exists(lock) {
			t.Fatal("stale container lease kept")
		}
	})
	t.Run("a lease from this host is left to kiro-cli", func(t *testing.T) {
		root := t.TempDir()
		lease := writeKiroLease(t, root, session+".lease", host)
		if err := removeStaleKiroSessionLease(root, session); err != nil {
			t.Fatal(err)
		}
		if !exists(lease) {
			t.Fatal("removed a lease whose PID kiro-cli can probe")
		}
	})
	t.Run("a workspace supervisor whose stop was not confirmed keeps the lease", func(t *testing.T) {
		for _, state := range []string{"running", "corrupt\""} {
			root := t.TempDir()
			lease := writeKiroLease(t, root, session+".lease", "1b68ecf901e0")
			writeConversationSupervisorState(t, root, state)
			if err := removeStaleKiroSessionLease(root, session); err != nil {
				t.Fatal(err)
			}
			if !exists(lease) {
				t.Fatalf("removed a lease a %q workspace process may still hold", state)
			}
		}
	})
	t.Run("only the resumed session and a parsed lease are touched", func(t *testing.T) {
		root := t.TempDir()
		other := writeKiroLease(t, root, "sess_other.lease", "1b68ecf901e0")
		garbled := filepath.Join(root, "home", ".kiro", "session-leases", session+".lease")
		if err := os.WriteFile(garbled, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{session, "", "../" + session, ".lease"} {
			if err := removeStaleKiroSessionLease(root, id); err != nil {
				t.Fatal(err)
			}
		}
		if !exists(other) || !exists(garbled) {
			t.Fatal("removed a lease that is not a stale lease of the resumed session")
		}
	})
}

// A platform-mode Kiro phase on this machine resumes the session only after
// the lease the workspace container left is gone; kiro-cli 3.11.1 refuses
// --resume-id with SessionHeldElsewhereError for 135 s otherwise.
func TestConversationKiroPlatformStartClearsWorkspaceLease(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	root := t.TempDir()
	lease := writeKiroLease(t, root, "sess_handoff.lease", "workspace-container")
	sameHost := writeKiroLease(t, root, "sess_native.lease", host)
	script := `for a; do if [ "$prev" = --resume-id ]; then id=$a; fi; prev=$a; done
if [ -e "$LEASES/$id.lease" ]; then echo "held $id"; else echo "free $id"; fi`
	pool := &ConversationProcessPool{}
	start := func(session string) string {
		result, err := pool.Handle(ctx, root, "", nil, ConversationProcessRequest{Operation: "start", Command: &ConversationCommand{
			Provider:    AgentCLIKiro,
			Argv:        []string{"sh", "-c", script, "kiro-cli", "chat", "--resume-id", session},
			Environment: map[string]string{"LEASES": filepath.Dir(lease)},
		}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(conversationPoll(t, pool, ctx, root, result.ID))
	}
	if out := start("sess_handoff"); out != "free sess_handoff" {
		t.Fatalf("platform Kiro resumed with the workspace lease in place: %q", out)
	}
	if out := start("sess_native"); out != "held sess_native" {
		t.Fatalf("a lease of this host was removed: %q", out)
	}
	if _, err := os.Stat(sameHost); err != nil {
		t.Fatal(err)
	}
}
