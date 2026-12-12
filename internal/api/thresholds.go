package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

func (h *handlers) registerThresholdRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/alert-thresholds", need(apikey.Admin), h.getThresholds)
	v1.PATCH("/settings/alert-thresholds", need(apikey.Admin), h.patchThresholds)
}

func (h *handlers) getThresholds(c *gin.Context) {
	r, err := h.store.GetAlertThresholds(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get alert thresholds", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read alert thresholds. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, r)
}

type thresholdsRequest struct {
	BounceRate    *float64 `json:"bounce_rate"`
	ComplaintRate *float64 `json:"complaint_rate"`
}

func (h *handlers) patchThresholds(c *gin.Context) {
	var req thresholdsRequest
	if err := c.ShouldBindJSON(&req); err != nil || (req.BounceRate == nil && req.ComplaintRate == nil) {
		fail(c, http.StatusBadRequest, "invalid_request", "bounce_rate and/or complaint_rate (fractions, greater than 0 and at most 1) are required.")
		return
	}
	cur, err := h.store.GetAlertThresholds(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read alert thresholds. Try again shortly.")
		return
	}
	if req.BounceRate != nil {
		cur.BounceRate = *req.BounceRate
	}
	if req.ComplaintRate != nil {
		cur.ComplaintRate = *req.ComplaintRate
	}
	out, err := h.store.SetAlertThresholds(c.Request.Context(), keyOf(c).ProjectID, cur)
	if err != nil {
		if err == store.ErrInvalidThresholds {
			fail(c, http.StatusBadRequest, "invalid_request", "Alert rates must be greater than 0 and at most 1.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "set alert thresholds", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update alert thresholds. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, out)
}
