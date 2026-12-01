package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"agentflow/internal/domain"
)

const nativeReceiptDraftReply = `{"message":"已生成角色草稿","drafts":[{"tool":"agents_save","body":{"id":"p-role","name":"评审","projectId":"p"}}]}`

func nativeReceiptHistory() []assistantMessage {
	return []assistantMessage{
		{Role: "user", Content: "帮我建一个评审角色"},
		{Role: "assistant", Content: nativeReceiptDraftReply},
		{Role: "user", Content: "再看看别的"},
		{Role: "assistant", Content: "好的，已经看过了。"},
	}
}

// commitNativeTurn records a completed turn the way the chat handler does:
// begin, a dispatched (started) attempt, then commit of the saved transcript.
func commitNativeTurn(t *testing.T, saved domain.AssistantSession, messages []assistantMessage) {
	t.Helper()
	native, err := openAssistantNativeSession(assistantRequest{Messages: messages}, saved, domain.User{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	if err = native.begin(); err != nil {
		t.Fatal(err)
	}
	native.checkpoint.Unstarted = false
	if err = native.commit(messages); err != nil {
		t.Fatal(err)
	}
}

func nativeResumes(t *testing.T, saved domain.AssistantSession, messages []assistantMessage) bool {
	t.Helper()
	native, err := openAssistantNativeSession(assistantRequest{Messages: messages}, saved, domain.User{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	return native.resume
}

func withNextUser(messages []assistantMessage, content string) []assistantMessage {
	return append(append([]assistantMessage(nil), messages...), assistantMessage{Role: "user", Content: content})
}

func withDraftChange(t *testing.T, messages []assistantMessage, change func(draft map[string]any)) []assistantMessage {
	t.Helper()
	out := append([]assistantMessage(nil), messages...)
	var reply map[string]any
	if err := json.Unmarshal([]byte(out[1].Content), &reply); err != nil {
		t.Fatal(err)
	}
	change(reply["drafts"].([]any)[0].(map[string]any))
	data, _ := json.Marshal(reply)
	out[1].Content = string(data)
	return out
}

// Confirming an old draft card writes its receipt into an assistant message
// that a later turn already committed. sharedReceiptUpdate permits exactly
// this change, so the shared native session must keep resuming instead of
// replaying the full history as a new, oversized prompt.
func TestSharedNativeSessionResumesAfterOldDraftReceipt(t *testing.T) {
	t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
	saved := domain.AssistantSession{ID: "native-receipt-resume"}
	history := nativeReceiptHistory()
	commitNativeTurn(t, saved, history)
	receipted := withDraftChange(t, history, func(draft map[string]any) {
		draft["saved"] = true
		draft["savedId"] = "p-role"
		draft["savedResult"] = map[string]any{"id": "p-role", "status": "ok"}
	})
	if !nativeResumes(t, saved, withNextUser(receipted, "继续")) {
		t.Fatal("an approval receipt on a committed draft discarded the native session")
	}
}

func TestSharedNativeSessionRebuildsAfterNonReceiptEdits(t *testing.T) {
	history := nativeReceiptHistory()
	cases := map[string]func([]assistantMessage) []assistantMessage{
		"draft tool": func(m []assistantMessage) []assistantMessage {
			return withDraftChange(t, m, func(d map[string]any) { d["tool"] = "workflows_save" })
		},
		"draft body": func(m []assistantMessage) []assistantMessage {
			return withDraftChange(t, m, func(d map[string]any) { d["body"].(map[string]any)["name"] = "改名" })
		},
		"draft other field": func(m []assistantMessage) []assistantMessage {
			return withDraftChange(t, m, func(d map[string]any) { d["note"] = "x" })
		},
		"reply message": func(m []assistantMessage) []assistantMessage {
			out := append([]assistantMessage(nil), m...)
			out[1].Content = `{"message":"改写的回复","drafts":[{"tool":"agents_save","body":{"id":"p-role","name":"评审","projectId":"p"}}]}`
			return out
		},
		"user message": func(m []assistantMessage) []assistantMessage {
			out := append([]assistantMessage(nil), m...)
			out[0].Content = "改写的问题"
			return out
		},
		"user message with receipt-looking JSON": func(m []assistantMessage) []assistantMessage {
			out := append([]assistantMessage(nil), m...)
			out[2].Content = `{"drafts":[{"saved":true}]}`
			return out
		},
		"plain assistant reply": func(m []assistantMessage) []assistantMessage {
			out := append([]assistantMessage(nil), m...)
			out[3].Content = "改写的普通回复"
			return out
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
			saved := domain.AssistantSession{ID: "native-receipt-" + name}
			commitNativeTurn(t, saved, history)
			if nativeResumes(t, saved, withNextUser(edit(history), "继续")) {
				t.Fatal("a non-receipt history edit resumed the stale native session")
			}
		})
	}
}

// Checkpoints written before receipt normalization hashed the raw prompt
// messages. They must keep resuming after the upgrade without a migration.
func TestSharedNativeSessionAcceptsLegacyCheckpointHashes(t *testing.T) {
	t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
	saved := domain.AssistantSession{ID: "native-receipt-legacy"}
	history := withDraftChange(t, nativeReceiptHistory(), func(d map[string]any) { d["saved"] = true; d["savedId"] = "p-role" })
	legacy := make([]string, len(history))
	for i, message := range history {
		data, _ := json.Marshal(assistantPromptMessages([]assistantMessage{message})[0])
		sum := sha256.Sum256(data)
		legacy[i] = hex.EncodeToString(sum[:])
	}
	root := assistantSharedSessionRoot(saved.ID)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(assistantNativeCheckpoint{SessionID: "af-legacy", Ready: true, MessageHashes: legacy})
	if err := os.WriteFile(filepath.Join(root, "session.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	native, err := openAssistantNativeSession(assistantRequest{Messages: withNextUser(history, "继续")}, saved, domain.User{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	if !native.resume || native.checkpoint.SessionID != "af-legacy" {
		t.Fatalf("legacy checkpoint was discarded: resume=%v session=%q", native.resume, native.checkpoint.SessionID)
	}
	if err = native.begin(); err != nil {
		t.Fatal(err)
	}
	if got := native.checkpoint.MessageHashes[1]; got == legacy[1] {
		t.Fatal("new checkpoints must use the receipt-normalized hash")
	}
}

func TestSharedNativeSessionNonJSONAssistantContent(t *testing.T) {
	t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
	saved := domain.AssistantSession{ID: "native-receipt-plain"}
	history := []assistantMessage{{Role: "user", Content: "问"}, {Role: "assistant", Content: `{"drafts": [不是 JSON`}, {Role: "assistant", Content: `{"drafts":"not-a-list"}`}}
	commitNativeTurn(t, saved, history)
	if !nativeResumes(t, saved, withNextUser(history, "继续")) {
		t.Fatal("unchanged non-JSON assistant content stopped resuming")
	}
	edited := append([]assistantMessage(nil), history...)
	edited[1].Content = `{"drafts": [还是不是 JSON`
	if nativeResumes(t, saved, withNextUser(edited, "继续")) {
		t.Fatal("an edited non-JSON assistant reply resumed the stale native session")
	}
}
