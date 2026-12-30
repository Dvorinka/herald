package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/store"
)

// mailgunWebhook receives Mailgun delivery events for one provider
// row. It lives outside the apiKey group: when the row stores a
// signing_key, the Mailgun signature (HMAC-SHA256 of timestamp+token)
// must verify; without one the unguessable provider row id in the
// path is the credential, the same optional-auth philosophy as
// Postmark without its Basic Auth pair. Events apply through the same
// feedback service as SES SNS notifications.
func (h *handlers) mailgunWebhook(c *gin.Context) {
	p, err := h.store.ProviderByID(c.Request.Context(), c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no mailgun provider with that id.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "The provider could not be read. Try again shortly.")
		return
	}
	if p.Type != "mailgun" {
		fail(c, http.StatusNotFound, "not_found", "There is no mailgun provider with that id.")
		return
	}
	creds, err := h.openCredentials(p)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Provider credentials cannot be read with this instance key.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body could not be read.")
		return
	}
	if creds.SigningKey != "" {
		if err := feedback.VerifyMailgunSignature(raw, creds.SigningKey); err != nil {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			fail(c, http.StatusUnauthorized, "unauthorized", "The Mailgun webhook signature is missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a signing key on this Mailgun provider.")
		return
	}
	svc := feedback.NewService(h.store, h.log, h.softBounceThreshold, h.secretKey, h.bounceDomain)
	if _, err := svc.HandleMailgun(c.Request.Context(), p.ProjectID, raw); err != nil {
		if errors.Is(err, feedback.ErrInvalidEvent) {
			fail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON Mailgun event.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "mailgun webhook failed", "error", err, "provider_id", p.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The event could not be processed. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
