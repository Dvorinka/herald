package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

func (h *handlers) registerRetentionRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/retention", need(apikey.SettingsAdmin), h.getRetention)
	v1.PATCH("/settings/retention", need(apikey.SettingsAdmin), h.patchRetention)
}

func (h *handlers) getRetention(c *gin.Context) {
	r, err := h.store.GetRetention(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get retention", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read retention settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, r)
}

type retentionRequest struct {
	InboundDays  *int `json:"inbound_days"`
	OutboundDays *int `json:"outbound_days"`
}

func (h *handlers) patchRetention(c *gin.Context) {
	var req retentionRequest
	if err := c.ShouldBindJSON(&req); err != nil || (req.InboundDays == nil && req.OutboundDays == nil) {
		fail(c, http.StatusBadRequest, "invalid_request", "inbound_days and/or outbound_days (integer days, 0-36500) are required.")
		return
	}
	cur, err := h.store.GetRetention(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read retention settings. Try again shortly.")
		return
	}
	if req.InboundDays != nil {
		cur.InboundDays = *req.InboundDays
	}
	if req.OutboundDays != nil {
		cur.OutboundDays = *req.OutboundDays
	}
	out, err := h.store.SetRetention(c.Request.Context(), keyOf(c).ProjectID, cur, actorOf(c))
	if err != nil {
		if err == store.ErrInvalidRetention {
			fail(c, http.StatusBadRequest, "invalid_request", "Retention days must be between 0 and 36500.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "set retention", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update retention settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, out)
}
