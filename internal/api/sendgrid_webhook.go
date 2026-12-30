// SendGrid Event Webhook receiver (see docs/transports.md).
package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/store"
)

// sendgridWebhook receives SendGrid Event Webhook batches for one
// provider row. It lives outside the apiKey group: when the row
// stores a public_key, the SendGrid ECDSA signature
// (X-Twilio-Email-Event-Webhook-Signature over timestamp+body) must
// verify against it; without one the unguessable provider row id in
// the path is the only credential, the same optional-auth philosophy
// as Postmark without its Basic Auth pair. Events apply through the
// same feedback service as SES SNS notifications.
func (h *handlers) sendgridWebhook(c *gin.Context) {
	p, err := h.store.ProviderByID(c.Request.Context(), c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no sendgrid provider with that id.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "The provider could not be read. Try again shortly.")
		return
	}
	if p.Type != "sendgrid" {
		fail(c, http.StatusNotFound, "not_found", "There is no sendgrid provider with that id.")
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
	if creds.WebhookPublicKey != "" {
		ts := c.GetHeader("X-Twilio-Email-Event-Webhook-Timestamp")
		sig := c.GetHeader("X-Twilio-Email-Event-Webhook-Signature")
		if err := feedback.VerifySendGridSignature(raw, ts, sig, creds.WebhookPublicKey); err != nil {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			fail(c, http.StatusUnauthorized, "unauthorized", "The SendGrid webhook signature is missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a public key on this SendGrid provider.")
		return
	}
	svc := feedback.NewService(h.store, h.log, h.softBounceThreshold, h.secretKey, h.bounceDomain)
	if _, err := svc.HandleSendGrid(c.Request.Context(), p.ProjectID, raw); err != nil {
		if errors.Is(err, feedback.ErrInvalidEvent) {
			fail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON SendGrid event batch.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "sendgrid webhook failed", "error", err, "provider_id", p.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The event could not be processed. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
