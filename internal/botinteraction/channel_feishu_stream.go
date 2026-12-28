package botinteraction

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"agentflow/internal/domain"

	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

// Feishu streaming replies (CardKit v1, Card JSON 2.0 with streaming_mode):
//
//  1. create a card entity and reply to the user's message with it, once
//     the first answer text arrives or the model has worked a few seconds;
//  2. replace its markdown element with the answer so far plus the current
//     status while the model works;
//  3. when the stored reply is sent, replace the element with it and close
//     streaming mode. The final reply stays the stored text: what the user
//     ends up with does not depend on what was streamed.
//
// Any CardKit failure falls back to the plain reply, so streaming never
// costs a reply. It needs the 创建与更新卡片 (cardkit:card:write) permission;
// without it the first attempt fails and the connection stops trying.
//
// ponytail: stream state lives in this process. A turn interrupted by a
// crash leaves its card mid-stream (Feishu closes streaming mode after ten
// minutes); the new owner replies with the interruption notice as usual.
// Persisting the card ID would let it finish the card instead.

const (
	feishuStreamElement = "answer"
	// feishuStreamDelay shows a card before the first text when the model
	// is slow, so the user sees the request was taken.
	feishuStreamDelay = 2 * time.Second
	// feishuStreamInterval bounds element updates per card.
	feishuStreamInterval = 600 * time.Millisecond
	// feishuStreamMaxRunes keeps the streamed element well inside card limits.
	feishuStreamMaxRunes = 12000
)

type feishuStream struct {
	mu        sync.Mutex
	cardID    string
	messageID string
	seq       int
	shown     string
	finished  bool
	failed    bool
}

func (s *feishuStream) next() int {
	s.seq++
	return s.seq
}

func (c *feishuConn) stream(id string) *feishuStream {
	value, _ := c.streams.LoadOrStore(id, &feishuStream{})
	return value.(*feishuStream)
}

// progressTurn streams one chat turn into a card (see the file comment).
func (c *feishuConn) progressTurn(ctx context.Context, item domain.BotInteraction) (context.Context, func()) {
	if c.cardkitOff.Load() || item.ReplyRoute == "" {
		return ctx, func() {}
	}
	type update struct {
		status, answer string
	}
	var (
		mu     sync.Mutex
		latest = update{status: "正在理解你的请求"}
		dirty  = make(chan struct{}, 1)
	)
	set := func(apply func(*update)) {
		mu.Lock()
		apply(&latest)
		mu.Unlock()
		select {
		case dirty <- struct{}{}:
		default:
		}
	}
	done, stopped := make(chan struct{}), make(chan struct{})
	state := c.stream(item.ID)
	go func() {
		defer close(stopped)
		started := time.Now()
		delay := time.NewTimer(feishuStreamDelay)
		defer delay.Stop()
		tick := time.NewTicker(feishuStreamInterval)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-dirty:
				continue
			case <-delay.C:
			case <-tick.C:
			}
			mu.Lock()
			cur := latest
			mu.Unlock()
			if cur.answer == "" && time.Since(started) < feishuStreamDelay {
				continue
			}
			if err := c.pushStream(ctx, item, state, feishuStreamBody(cur.answer, cur.status, int(time.Since(started).Seconds()))); err != nil {
				return
			}
		}
	}()
	ctx = context.WithValue(ctx, progressKey{}, func(status string) { set(func(u *update) { u.status = status }) })
	ctx = context.WithValue(ctx, answerKey{}, func(text string) { set(func(u *update) { u.answer = text }) })
	return ctx, func() { close(done); <-stopped }
}

// feishuStreamBody is the streamed element: the answer so far, then the
// current status in a quote line.
func feishuStreamBody(answer, status string, waited int) string {
	answer = strings.TrimSpace(answer)
	if r := []rune(answer); len(r) > feishuStreamMaxRunes {
		answer = "…" + string(r[len(r)-feishuStreamMaxRunes:])
	}
	line := "> " + status + "…"
	if waited >= 5 {
		line += "（已用 " + itoa(waited) + " 秒）"
	}
	if answer == "" {
		return line
	}
	return answer + "\n\n" + line
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// pushStream creates the card on first use, then replaces its element.
func (c *feishuConn) pushStream(ctx context.Context, item domain.BotInteraction, s *feishuStream, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished || s.failed {
		return errors.New("stream closed")
	}
	if body == s.shown {
		return nil
	}
	if s.cardID == "" {
		cardID, messageID, err := c.openStreamCard(ctx, item, body)
		if err != nil {
			s.failed = true
			log.Printf("feishu stream card unavailable id=%s err=%v", item.ID, err)
			return err
		}
		s.cardID, s.messageID, s.seq, s.shown = cardID, messageID, 1, body
		return nil
	}
	if err := c.streamContent(ctx, s.cardID, body, s.next()); err != nil {
		// Keep the card; the final reply retries the update once.
		log.Printf("feishu stream update failed id=%s err=%v", item.ID, err)
		return nil
	}
	s.shown = body
	return nil
}

func feishuStreamCardJSON(body string) string {
	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"streaming_mode":   true,
			"update_multi":     true,
			"summary":          map[string]string{"content": "正在生成回复…"},
			"streaming_config": map[string]any{"print_frequency_ms": map[string]int{"default": 30}, "print_step": map[string]int{"default": 2}},
		},
		"body": map[string]any{"elements": []map[string]any{{"tag": "markdown", "element_id": feishuStreamElement, "content": body}}},
	}
	raw, _ := json.Marshal(card)
	return string(raw)
}

