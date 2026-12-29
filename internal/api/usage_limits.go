package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

func (h *handlers) registerUsageLimitRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/usage-limits", need(apikey.SettingsAdmin), h.getUsageLimits)
	v1.PATCH("/settings/usage-limits", need(apikey.SettingsAdmin), h.patchUsageLimits)
}

func (h *handlers) getUsageLimits(c *gin.Context) {
	out, err := h.store.GetUsageLimits(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get usage limits", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read usage limits. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *handlers) patchUsageLimits(c *gin.Context) {
	var req store.UsageLimitsPatch
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid usage limits JSON.")
		return
	}
	if req == (store.UsageLimitsPatch{}) {
		fail(c, http.StatusBadRequest, "invalid_request", "Give at least one usage limit to change.")
		return
	}
	out, err := h.store.PatchUsageLimits(c.Request.Context(), keyOf(c).ProjectID, req, actorOf(c))
	if errors.Is(err, store.ErrInvalidUsageLimits) {
		fail(c, http.StatusBadRequest, "invalid_request", "monthly_message_limit must be 0 to 100000000, sms_daily_limit and voice_daily_limit must be 0 to 100000, and usage_alert_percent must be 0 to 100.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no such project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "set usage limits", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update usage limits. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, out)
}
