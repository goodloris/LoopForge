package httpapi

import (
	"testing"

	"agentflow/internal/domain"
)

// The tiered Bot mode runs routine writes and starting LOOPs at once and
// keeps approvals, rejections, retries and deletions for confirmation.
func TestTieredBotWriteClassification(t *testing.T) {
	tiered := assistantExecMode{AutoWrite: true, ConfirmDangerous: true}
	for _, tool := range []string{"issues_save", "issues_comments_add", "issues_dispatch", "runs_start"} {
		if assistantConfirmedWrite(tool) || !assistantPlatformToolAllowed(tiered, tool) {
			t.Errorf("%s should run at once", tool)
		}
	}
	for _, tool := range []string{"runs_approve", "runs_reject", "runs_retry", "runs_cancel", "runs_pass", "issues_delete", "workflows_publish"} {
		if !assistantConfirmedWrite(tool) || assistantPlatformToolAllowed(tiered, tool) {
			t.Errorf("%s should wait for confirmation", tool)
		}
	}
	bot := domain.NotificationBot{Channel: domain.BotChannelFeishu, WriteApproval: domain.BotWriteTiered}
	if bot.EffectiveWriteApproval() != domain.BotWriteTiered || !bot.ConfirmsDrafts() {
		t.Fatalf("tiered bot = %q confirms=%v", bot.EffectiveWriteApproval(), bot.ConfirmsDrafts())
	}
}
