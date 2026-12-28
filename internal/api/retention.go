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

func (h *handlers) patchRetention(c *gin.Context) {
	var req store.RetentionPatch
	if err := c.ShouldBindJSON(&req); err != nil || (req.InboundDays == nil && req.OutboundDays == nil && req.ExpireAttachments == nil) {
		fail(c, http.StatusBadRequest, "invalid_request", "Set inbound_days, outbound_days or expire_attachments.")
		return
	}
	out, err := h.store.PatchRetention(c.Request.Context(), keyOf(c).ProjectID, req, actorOf(c))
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
