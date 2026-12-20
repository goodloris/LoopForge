package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/runtime"
)

// A workspace-mode Kiro phase on an execution machine runs kiro-cli in the
// workspace container, which is killed without releasing its session lease.
// When Main Bot hands the turn to platform mode, kiro-cli on the machine
// itself resumes the session and would refuse it with
// SessionHeldElsewhereError while that container's lease looks live. The
// machine that holds the conversation root removes it first.
func TestKiroWorkspaceToPlatformHandoffClearsContainerLease(t *testing.T) {
	t.Setenv("AGENTFLOW_KIRO_DATA_DIR", "")
	defer func(previous func() bool) { kiroCLIInstalled = previous }(kiroCLIInstalled)
	kiroCLIInstalled = func() bool { return true }
	h, user, target, workspaceID := workspaceStartupFixture(t, "")
	const chatID = "kiro-handoff"
	const native = "sess_handoff"
	conversation := domain.AssistantSession{ID: chatID, ProjectID: "workbench", WorkspaceRunID: workspaceID, ExecutionTarget: &target}
	if err := h.repo.PutAssistantSession(user.ID, conversation); err != nil {
		t.Fatal(err)
	}
	if err := h.repo.SetAssistantRuntimeMode(user.ID, chatID, conversation.ProjectID, domain.AssistantModeWorkspace); err != nil {
		t.Fatal(err)
	}
	// The execution machine's own conversation root, apart from the
	// platform's copy, and its kiro-cli.
	runnerRoot := t.TempDir()
	kiro := filepath.Join(t.TempDir(), "kiro-cli")
	if err := os.WriteFile(kiro, []byte(`#!/bin/sh
for a; do if [ "$prev" = --resume-id ]; then id=$a; fi; prev=$a; done
if [ -e "$KIRO_HOME/session-leases/$id.lease" ]; then state=held; else state=free; fi
echo "$id $state" >> kiro-starts.log
printf '%s\n' '{"type":"runFinished","data":{"sessionId":"`+native+`","status":"success","stopReason":"end_turn","finalText":"已回到平台模式。"}}'
`), 0o700); err != nil {
		t.Fatal(err)
	}
	machine := &runtime.ConversationProcessPool{}
	var mu sync.Mutex
	workspaceProcesses := map[string]bool{}
	fakeRunnerConnection(t, h.runnerControls, target.RunnerID, func(envelope domain.RunnerWorkspaceRequest) domain.RunnerWorkspaceResponse {
		var req runtime.ConversationProcessRequest
		if err := json.Unmarshal(envelope.Conversation, &req); err != nil {
			return domain.RunnerWorkspaceResponse{Status: http.StatusBadRequest, Error: err.Error()}
		}
		mu.Lock()
		workspace := envelope.RunID != "" || workspaceProcesses[req.ID]
		if workspace && req.Operation == "start" {
			workspaceProcesses[req.ID] = true
		}
		mu.Unlock()
		if workspace {
			result := runtime.ConversationProcessResult{ID: req.ID, Root: runnerRoot}
			switch req.Operation {
			case "start":
				// The container's kiro-cli took the session lease, Main Bot
				// called workbench_platform_mode, and the phase was killed.
				leases := filepath.Join(runnerRoot, "home", ".kiro", "session-leases")
				if err := os.MkdirAll(leases, 0o700); err != nil {
					t.Error(err)
				}
				lease := `{"v":1,"pid":31,"parentPid":30,"instanceId":"c1","hostId":"workspace-container","acquiredAt":"2026-12-20T00:00:00.000Z","token":"t1","clientName":"Kiro CLI (non-interactive)"}`
				if err := os.WriteFile(filepath.Join(leases, native+".lease"), []byte(lease), 0o600); err != nil {
					t.Error(err)
				}
				if s, ok := agentToolSessions.get(req.Token); ok {
					s.requestMode(domain.AssistantModePlatform)
				} else {
					t.Error("workspace phase has no tool session")
				}
			case "poll":
				result.Done, result.Sequence = true, 1
				result.Events = []domain.TelemetryEvent{{Name: "process.stdout", Message: `{"type":"runFinished","data":{"sessionId":"` + native + `","status":"success","stopReason":"end_turn","finalText":"切换到平台模式。"}}`}}
			}
			payload, _ := json.Marshal(result)
			return domain.RunnerWorkspaceResponse{Status: http.StatusOK, Payload: payload}
		}
		// The platform phase runs on the execution machine, as the runner
		// daemon does: its own root and its own kiro-cli binary.
		if req.Operation == "start" && req.Command != nil {
			req.Command.Argv[0] = kiro
		}
		result, err := machine.Handle(context.Background(), runnerRoot, "", nil, req, nil)
		if err != nil {
			return domain.RunnerWorkspaceResponse{Status: http.StatusBadRequest, Error: err.Error()}
		}
		payload, _ := json.Marshal(result)
		return domain.RunnerWorkspaceResponse{Status: http.StatusOK, Payload: payload}
	})
	body, _ := json.Marshal(assistantRequest{
		ProjectID: conversation.ProjectID, SessionID: chatID, Executor: runtime.AgentCLIKiro, Model: "auto",
		Messages: []assistantMessage{{Role: "user", Content: "回到平台模式查询需求"}},
	})
	c, response := workbenchContext(user, "POST", "/api/assistant/generations", bytes.NewBuffer(body))
	h.startGeneration(c)
	if response.Code != http.StatusAccepted {
		t.Fatalf("start generation: %d %s", response.Code, response.Body.String())
	}
	g := waitGeneration(t, h, user.ID, chatID, func(g domain.AssistantGeneration) bool {
		return g.Status != "" && g.Status != "running"
	}, 30*time.Second)
	starts, err := os.ReadFile(filepath.Join(runnerRoot, "ws", "kiro-starts.log"))
	if err != nil {
		t.Fatalf("platform phase never ran kiro-cli on the execution machine: %v (generation %+v)", err, g)
	}
	if got := strings.TrimSpace(string(starts)); got != native+" free" {
		t.Fatalf("platform kiro-cli resumed %q, want %q free of the container lease", got, native)
	}
	if g.Status != "completed" || g.RuntimeMode != domain.AssistantModePlatform {
		t.Fatalf("handoff did not complete in platform mode: %+v", g)
	}
}
