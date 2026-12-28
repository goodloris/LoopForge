package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/notification"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
	"agentflow/internal/tracker"

	"github.com/gin-gonic/gin"
)

func featuresCall(t *testing.T, h *platformSettingsHandlers, user domain.User, method, body string) (int, platformFeaturesView) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/platform/features", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = authedRequest(t, req, user)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	h.features(c)
	var view platformFeaturesView
	_ = json.Unmarshal(w.Body.Bytes(), &view)
	return w.Code, view
}

// The switch is platform-level: only a platform administrator may read or
// change it through this endpoint.
func TestPlatformFeaturesRequirePlatformAdmin(t *testing.T) {
	_, h, admin, member := publicURLFixture(t, "")
	if code, _ := featuresCall(t, h, member, http.MethodGet, ""); code != http.StatusForbidden {
		t.Fatalf("GET as a plain member = %d", code)
	}
	if code, _ := featuresCall(t, h, member, http.MethodPut, `{"evolutionWorkbenchVisible":true}`); code != http.StatusForbidden {
		t.Fatalf("PUT as a plain member = %d", code)
	}
	if code, view := featuresCall(t, h, admin, http.MethodGet, ""); code != http.StatusOK || view.EvolutionWorkbenchVisible {
		t.Fatalf("GET as admin = %d %+v, want hidden by default", code, view)
	}
}

// Toggling the RSI workbench must not disturb the other settings in the same
// row, and a body without the field changes nothing.
func TestPlatformFeaturesToggleKeepsOtherSettings(t *testing.T) {
	s, h, admin, _ := publicURLFixture(t, "")
	if err := s.PutPlatformSettings(domain.PlatformSettings{PublicURL: "https://lf.example.com"}); err != nil {
		t.Fatal(err)
	}
	code, view := featuresCall(t, h, admin, http.MethodPut, `{"evolutionWorkbenchVisible":true}`)
	if code != http.StatusOK || !view.EvolutionWorkbenchVisible || view.UpdatedBy != "platform-admin" {
		t.Fatalf("enable = %d %+v", code, view)
	}
	stored := s.PlatformSettings()
	if !stored.EvolutionWorkbenchVisible || stored.PublicURL != "https://lf.example.com" {
		t.Fatalf("stored after enable = %+v", stored)
	}
	if code, view := featuresCall(t, h, admin, http.MethodPut, `{}`); code != http.StatusOK || !view.EvolutionWorkbenchVisible {
		t.Fatalf("empty body must keep the switch: %d %+v", code, view)
	}
	if code, view := featuresCall(t, h, admin, http.MethodPut, `{"evolutionWorkbenchVisible":false}`); code != http.StatusOK || view.EvolutionWorkbenchVisible {
		t.Fatalf("disable = %d %+v", code, view)
	}
	// Saving the public address must not reset the switch either.
	featuresCall(t, h, admin, http.MethodPut, `{"evolutionWorkbenchVisible":true}`)
	if code, _, _ := publicURLCall(t, h, admin, http.MethodPut, `{"value":"https://lf2.example.com"}`); code != http.StatusOK {
		t.Fatalf("save public url = %d", code)
	}
	if stored := s.PlatformSettings(); !stored.EvolutionWorkbenchVisible || stored.PublicURL != "https://lf2.example.com" {
		t.Fatalf("public url save reset the switch: %+v", stored)
	}
}

