package botinteraction

import (
	"context"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
)

type refreshConn struct {
	Conn
	messageID string
	card      *PushCard
}

func (c *refreshConn) refreshCard(_ context.Context, messageID string, card *PushCard) error {
	c.messageID, c.card = messageID, card
	return nil
}

// A draft settled on the platform page is answered once under its card, and
// the card is refreshed to its settled state; a pending draft is left alone.
func TestDraftSettledOnPageAnswersUnderTheCard(t *testing.T) {
	store, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bot := domain.NotificationBot{ID: "cfg-page", Channel: domain.BotChannelFeishu, BotID: "cli_p", ProjectID: "p", OwnerID: 42, Enabled: true, InteractionEnabled: true, TenantKey: "tk", TenantState: domain.BotTenantLocked}
	if _, err := store.SaveNotificationBotChecked(bot, "secret", nil); err != nil {
		t.Fatal(err)
	}
	origin := domain.BotInteraction{ID: repo.BotMessageID(bot.IdentityScope(), "om_ask"), BotID: bot.ID, SenderID: "ou_req", Content: "重新打开需求 1", ReplyRoute: "om_ask"}
	if _, err := store.EnqueueBotInteraction(origin, "group", "oc_group"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	draft, err := store.CreateBotPendingDraft(domain.BotPendingDraft{ConfigID: bot.ID, SenderID: "ou_req", UserID: 7, InteractionID: origin.ID, Summary: "1. 重新打开需求：issue-1", Drafts: "[]"}, now)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(store)
	pageID := repo.BotMessageID(bot.IdentityScope(), "draft-page:"+draft.ID)

	svc.DraftSettledOnPage(draft.ID)
	if _, err := store.BotInteraction(pageID); err == nil {
		t.Fatal("a pending draft must not be answered")
	}

	if err := store.CancelBotPendingDraft(draft.ID, 7, "用户在平台页面取消", now); err != nil {
		t.Fatal(err)
	}
	svc.DraftSettledOnPage(draft.ID)
	svc.DraftSettledOnPage(draft.ID)
	item, err := store.BotInteraction(pageID)
	if err != nil {
		t.Fatal(err)
	}
	conv, _ := store.BotConversation(item.ConversationID)
	if item.Action != DraftActionCancel || item.DeliveryID != draft.ID || item.SenderID != "ou_req" || item.ReplyRoute != "om_ask" || conv.ChatID != "oc_group" {
		t.Fatalf("queued = %+v in %+v", item, conv)
	}

	conn := &refreshConn{}
	svc.refreshDraftCard(context.Background(), conn, item)
	if conn.messageID != "om_ask" || conn.card == nil || len(conn.card.Actions) != 0 || !strings.Contains(conn.card.Status, "已取消") {
		t.Fatalf("refreshed %q card %+v", conn.messageID, conn.card)
	}
	if raw := string(feishuCardJSON(conn.card)); !strings.Contains(raw, `"update_multi":true`) {
		t.Fatalf("card json = %s", raw)
	}
}
