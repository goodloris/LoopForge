package engine

import (
	"errors"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/locale"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

func TestLostCLISessionRecognizesProviderMessages(t *testing.T) {
	t.Parallel()
	kiroStderr := "error: ACP load_session failed\nSession 'sess_4028f20b-e46c-4111-bf2e-7bfe1662727c' not found"
	for _, tc := range []struct {
		name   string
		output string
		err    error
		want   bool
	}{
		{name: "nothing", want: false},
		{name: "claude", output: "No conversation found with session ID: 0f6c", want: true},
		{name: "generic", err: errors.New("Session not found"), want: true},
		{name: "kiro in output", output: kiroStderr, err: errors.New("exit status 1"), want: true},
		{name: "kiro in error", err: errors.New("exit status 1: " + kiroStderr), want: true},
		{name: "kiro load_session line only", output: "error: ACP load_session failed", want: true},
		{name: "kiro json escaped", output: `{"type":"runError","data":{"message":"load failed\nSession 'sess_abc' not found"}}`, want: true},
		{name: "kiro double quotes", output: `Session "sess_abc" not found`, want: true},
		{name: "ordinary output", output: "Updated the session handler; the user record was not found in the fixture.", want: false},
		{name: "unquoted session word", output: "session cookie not found, falling back to login", want: false},
		{name: "quoted file not found", output: "file 'session.go' not found", want: false},
		{name: "session found", output: "Session 'sess_abc' found and resumed", want: false},
	} {
		if got := lostCLISession(tc.output, tc.err); got != tc.want {
			t.Errorf("%s: lostCLISession=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDropLostCLISessionForgetsKiroSession(t *testing.T) {
	t.Parallel()
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := domain.Run{ID: "kiro-lost-session", Status: "running", Nodes: map[string]*domain.NodeRun{"node": {
		NodeID: "node", Status: "running", SessionID: "sess_4028f20b-e46c-4111-bf2e-7bfe1662727c", ResumeSessionID: "sess_4028f20b-e46c-4111-bf2e-7bfe1662727c",
	}}}
	if err := s.PutRun(r); err != nil {
		t.Fatal(err)
	}
	e := New(s, runtime.NewManager(t.TempDir()))
	output := "error: ACP load_session failed\nSession 'sess_4028f20b-e46c-4111-bf2e-7bfe1662727c' not found"
	if !e.dropLostCLISession(locale.Language(""), r.ID, "node", output, errors.New("exit status 1")) {
		t.Fatal("Kiro lost session was not dropped")
	}
	got, _ := s.RunState(r.ID)
	if nr := got.Nodes["node"]; nr.SessionID != "" || nr.ResumeSessionID != "" {
		t.Fatalf("session kept: %+v", nr)
	}
}
