package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/feedback"
)

const snsHTTPTimeout = 15 * time.Second

// sesFeedback is the SNS subscription target for SES delivery feedback. It
// is unauthenticated by design — the SNS signature and the configured topic
// ARN are the credentials — so it lives outside the /v1 apiKey group.
func (h *handlers) sesFeedback(c *gin.Context) {
	if h.sesTopicARN == "" {
		fail(c, http.StatusServiceUnavailable, "unavailable", "SES feedback is not configured on this instance.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body could not be read.")
		return
	}
	var env feedback.SNSEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON SNS message.")
		return
	}
	svc := feedback.NewService(h.store, h.log, h.softBounceThreshold, h.secretKey, h.bounceDomain)
	client := h.feedbackClient
	if client == nil {
		client = h.webhookGuard.HTTPClient(snsHTTPTimeout)
	}
	_, err = svc.HandleSNS(c.Request.Context(), client, h.sesTopicARN, env)
	if err != nil {
		if errors.Is(err, feedback.ErrAuth) {
			// A bad signature or foreign topic is an auth failure, not a
			// retryable error: SNS should not keep redelivering it.
			h.log.WarnContext(c.Request.Context(), "ses feedback rejected", "error", err, "type", env.Type)
			fail(c, http.StatusUnauthorized, "unauthorized", "The SNS message could not be authenticated.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "ses feedback failed", "error", err, "type", env.Type)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The feedback could not be processed. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
