package api

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/store"
)

// resendWebhook receives Resend delivery events for one provider
// row. It lives outside the apiKey group: when the row stores a
// signing_key, the Svix signature (svix-id/svix-timestamp/
// svix-signature headers over the raw body) must verify within the
// Svix tolerance window; without one the unguessable provider row id
// in the path is the credential, the same optional-auth philosophy
// as Mailgun without its signing key. Events apply through the same
// feedback service as SES SNS notifications, correlated by the
// herald_email_id tag sent on the send or by Resend's email id.
func (h *handlers) resendWebhook(c *gin.Context) {
	p, err := h.store.ProviderByID(c.Request.Context(), c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no resend provider with that id.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "The provider could not be read. Try again shortly.")
		return
	}
	if p.Type != "resend" {
		fail(c, http.StatusNotFound, "not_found", "There is no resend provider with that id.")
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
		if err := feedback.VerifySvixSignature(c.Request.Header, raw, creds.SigningKey, time.Now()); err != nil {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			fail(c, http.StatusUnauthorized, "unauthorized", "The Resend webhook signature is missing, stale or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a signing key on this Resend provider.")
		return
	}
	svc := feedback.NewService(h.store, h.log, h.softBounceThreshold, h.secretKey, h.bounceDomain)
	if _, err := svc.HandleResend(c.Request.Context(), p.ProjectID, c.GetHeader("svix-id"), raw); err != nil {
		if errors.Is(err, feedback.ErrInvalidResendEvent) {
			fail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON Resend event.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "resend webhook failed", "error", err, "provider_id", p.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The event could not be processed. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
