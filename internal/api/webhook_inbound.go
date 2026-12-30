package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/store"
)

// webhookInbound is the delivery endpoint of one webhook mapper
// source: the token in the path names the source (like a push
// source's token), the JSON body is mapped to a raw message plus
// envelope recipients by the source's mapper config, and the
// result commits through the one accept path before the 202. Any
// mapping or store failure answers before acknowledgement (400 for
// mapping problems the sender can fix, 503 for store failures so
// the pusher retries).
func (h *handlers) webhookInbound(c *gin.Context) {
	ctx := c.Request.Context()
	token := c.Param("token")
	if !apikey.PlausibleSourceToken(token) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook source with that token.")
		return
	}
	src, err := h.store.GetInboundSourceByTokenHashAndType(ctx, apikey.Hash(token), store.InboundSourceWebhook)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook source with that token.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read webhook source", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The delivery could not be checked; it was not acknowledged.")
		return
	}
	jsonLimit := ((h.inboundMaxBytes+2)/3)*4 + 64*1024
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, jsonLimit+1))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body could not be read.")
		return
	}
	if int64(len(body)) > jsonLimit {
		fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The request body is over the configured size limit.")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON object.")
		return
	}
	creds, err := h.storedCredentials(src)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored source credentials.")
		return
	}
	mapper, err := parseWebhookMapper(creds.MapperJSON)
	if err != nil {
		h.log.ErrorContext(ctx, "webhook source mapper misconfigured", "source", src.ID, "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The webhook source is misconfigured; it was not acknowledged.")
		return
	}
	raw, recipients, err := applyWebhookMapper(mapper, payload)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_mapping", err.Error())
		return
	}
	if int64(len(raw)) > h.inboundMaxBytes {
		fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The mapped message is over the configured size limit.")
		return
	}
	if len(recipients) == 0 {
		fail(c, http.StatusBadRequest, "invalid_recipient", "The mapped message names no envelope recipients.")
		return
	}
	if len(recipients) > maxInboundRecipients {
		fail(c, http.StatusBadRequest, "invalid_recipient", "At most 100 envelope recipients are accepted.")
		return
	}
	recipients, err = parseAddressList(recipients)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_recipient", "Every recipient must be an email address.")
		return
	}
	disabled, err := h.allReceivingDisabled(ctx, src.ProjectID, recipients)
	if err != nil {
		h.log.ErrorContext(ctx, "read recipient domain", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be checked; it was not acknowledged.")
		return
	}
	if disabled {
		fail(c, http.StatusForbidden, "domain_receiving_disabled", "Receiving is disabled for every recipient domain. Nothing was stored; retry after the operator re-enables receiving.")
		return
	}
	m, duplicate, err := inbound.AcceptPushed(ctx, h.store, src.ProjectID, store.InboundSourceWebhook, recipients, raw, "", c.ClientIP())
	if err != nil {
		h.log.ErrorContext(ctx, "accept webhook inbound", "source", src.ID, "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be stored; it was not acknowledged.")
		return
	}
	if !duplicate {
		h.processDSN(ctx, src.ProjectID, recipients, raw)
	}
	if err := h.store.TouchInboundSource(ctx, src.ID); err != nil {
		h.log.WarnContext(ctx, "touch webhook source", "source", src.ID, "error", err)
	}
	c.JSON(http.StatusAccepted, gin.H{"id": m.ID, "duplicate": duplicate, "status": "accepted"})
}
