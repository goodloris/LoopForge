package botinteraction

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow/internal/domain"
)

// fakeCardKit records CardKit calls and message replies.
type fakeCardKit struct {
	mu         sync.Mutex
	createCode int
	created    int
	contents   []string
	seqs       []int
	settings   []string
	replies    []string // msg_type:uuid
	texts      []string
}

func (f *fakeCardKit) server(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, data any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": data})
	}
	mux.HandleFunc("/open-apis/auth/v3/tenant_access_token/internal", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-token", "expire": 7200})
	})
	mux.HandleFunc("/open-apis/cardkit/v1/cards", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Type, Data string }
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.createCode != 0 {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"code": f.createCode, "msg": "no permission"})
			return
		}
		if body.Type != "card_json" || !strings.Contains(body.Data, `"streaming_mode":true`) {
			t.Errorf("create card body = %+v", body)
		}
		f.created++
		ok(w, map[string]string{"card_id": "card_1"})
	})
	mux.HandleFunc("/open-apis/cardkit/v1/cards/card_1/elements/answer/content", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content  string
			Sequence int
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.contents, f.seqs = append(f.contents, body.Content), append(f.seqs, body.Sequence)
		f.mu.Unlock()
		ok(w, map[string]any{})
	})
	mux.HandleFunc("/open-apis/cardkit/v1/cards/card_1/settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Settings string }
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.settings = append(f.settings, body.Settings)
		f.mu.Unlock()
		ok(w, map[string]any{})
	})
	mux.HandleFunc("/open-apis/im/v1/messages/", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MsgType string `json:"msg_type"`
			Content string `json:"content"`
			UUID    string `json:"uuid"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.replies = append(f.replies, body.MsgType+":"+body.UUID)
		f.texts = append(f.texts, body.Content)
		f.mu.Unlock()
		ok(w, map[string]string{"message_id": "om_" + body.MsgType})
	})
	return httptest.NewServer(mux)
}

func streamConn(t *testing.T, api *fakeCardKit) *feishuConn {
	srv := api.server(t)
	t.Cleanup(srv.Close)
	ch := newFeishuChannel()
	ch.base = srv.URL
	bot := domain.NotificationBot{ID: "cfg", Channel: domain.BotChannelFeishu, BotID: "cli_app"}
	return &feishuConn{channel: ch, bot: bot, api: ch.client(bot, Credential{Secret: "s"})}
}

func TestFeishuStreamingReply(t *testing.T) {
	api := &fakeCardKit{}
	conn := streamConn(t, api)
	item := domain.BotInteraction{ID: "bi-1", ReplyRoute: "om_user"}
	ctx, stop := conn.progressTurn(context.Background(), item)
	ReportProgress(ctx, "正在查询平台数据")
	ReportAnswer(ctx, "LOOP-7 正在")
	time.Sleep(3 * feishuStreamInterval)
	ReportAnswer(ctx, "LOOP-7 正在测试验证节点")
	time.Sleep(3 * feishuStreamInterval)
	stop()

	res := conn.Reply(context.Background(), OutboundMessage{InteractionID: "bi-1", Text: "LOOP-7 正在测试验证节点，预计今天完成。", SendKey: "k", Route: ReplyRoute{MessageID: "om_user"}})
	api.mu.Lock()
	defer api.mu.Unlock()
	if res.Outcome != Delivered || res.PlatformMessageID != "om_interactive" {
		t.Fatalf("final = %+v", res)
	}
	if api.created != 1 || len(api.replies) != 1 || api.replies[0] != "interactive:stream-bi-1" {
		t.Fatalf("one card reply expected: created=%d replies=%v", api.created, api.replies)
	}
	last := api.contents[len(api.contents)-1]
	if last != "LOOP-7 正在测试验证节点，预计今天完成。" {
		t.Fatalf("final content = %q (all %q)", last, api.contents)
	}
	if !strings.Contains(strings.Join(api.contents, "|"), "LOOP-7 正在测试验证节点\n\n> 正在查询平台数据") {
		t.Fatalf("intermediate text not streamed: %q", api.contents)
	}
	for i := 1; i < len(api.seqs); i++ {
		if api.seqs[i] <= api.seqs[i-1] {
			t.Fatalf("sequence not increasing: %v", api.seqs)
		}
	}
	if len(api.settings) != 1 || !strings.Contains(api.settings[0], `"streaming_mode":false`) {
		t.Fatalf("settings = %v", api.settings)
	}
}

// Without CardKit permission the turn falls back to the plain reply, and
// the connection stops trying.
func TestFeishuStreamingFallsBackWithoutCardKit(t *testing.T) {
	api := &fakeCardKit{createCode: 99991672}
	conn := streamConn(t, api)
	ctx, stop := conn.progressTurn(context.Background(), domain.BotInteraction{ID: "bi-2", ReplyRoute: "om_user"})
	ReportAnswer(ctx, "部分回答")
	time.Sleep(3 * feishuStreamInterval)
	stop()
	res := conn.Reply(context.Background(), OutboundMessage{InteractionID: "bi-2", Text: "完整回答", SendKey: "k2", Route: ReplyRoute{MessageID: "om_user"}})
	api.mu.Lock()
	defer api.mu.Unlock()
	if res.Outcome != Delivered || len(api.replies) != 1 || api.replies[0] != "text:k2" || !strings.Contains(api.texts[0], "完整回答") {
		t.Fatalf("fallback = %+v replies=%v texts=%v", res, api.replies, api.texts)
	}
	if !conn.cardkitOff.Load() {
		t.Fatal("refused CardKit should stop streaming on this connection")
	}
}
