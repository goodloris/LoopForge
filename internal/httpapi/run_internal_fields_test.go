package httpapi

import (
	"encoding/json"
	"testing"
	"time"

	"agentflow/internal/domain"
)

// TestPublicRunHidesInternalFields checks the encoded run that detail, list,
// SSE and MCP responses send: lease and workspace bookkeeping is absent while
// the public workspace and sandbox fields stay.
func TestPublicRunHidesInternalFields(t *testing.T) {
	now := time.Now().UTC()
	run := domain.Run{
		ID: "r", Status: "running", SandboxID: "sb-1", WorkspaceCleanedAt: now,
		OwnerInstanceID: "engine-a", LeaseUntil: now, Generation: 7,
		WorkspaceHost: "worker-3", WorkspaceRoot: "/srv/agentflow/workspaces/r",
		WorkspaceEditorID: 42, WorkspaceEditUntil: now, WorkspaceCleanupNotBefore: now,
		Nodes: map[string]*domain.NodeRun{"n": {Status: "running"}},
	}
	internal := []string{"ownerInstanceId", "leaseUntil", "executionGeneration", "workspaceHost", "workspaceRoot", "workspaceEditorId", "workspaceEditUntil", "workspaceCleanupNotBefore"}
	views := map[string]domain.Run{
		"detail":  publicRun(run, false),
		"summary": publicRun(run, true),
		"live":    publicLiveRun(run),
	}
	for name, view := range views {
		raw, err := json.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range internal {
			if value, ok := fields[key]; ok {
				t.Errorf("%s response exposes %s=%v", name, key, value)
			}
		}
		for _, key := range []string{"sandboxId", "workspaceCleanedAt"} {
			if _, ok := fields[key]; !ok {
				t.Errorf("%s response lost public field %s", name, key)
			}
		}
	}
	if run.WorkspaceRoot == "" || run.OwnerInstanceID == "" {
		t.Fatal("publicRun must not modify the caller's run")
	}
}
