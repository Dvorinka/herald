package api

import (
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/store"
)

// vonageSMSStatus receives Vonage's delivery-receipt (DLR) callback for
// one vonage sender: POST /v1/sms-gateway/vonage/{sender_id}/status with
// Vonage's receipt params (messageId, status, err-code, msisdn, ...),
// as form fields or query parameters (Vonage sends GET or POST depending
// on the webhook configuration; this route is the POST form, and query
// parameters are merged so ?secret= rides along).
//
// Auth: Vonage receipt webhooks are unsigned by default (an optional
// signed "sig" variant exists but needs a signature secret configured
// Vonage-side; not used here). House style for provider callbacks whose
// provider cannot sign is the path-credential pattern (Postmark/Brevo
// webhooks without Basic Auth): the unguessable sender id in the path is
// the credential. On top of that, a vonage sender may set
// config.callback_secret; when set, the callback must also carry
// ?secret=<that value> (constant-time compared, 401 otherwise) — the
// same optional-auth stance as Postmark's webhook_username/password.
// Unknown, non-vonage or disabled senders answer 404.
//
// The transition is applied (store-side, where terminal stickiness
// lives) before the 200; a storage failure answers 503 so Vonage
// retries. An unknown messageId is a verified callback herald holds no
// message for — answered 200 and ignored (callback races and
// same-account sends outside herald are normal, a non-2xx would only
// buy retries). Mapping (Vonage DLR statuses): delivered -> delivered;
// failed/rejected/expired -> failed; accepted -> stamps sent_at;
// buffered/unknown are no-ops. A failed transition whose err-code is a
// permanent-recipient class (see vonageDLRSuppressCodes) also suppresses
// the number.
func (h *handlers) vonageSMSStatus(c *gin.Context) {
	ctx := c.Request.Context()
	snd, err := h.store.SMSSenderByID(ctx, c.Param("sender_id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && (snd.Kind != "vonage" || !snd.Enabled)) {
		fail(c, http.StatusNotFound, "not_found", "There is no enabled vonage SMS sender with that id.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "vonage sms status sender lookup", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "The sender could not be read. Try again shortly.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The request body could not be read.")
		return
	}
	form, _ := url.ParseQuery(string(raw))
	params := c.Request.URL.Query()
	for k, vs := range form {
		params[k] = vs
	}
	if secret := h.smsCallbackSecret(snd); secret != "" {
		got := params.Get("secret")
		if len(got) != len(secret) || subtle.ConstantTimeCompare([]byte(got), []byte(secret)) != 1 {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			fail(c, http.StatusUnauthorized, "unauthorized", "The Vonage callback secret is missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a callback secret on this Vonage SMS sender.")
		return
	}
	messageID := strings.TrimSpace(params.Get("messageId"))
	if messageID == "" {
		messageID = strings.TrimSpace(params.Get("message-id"))
	}
	status := strings.ToLower(strings.TrimSpace(params.Get("status")))
	if messageID == "" || utf8.RuneCountInString(messageID) > 255 || status == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "messageId and status are required.")
		return
	}
	errCode := strings.TrimSpace(params.Get("err-code"))
	if errCode == "" {
		errCode = strings.TrimSpace(params.Get("err_code"))
	}
	if _, _, err := h.store.ApplySMSProviderStatus(ctx, store.SMSProviderStatusInput{
		SenderID: snd.ID, ProviderMessageID: messageID, Status: status,
		Provider:          "vonage",
		ErrorCode:         errCode,
		SuppressRecipient: vonageDLRSuppressCodes[errCode],
	}); err != nil {
		h.log.ErrorContext(ctx, "apply vonage sms status", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID, "provider_message_id", messageID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The status could not be stored. Try again shortly.")
		return
	}
	c.Status(http.StatusOK)
}

// vonageDLRSuppressCodes are Vonage DLR err-codes (documented in the
// delivery-receipts guide) that mean the destination itself can never
// receive from this sender, so a failed transition carrying one also
// suppresses the number (type='sms'), mirroring the send-time permanent
// path: "3" absent subscriber - permanent ("should be removed from your
// database"), "4" call barred by user (permanent, remove), "9" illegal
// number (the user asked not to receive from this service — an opt-out
// class). Temporary codes ("2" absent subscriber - temporary, "7"
// handset busy, "8" network error) suppress nothing.
var vonageDLRSuppressCodes = map[string]bool{
	"3": true,
	"4": true,
	"9": true,
}

func (h *handlers) registerSMSVonageStatusRoute(r gin.IRouter) {
	r.POST("/v1/sms-gateway/vonage/:sender_id/status", h.vonageSMSStatus)
}
