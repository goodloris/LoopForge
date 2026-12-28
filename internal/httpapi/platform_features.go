package httpapi

import (
	"net/http"

	"agentflow/internal/domain"

	"github.com/gin-gonic/gin"
)

// 平台管理 → 功能开关. Platform-wide display switches stored in
// platform_settings, read on use so a change applies on the next page load.

type platformFeaturesView struct {
	// EvolutionWorkbenchVisible shows the RSI workbench in the web UI.
	EvolutionWorkbenchVisible bool `json:"evolutionWorkbenchVisible"`
	// ChannelsVisible shows 通道管理 (Bot channels) in the web UI.
	ChannelsVisible bool `json:"channelsVisible"`
	// BotChannels are the channels a new Bot may use (Feishu by default).
	BotChannels []string `json:"botChannels"`
	UpdatedBy   string   `json:"updatedBy,omitempty"`
	UpdatedAt   string   `json:"updatedAt,omitempty"`
}

func (h *platformSettingsHandlers) featuresView() platformFeaturesView {
	settings := h.repo.PlatformSettings()
	out := platformFeaturesView{EvolutionWorkbenchVisible: settings.EvolutionWorkbenchVisible, ChannelsVisible: settings.ChannelsVisible, BotChannels: settings.EnabledBotChannels(), UpdatedBy: settings.UpdatedBy}
	if !settings.UpdatedAt.IsZero() {
		out.UpdatedAt = settings.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	return out
}

// features serves the switches: GET shows them, PUT changes the ones present
// in the body. Both are platform-administrator only; every signed-in user
// reads the effective values from /api/bootstrap.
func (h *platformSettingsHandlers) features(c *gin.Context) {
	if c.Request.Method == http.MethodPut {
		h.saveFeatures(c)
		return
	}
	if !h.isPlatformAdmin(c.Request) {
		c.JSON(http.StatusForbidden, gin.H{"error": "只有平台管理员可以查看平台功能开关"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, h.featuresView())
}

func (h *platformSettingsHandlers) saveFeatures(c *gin.Context) {
	if !h.platformAdminWrite(c) {
		return
	}
	var input struct {
		EvolutionWorkbenchVisible *bool     `json:"evolutionWorkbenchVisible"`
		ChannelsVisible           *bool     `json:"channelsVisible"`
		BotChannels               *[]string `json:"botChannels"`
	}
	if !decodeLimit(c, &input, 4<<10) {
		return
	}
	settings := h.repo.PlatformSettings()
	if input.EvolutionWorkbenchVisible != nil {
		settings.EvolutionWorkbenchVisible = *input.EvolutionWorkbenchVisible
	}
	if input.ChannelsVisible != nil {
		settings.ChannelsVisible = *input.ChannelsVisible
	}
	if input.BotChannels != nil {
		channels, err := domain.NormalizeBotChannels(*input.BotChannels)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		settings.BotChannels = channels
	}
	settings.UpdatedBy = ""
	if user, ok := h.requestUser(c.Request, true); ok {
		settings.UpdatedBy = user.LoginName
	}
	if err := h.repo.PutPlatformSettings(settings); err != nil {
		respond(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, h.featuresView())
}
