package botinteraction

import (
	"context"
	"log"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
)

// sentCardConn is an optional Conn capability: replace a card message the
// Bot already sent (Feishu message PATCH; the card needs update_multi).
type sentCardConn interface {
	refreshCard(ctx context.Context, messageID string, card *PushCard) error
}

func (c *feishuConn) refreshCard(ctx context.Context, messageID string, card *PushCard) error {
	req := larkim.NewPatchMessageReqBuilder().MessageId(messageID).
		Body(larkim.NewPatchMessageReqBodyBuilder().Content(string(feishuCardJSON(card))).Build()).Build()
	resp, err := c.api.Im.V1.Message.Patch(ctx, req)
	if err != nil {
		return err
	}
	if !resp.Success() {
		return &ReplyError{Code: resp.Code}
	}
	return nil
}

// DraftSettledOnPage reports a write confirmation settled on the platform
// page back to its chat. The result is answered under the card through the
// same queue item a card click creates (its handler only reads the settled
// draft), and the card itself is refreshed when that reply is sent. One item
// per draft, so a repeated page request does not answer twice.
func (s *Service) DraftSettledOnPage(draftID string) {
	draft, err := s.Store.BotPendingDraft(draftID, time.Now().UTC())
	if err != nil || draft.Status == repo.BotDraftPending || draft.Status == repo.BotDraftExecuting {
		return
	}
	bot, err := s.Store.NotificationBot(draft.ConfigID)
	if err != nil || !bot.Enabled || !bot.InteractionEnabled || bot.ChannelKind() != domain.BotChannelFeishu {
		// ponytail: Feishu only. WeCom and DingTalk reply routes expire or
		// are sealed per interaction; they keep pointing users to the page.
		return
	}
	origin, err := s.Store.BotInteraction(draft.InteractionID)
	if err != nil {
		return
	}
	conv, err := s.Store.BotConversation(origin.ConversationID)
	if err != nil || conv.BotID != bot.ID {
		return
	}
	action := DraftActionConfirm
	if draft.Status == repo.BotDraftCancelled {
		action = DraftActionCancel
	}
	// The card is the message that carried the drafts; thread under it.
	route := origin.PlatformMessageID
	if route == "" {
		route = origin.ReplyRoute
	}
	item := domain.BotInteraction{
		ID:         repo.BotMessageID(bot.IdentityScope(), "draft-page:"+draft.ID),
		BotID:      bot.ID,
		ProjectID:  bot.ProjectID,
		SenderID:   draft.SenderID,
		Action:     action,
		DeliveryID: draft.ID,
		MsgType:    "text",
		ReplyRoute: route,
	}
	if _, err := s.Store.EnqueueBotInteraction(item, conv.ChatType, conv.ChatID); err != nil {
		log.Printf("bot draft page result not queued draft=%s: %v", draft.ID, err)
	}
}

// refreshDraftCard shows the settled state on the confirmation card after
// a draft action was answered. Cards sent before update_multi was set
// cannot be edited; that only leaves the old buttons, which answer with the
// draft's state when clicked.
func (s *Service) refreshDraftCard(ctx context.Context, conn Conn, item domain.BotInteraction) {
	cards, ok := conn.(sentCardConn)
	if !ok || !DraftAction(item.Action) || item.ReplyRoute == "" {
		return
	}
	draft, err := s.Store.BotPendingDraft(item.DeliveryID, time.Now().UTC())
	if err != nil || draft.Status == repo.BotDraftPending {
		return
	}
	if err := cards.refreshCard(ctx, item.ReplyRoute, s.draftCardByID(draft)); err != nil {
		code := 0
		if business, ok := err.(*ReplyError); ok {
			code = business.Code
		}
		log.Printf("feishu confirmation card not refreshed draft=%s code=%d", draft.ID, code)
	}
}
