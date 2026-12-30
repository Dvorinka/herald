package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

func (h *handlers) registerThresholdRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/alert-thresholds", need(apikey.SettingsAdmin), h.getThresholds)
	v1.PATCH("/settings/alert-thresholds", need(apikey.SettingsAdmin), h.patchThresholds)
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
	BounceRate      *float64  `json:"bounce_rate"`
	ComplaintRate   *float64  `json:"complaint_rate"`
	MinSampleSize   *int      `json:"min_sample_size"`
	AlertEmails     *[]string `json:"alert_emails"`
	AlertWebhookURL *string   `json:"alert_webhook_url"`
}

func (h *handlers) patchThresholds(c *gin.Context) {
	var req thresholdsRequest
	if err := c.ShouldBindJSON(&req); err != nil || (req.BounceRate == nil && req.ComplaintRate == nil && req.MinSampleSize == nil && req.AlertEmails == nil && req.AlertWebhookURL == nil) {
		fail(c, http.StatusBadRequest, "invalid_request", "bounce_rate, complaint_rate, min_sample_size, alert_emails and/or alert_webhook_url are required.")
		return
	}
	if req.MinSampleSize != nil && (*req.MinSampleSize < 1 || *req.MinSampleSize > store.MaxAlertMinSampleSize) {
		fail(c, http.StatusBadRequest, "invalid_request", "min_sample_size must be between 1 and 100000.")
		return
	}
	// A non-empty alert webhook is an outbound POST target, so it gets the
	// same public-address resolution check as a webhook endpoint URL. The
	// store still validates the syntactic shape for non-HTTP callers.
	if req.AlertWebhookURL != nil && *req.AlertWebhookURL != "" && store.ValidAlertWebhookURL(*req.AlertWebhookURL) {
		if err := h.webhookGuard.ValidateURL(c.Request.Context(), *req.AlertWebhookURL); err != nil {
			fail(c, http.StatusBadRequest, "invalid_webhook_url", "The alert webhook URL must resolve only to public IP addresses. Private, loopback, link-local and metadata-service addresses are blocked unless the operator explicitly allowlists them.")
			return
		}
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
	if req.MinSampleSize != nil {
		cur.MinSampleSize = *req.MinSampleSize
	}
	if req.AlertEmails != nil {
		cur.AlertEmails = *req.AlertEmails
	}
	if req.AlertWebhookURL != nil {
		cur.AlertWebhookURL = *req.AlertWebhookURL
	}
	out, err := h.store.SetAlertThresholds(c.Request.Context(), keyOf(c).ProjectID, cur, actorOf(c))
	if err != nil {
		if err == store.ErrInvalidThresholds {
			fail(c, http.StatusBadRequest, "invalid_request", "Alert rates must be greater than 0 and at most 1, min_sample_size must be between 1 and 100000, alert_emails must be plain addresses (at most 20), and alert_webhook_url must be an http or https URL.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "set alert thresholds", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update alert thresholds. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, out)
}
