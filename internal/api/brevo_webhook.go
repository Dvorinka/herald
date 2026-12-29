package api

import (
	"crypto/subtle"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/store"
)

// brevoWebhook receives Brevo delivery events for one provider row,
// mirroring postmarkWebhook: outside the apiKey group, the row's
// optional HTTP Basic Auth pair when configured, otherwise the
// unguessable provider row id in the path is the credential. Events
// apply through the same feedback service as SES SNS notifications.
func (h *handlers) brevoWebhook(c *gin.Context) {
	p, err := h.store.ProviderByID(c.Request.Context(), c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no brevo provider with that id.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "The provider could not be read. Try again shortly.")
		return
	}
	if p.Type != "brevo" {
		fail(c, http.StatusNotFound, "not_found", "There is no brevo provider with that id.")
		return
	}
	creds, err := h.openCredentials(p)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Provider credentials cannot be read with this instance key.")
		return
	}
	if creds.WebhookUsername != "" {
		user, pass, ok := c.Request.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(user), []byte(creds.WebhookUsername)) != 1 || subtle.ConstantTimeCompare([]byte(pass), []byte(creds.WebhookPassword)) != 1 {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			c.Header("WWW-Authenticate", `Basic realm="herald-brevo-webhook"`)
			fail(c, http.StatusUnauthorized, "unauthorized", "The Brevo webhook credentials are missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires webhook credentials on this Brevo provider.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body could not be read.")
		return
	}
	svc := feedback.NewService(h.store, h.log, h.softBounceThreshold, h.secretKey, h.bounceDomain)
	if _, err := svc.HandleBrevo(c.Request.Context(), p.ProjectID, raw); err != nil {
		if errors.Is(err, feedback.ErrInvalidBrevoEvent) {
			fail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON Brevo event.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "brevo webhook failed", "error", err, "provider_id", p.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The event could not be processed. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