// openStreamCard creates the card entity and replies to the user's message
// with it. The reply carries a uuid derived from the interaction, so a
// retried request cannot post a second card.
func (c *feishuConn) openStreamCard(ctx context.Context, item domain.BotInteraction, body string) (string, string, error) {
	created, err := c.api.Cardkit.V1.Card.Create(ctx, larkcardkit.NewCreateCardReqBuilder().
		Body(larkcardkit.NewCreateCardReqBodyBuilder().Type("card_json").Data(feishuStreamCardJSON(body)).Build()).Build())
	if err != nil {
		return "", "", err
	}
	if !created.Success() || created.Data == nil || deref(created.Data.CardId) == "" {
		if created.Code != 0 && !feishuRetryable[created.Code] {
			// Missing permission or CardKit disabled for the app: stop
			// trying on this connection.
			c.cardkitOff.Store(true)
		}
		return "", "", errors.New("创建卡片失败：" + created.Msg)
	}
	cardID := deref(created.Data.CardId)
	content, _ := json.Marshal(map[string]any{"type": "card", "data": map[string]string{"card_id": cardID}})
	reqBody := larkim.NewReplyMessageReqBodyBuilder().MsgType("interactive").Content(string(content)).Uuid(feishuStreamUUID(item.ID)).Build()
	resp, err := c.api.Im.V1.Message.Reply(ctx, larkim.NewReplyMessageReqBuilder().MessageId(item.ReplyRoute).Body(reqBody).Build())
	if err != nil {
		return "", "", err
	}
	if !resp.Success() {
		return "", "", errors.New("发送卡片失败：" + resp.Msg)
	}
	messageID := ""
	if resp.Data != nil {
		messageID = deref(resp.Data.MessageId)
	}
	return cardID, messageID, nil
}

// feishuStreamUUID fits Feishu's 50-character uuid limit.
func feishuStreamUUID(id string) string {
	out := "stream-" + id
	if len(out) > 50 {
		out = out[:50]
	}
	return out
}

func (c *feishuConn) streamContent(ctx context.Context, cardID, body string, seq int) error {
	resp, err := c.api.Cardkit.V1.CardElement.Content(ctx, larkcardkit.NewContentCardElementReqBuilder().CardId(cardID).ElementId(feishuStreamElement).
		Body(larkcardkit.NewContentCardElementReqBodyBuilder().Content(body).Sequence(seq).Build()).Build())
	if err != nil {
		return err
	}
	if !resp.Success() {
		return errors.New(resp.Msg)
	}
	return nil
}

// finishStream puts the final text into the streamed card and closes
// streaming mode. ok=false means there is no usable card and the caller
// sends a normal reply instead.
func (c *feishuConn) finishStream(ctx context.Context, id, text string) (SendResult, bool) {
	value, found := c.streams.Load(id)
	if !found {
		return SendResult{}, false
	}
	s := value.(*feishuStream)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cardID == "" {
		return SendResult{}, false
	}
	if s.finished {
		// A retried send of the same reply.
		return SendResult{Outcome: Delivered, PlatformMessageID: s.messageID}, true
	}
	if err := c.streamContent(ctx, s.cardID, text, s.next()); err != nil {
		log.Printf("feishu stream final update failed card=%s err=%v", s.cardID, err)
		return SendResult{}, false
	}
	summary := []rune(strings.Join(strings.Fields(text), " "))
	if len(summary) > 60 {
		summary = summary[:60]
	}
	settings, _ := json.Marshal(map[string]any{"config": map[string]any{"streaming_mode": false, "summary": map[string]string{"content": string(summary)}}})
	if resp, err := c.api.Cardkit.V1.Card.Settings(ctx, larkcardkit.NewSettingsCardReqBuilder().CardId(s.cardID).
		Body(larkcardkit.NewSettingsCardReqBodyBuilder().Settings(string(settings)).Sequence(s.next()).Build()).Build()); err != nil || !resp.Success() {
		// The text is already in place; Feishu closes streaming mode itself.
		log.Printf("feishu stream close failed card=%s err=%v", s.cardID, err)
	}
	s.finished = true
	return SendResult{Outcome: Delivered, PlatformMessageID: s.messageID}, true
}

// dropStream forgets a finished turn's stream state.
func (c *feishuConn) dropStream(id string) { c.streams.Delete(id) }