// Every member reads the effective switch from bootstrap; it is off until an
// administrator turns it on.
func TestBootstrapAdvertisesEvolutionWorkbenchSwitch(t *testing.T) {
	s, _, _, _ := publicURLFixture(t, "")
	h := New(s, engine.New(s, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "", "")
	boot := requestEmptyJSON[map[string]any](t, h, http.MethodGet, "/api/bootstrap", http.StatusOK)
	if boot["evolutionWorkbenchVisible"] != false {
		t.Fatalf("default evolutionWorkbenchVisible = %v, want false", boot["evolutionWorkbenchVisible"])
	}
	if boot["channelsVisible"] != false {
		t.Fatalf("default channelsVisible = %v, want false", boot["channelsVisible"])
	}
	if err := s.PutPlatformSettings(domain.PlatformSettings{EvolutionWorkbenchVisible: true}); err != nil {
		t.Fatal(err)
	}
	boot = requestEmptyJSON[map[string]any](t, h, http.MethodGet, "/api/bootstrap", http.StatusOK)
	if boot["evolutionWorkbenchVisible"] != true {
		t.Fatalf("enabled evolutionWorkbenchVisible = %v, want true", boot["evolutionWorkbenchVisible"])
	}
}

// 通道管理 has its own switch: hidden by default, toggled without touching
// the RSI workbench, and advertised to every member through bootstrap.
func TestPlatformFeaturesChannelsSwitch(t *testing.T) {
	s, h, admin, member := publicURLFixture(t, "")
	if code, view := featuresCall(t, h, admin, http.MethodGet, ""); code != http.StatusOK || view.ChannelsVisible {
		t.Fatalf("GET as admin = %d %+v, want channels hidden by default", code, view)
	}
	if code, _ := featuresCall(t, h, member, http.MethodPut, `{"channelsVisible":true}`); code != http.StatusForbidden {
		t.Fatalf("PUT channels as a plain member = %d", code)
	}
	featuresCall(t, h, admin, http.MethodPut, `{"evolutionWorkbenchVisible":true}`)
	code, view := featuresCall(t, h, admin, http.MethodPut, `{"channelsVisible":true}`)
	if code != http.StatusOK || !view.ChannelsVisible || !view.EvolutionWorkbenchVisible {
		t.Fatalf("enable channels = %d %+v, want both switches on", code, view)
	}
	if code, view := featuresCall(t, h, admin, http.MethodPut, `{"evolutionWorkbenchVisible":false}`); code != http.StatusOK || !view.ChannelsVisible {
		t.Fatalf("RSI switch reset channels: %d %+v", code, view)
	}

	server := New(s, engine.New(s, runtime.NewManager(filepath.Join(t.TempDir(), "workspaces"))), tracker.NewService(), "", "")
	boot := requestEmptyJSON[map[string]any](t, server, http.MethodGet, "/api/bootstrap", http.StatusOK)
	if boot["channelsVisible"] != true {
		t.Fatalf("bootstrap channelsVisible = %v, want true", boot["channelsVisible"])
	}
	if code, view := featuresCall(t, h, admin, http.MethodPut, `{"channelsVisible":false}`); code != http.StatusOK || view.ChannelsVisible {
		t.Fatalf("disable channels = %d %+v", code, view)
	}
	boot = requestEmptyJSON[map[string]any](t, server, http.MethodGet, "/api/bootstrap", http.StatusOK)
	if boot["channelsVisible"] != false {
		t.Fatalf("bootstrap channelsVisible after disable = %v, want false", boot["channelsVisible"])
	}
}

// enableAllBotChannels lets a test create Bots of every channel, which the
// platform otherwise limits to Feishu.
func enableAllBotChannels(t *testing.T, s *repo.Store) {
	t.Helper()
	settings := s.PlatformSettings()
	settings.BotChannels = []string{domain.BotChannelFeishu, domain.BotChannelWeCom, domain.BotChannelWeComWebhook, domain.BotChannelDingTalk}
	if err := s.PutPlatformSettings(settings); err != nil {
		t.Fatal(err)
	}
}

// Only Feishu is on until an administrator changes it; a selection is
// normalized, and turning every channel off is refused.
func TestPlatformFeaturesBotChannels(t *testing.T) {
	s, h, admin, _ := publicURLFixture(t, "")
	if code, view := featuresCall(t, h, admin, http.MethodGet, ""); code != http.StatusOK || !reflect.DeepEqual(view.BotChannels, []string{"feishu"}) {
		t.Fatalf("default = %d %+v", code, view.BotChannels)
	}
	code, view := featuresCall(t, h, admin, http.MethodPut, `{"botChannels":["dingtalk","feishu","dingtalk"]}`)
	if code != http.StatusOK || !reflect.DeepEqual(view.BotChannels, []string{"feishu", "dingtalk"}) {
		t.Fatalf("save = %d %+v", code, view.BotChannels)
	}
	for _, body := range []string{`{"botChannels":[]}`, `{"botChannels":["slack"]}`} {
		if code, _ := featuresCall(t, h, admin, http.MethodPut, body); code != http.StatusBadRequest {
			t.Fatalf("%s = %d", body, code)
		}
	}
	if got := s.PlatformSettings().EnabledBotChannels(); !reflect.DeepEqual(got, []string{"feishu", "dingtalk"}) {
		t.Fatalf("rejected saves changed the selection: %v", got)
	}
}

// A channel that is off cannot get a new Bot, but a Bot created while it was
// on stays editable after it is turned off.
func TestBotCreationFollowsChannelSwitch(t *testing.T) {
	s, err := repo.OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.PutProject(domain.Project{ID: "p", Name: "测试项目"}); err != nil {
		t.Fatal(err)
	}
	svc := notification.New(s)
	svc.Interactions.RegisterChannel(&webhookAPIChannel{})
	h := &notificationHandlers{deps: &deps{repo: s}, service: svc}
	g := gin.New()
	g.POST("/bots", h.bots)
	g.PUT("/bots/:id", h.bot)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		return rec
	}
	create := `{"projectId":"p","name":"群","channel":"wecom_webhook","secret":"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=example-webhook-key-0000","enabled":true}`
	if rsp := request("POST", "/bots", create); rsp.Code != http.StatusConflict || !strings.Contains(rsp.Body.String(), "channel_disabled") {
		t.Fatalf("create with the channel off = %d %s", rsp.Code, rsp.Body.String())
	}
	enableAllBotChannels(t, s)
	rsp := request("POST", "/bots", create)
	if rsp.Code != http.StatusOK {
		t.Fatalf("create with the channel on = %d %s", rsp.Code, rsp.Body.String())
	}
	var bot domain.NotificationBot
	_ = json.Unmarshal(rsp.Body.Bytes(), &bot)
	if err := s.PutPlatformSettings(domain.PlatformSettings{}); err != nil {
		t.Fatal(err)
	}
	if rsp := request("PUT", "/bots/"+bot.ID, `{"projectId":"p","name":"改名","channel":"wecom_webhook","enabled":true}`); rsp.Code != http.StatusOK {
		t.Fatalf("edit after the channel was turned off = %d %s", rsp.Code, rsp.Body.String())
	}
}
