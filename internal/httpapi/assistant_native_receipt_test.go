package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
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
		"draft path": func(m []assistantMessage) []assistantMessage {
			return withDraftChange(t, m, func(d map[string]any) { d["path"] = map[string]any{"id": "other"} })
		},
		"draft query": func(m []assistantMessage) []assistantMessage {
			return withDraftChange(t, m, func(d map[string]any) { d["query"] = map[string]any{"force": "1"} })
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

func nativeProposalHistory(t *testing.T) []assistantMessage {
	return withDraftChange(t, nativeReceiptHistory(), func(d map[string]any) {
		d["proposal"] = map[string]any{"reason": "整个需求适合走 SOP", "timing": "start", "expiresAt": "2026-11-27T10:00:00Z"}
	})
}

// A history edit is only a fork when it changes what the model produced
// (message, tool, path, query, body, proposal reason/timing). Fields the host
// or the user write into a stored draft never reach the native session and
// must not discard it. Writers that change an already stored message today:
// the client's approval receipt (saved/savedId/savedResult, via
// sharedReceiptUpdate) and the server's proposal decision
// (assistant_proposals.go). saveError, review, warnings, auto and
// proposal.expiresAt are set while the reply is created, before it is stored,
// so they are covered here as a safeguard, not as an observed post-commit
// edit. The set is not enumerated: any other field is ignored too.
func TestSharedNativeSessionIgnoresHostWrittenDraftFields(t *testing.T) {
	cases := map[string]func(d map[string]any){
		"saveError":            func(d map[string]any) { d["saveError"] = "保存失败：冲突" },
		"decision":             func(d map[string]any) { d["decision"] = "accepted" },
		"review":               func(d map[string]any) { d["review"] = map[string]any{"verdict": "ok"} },
		"warnings":             func(d map[string]any) { d["warnings"] = []any{"字段将被忽略"} },
		"auto":                 func(d map[string]any) { d["auto"] = true },
		"expiresAt changed":    func(d map[string]any) { d["proposal"].(map[string]any)["expiresAt"] = "2026-11-27T11:00:00Z" },
		"expiresAt cleared":    func(d map[string]any) { delete(d["proposal"].(map[string]any), "expiresAt") },
		"unknown future field": func(d map[string]any) { d["somethingNew"] = map[string]any{"a": 1} },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
			saved := domain.AssistantSession{ID: "native-host-" + name}
			history := nativeProposalHistory(t)
			commitNativeTurn(t, saved, history)
			if !nativeResumes(t, saved, withNextUser(withDraftChange(t, history, change), "继续")) {
				t.Fatalf("a host-written draft field (%s) discarded the native session", name)
			}
		})
	}
}

func TestSharedNativeSessionRebuildsAfterProposalContentChange(t *testing.T) {
	for name, change := range map[string]func(d map[string]any){
		"reason": func(d map[string]any) { d["proposal"].(map[string]any)["reason"] = "改了理由" },
		"timing": func(d map[string]any) { d["proposal"].(map[string]any)["timing"] = "end" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
			saved := domain.AssistantSession{ID: "native-proposal-" + name}
			history := nativeProposalHistory(t)
			commitNativeTurn(t, saved, history)
			if nativeResumes(t, saved, withNextUser(withDraftChange(t, history, change), "继续")) {
				t.Fatalf("a proposal %s edit resumed the stale native session", name)
			}
		})
	}
}

// An unexplained rebuild must leave a trace naming the message where the
// history diverged.
func TestSharedNativeSessionLogsWhereHistoryDiverged(t *testing.T) {
	t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
	saved := domain.AssistantSession{ID: "native-diverge-log"}
	history := nativeReceiptHistory()
	commitNativeTurn(t, saved, history)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	edited := append([]assistantMessage(nil), history...)
	edited[2].Content = "改写的问题"
	if nativeResumes(t, saved, withNextUser(edited, "继续")) {
		t.Fatal("edited history resumed")
	}
	if got := buf.String(); !strings.Contains(got, "native-diverge-log") || !strings.Contains(got, "at message 2 of 4 (role=user)") {
		t.Fatalf("divergence not logged with its position: %q", got)
	}
}

// The owner's GET lazily attaches generated images to an assistant message and
// removes the local file paths from its text (materializeWorkspaceImages), then
// saves the result. That is display housekeeping, not a change of what the
// model produced, so it must not discard the native session.
func TestSharedNativeSessionSurvivesWorkspaceImageMaterialization(t *testing.T) {
	t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
	saved := domain.AssistantSession{ID: "native-materialize"}
	history := []assistantMessage{
		{Role: "user", Content: "画一张图"},
		{Role: "assistant", Content: `{"message":"已生成。\n图片位置：\n` + "`/data/ws/generated-images/a.png`" + `","drafts":[]}`,
			Attachments: []domain.AssistantAttachment{{Name: "a.png", MimeType: "image/png"}}},
		{Role: "user", Content: "谢谢"},
		{Role: "assistant", Content: `{"message":"不客气","drafts":[]}`},
	}
	commitNativeTurn(t, saved, history)
	conv := assistantConversation{Messages: append([]assistantMessage(nil), history...)}
	if !materializeWorkspaceImages(1, &conv) || conv.Messages[1].Content == history[1].Content {
		t.Fatal("test setup: the GET-time materialization changed nothing")
	}
	if !nativeResumes(t, saved, withNextUser(conv.Messages, "继续")) {
		t.Fatal("GET-time image materialization discarded the native session")
	}
}

// Only the housekeeping is ignored: a change to the text itself, or to what the
// user attached, still forks the conversation.
func TestSharedNativeSessionStillRebuildsAfterMessageTextOrUserAttachmentEdit(t *testing.T) {
	history := []assistantMessage{
		{Role: "user", Content: "看这张图", Attachments: []domain.AssistantAttachment{{Name: "in.png", MimeType: "image/png"}}},
		{Role: "assistant", Content: `{"message":"这是一张猫的照片","drafts":[]}`},
	}
	cases := map[string]func([]assistantMessage){
		"assistant text": func(m []assistantMessage) { m[1].Content = `{"message":"这是一张狗的照片","drafts":[]}` },
		"user attachment": func(m []assistantMessage) {
			m[0].Attachments = []domain.AssistantAttachment{{Name: "other.png", MimeType: "image/png"}}
		},
		"user attachment gone": func(m []assistantMessage) { m[0].Attachments = nil },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AGENTFLOW_CONVERSATION_DIR", t.TempDir())
			saved := domain.AssistantSession{ID: "native-attach-" + name}
			commitNativeTurn(t, saved, history)
			edited := append([]assistantMessage(nil), history...)
			edit(edited)
			if nativeResumes(t, saved, withNextUser(edited, "继续")) {
				t.Fatal("a real edit resumed the stale native session")
			}
		})
	}
}
