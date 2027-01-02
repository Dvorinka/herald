package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/smsprovider"
	"github.com/Dvorinka/herald/internal/store"
)

func (h *handlers) lookupEnabledSMSSender(c *gin.Context, wantKind, what string) (store.SMSSender, bool) {
	ctx := c.Request.Context()
	snd, err := h.store.SMSSenderByID(ctx, c.Param("sender_id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && (snd.Kind != wantKind || !snd.Enabled)) {
		fail(c, http.StatusNotFound, "not_found", "There is no enabled "+wantKind+" SMS sender with that id.")
		return snd, false
	}
	if err != nil {
		h.log.ErrorContext(ctx, wantKind+" sms "+what+" sender lookup", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "The sender could not be read. Try again shortly.")
		return snd, false
	}
	return snd, true
}

func secretMatches(want, got string) bool {
	return len(want) > 0 && len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func bearerOrQuerySecret(c *gin.Context) string {
	if tok, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer "); ok && strings.TrimSpace(tok) != "" {
		return strings.TrimSpace(tok)
	}
	return c.Query("secret")
}

func requestFullURL(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	u := scheme + "://" + c.Request.Host + c.Request.URL.EscapedPath()
	if c.Request.URL.RawQuery != "" {
		u += "?" + c.Request.URL.RawQuery
	}
	return u
}

func filterHTTPMediaURLs(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		u = strings.TrimSpace(u)
		if u == "" || len(u) > 2048 {
			continue
		}
		parsed, err := url.Parse(u)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			continue
		}
		out = append(out, u)
		if len(out) >= maxSMSMediaURLs {
			break
		}
	}
	return out
}

// --- Conversations API ---

func (h *handlers) listSMSConversations(c *gin.Context) {
	items, next, err := h.store.ListSMSConversationsPaged(
		c.Request.Context(),
		keyOf(c).ProjectID,
		strings.TrimSpace(c.Query("sender_id")),
		strings.TrimSpace(c.Query("q")),
		strings.TrimSpace(c.Query("cursor")),
		pageLimit(c),
	)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or malformed.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list sms conversations", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list SMS conversations. Try again shortly.")
		return
	}
	data := make([]gin.H, 0, len(items))
	for _, it := range items {
		data = append(data, gin.H{
			"peer_number":    it.PeerNumber,
			"sender_id":      nullablePtr(it.SenderID),
			"last_direction": it.LastDirection,
			"last_body":      it.LastBody,
			"last_status":    nullablePtr(it.LastStatus),
			"last_action":    nullablePtr(it.LastAction),
			"last_at":        it.LastAt,
			"message_count":  it.MessageCount,
			"outbound_count": it.OutboundCount,
			"inbound_count":  it.InboundCount,
			"unread_count":   it.UnreadCount,
			"contact_id":     nullablePtr(it.ContactID),
			"contact_name":   nullablePtr(it.ContactName),
			"suppressed":     it.Suppressed,
		})
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) markSMSConversationRead(c *gin.Context) {
	rawNumber := c.Param("number")
	if decoded, err := url.PathUnescape(rawNumber); err == nil {
		rawNumber = decoded
	}
	peer := normalizeInboundNumber(rawNumber)
	if !validInboundNumber(peer) {
		fail(c, http.StatusBadRequest, "invalid_request", "A valid phone number or originator is required.")
		return
	}
	updated, err := h.store.MarkSMSConversationRead(c.Request.Context(), keyOf(c).ProjectID, peer)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "mark sms conversation read", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the SMS conversation.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"peer_number": peer, "unread_count": 0, "updated": updated})
}

func (h *handlers) getSMSConversation(c *gin.Context) {
	rawNumber := c.Param("number")
	if decoded, err := url.PathUnescape(rawNumber); err == nil {
		rawNumber = decoded
	}
	peer := normalizeInboundNumber(rawNumber)
	if !validInboundNumber(peer) {
		fail(c, http.StatusBadRequest, "invalid_request", "A valid phone number or originator is required.")
		return
	}
	limit := 100
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			fail(c, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 200.")
			return
		}
		limit = n
	}
	conv, next, err := h.store.GetSMSConversationPaged(c.Request.Context(), keyOf(c).ProjectID, peer, strings.TrimSpace(c.Query("before")), limit)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or malformed.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get sms conversation", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS conversation. Try again shortly.")
		return
	}
	msgs := make([]gin.H, 0, len(conv.Messages))
	for _, m := range conv.Messages {
		msgs = append(msgs, gin.H{
			"id":                  m.ID,
			"direction":           m.Direction,
			"sender_id":           nullablePtr(m.SenderID),
			"from_number":         nullablePtr(m.FromNumber),
			"to_number":           nullablePtr(m.ToNumber),
			"body":                m.Body,
			"media_urls":          m.MediaURLs,
			"status":              nullablePtr(m.Status),
			"action":              nullablePtr(m.Action),
			"keyword":             nullablePtr(m.Keyword),
			"provider_message_id": nullablePtr(m.ProviderMessageID),
			"last_error":          nullablePtr(m.LastError),
			"created_at":          m.CreatedAt,
			"sent_at":             m.SentAt,
			"delivered_at":        m.DeliveredAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"peer_number": conv.PeerNumber,
		"suppressed":  conv.Suppressed,
		"messages":    msgs,
		"next_cursor": nullable(next),
	})
}

// --- Vonage MO inbound webhook ---

func (h *handlers) vonageSMSInbound(c *gin.Context) {
	snd, ok := h.lookupEnabledSMSSender(c, "vonage", "inbound")
	if !ok {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The request body could not be read.")
		return
	}
	params := c.Request.URL.Query()
	ct := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.Contains(ct, "application/json") && len(strings.TrimSpace(string(raw))) > 0 {
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
			return
		}
		for _, k := range []string{"msisdn", "from", "to", "text", "body", "messageId", "message-id", "secret"} {
			if v, exists := payload[k].(string); exists && v != "" {
				params.Set(k, v)
			}
		}
	} else if len(raw) > 0 {
		if form, err := url.ParseQuery(string(raw)); err == nil {
			for k, vs := range form {
				params[k] = vs
			}
		}
	}
	if cfgSecret := h.smsCallbackSecret(snd); cfgSecret != "" {
		if !secretMatches(cfgSecret, params.Get("secret")) {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			fail(c, http.StatusUnauthorized, "unauthorized", "The Vonage callback secret is missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a callback secret on this Vonage SMS sender.")
		return
	}
	fromRaw := params.Get("msisdn")
	if fromRaw == "" {
		fromRaw = params.Get("from")
	}
	from := normalizeInboundNumber(fromRaw)
	if !validInboundNumber(from) {
		fail(c, http.StatusBadRequest, "invalid_request", "msisdn or from is required.")
		return
	}
	body := params.Get("text")
	if body == "" {
		body = params.Get("body")
	}
	if utf8.RuneCountInString(body) > maxSMSBodyRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "text may be at most 1600 characters.")
		return
	}
	var provPtr *string
	msgID := strings.TrimSpace(params.Get("messageId"))
	if msgID == "" {
		msgID = strings.TrimSpace(params.Get("message-id"))
	}
	if msgID != "" && utf8.RuneCountInString(msgID) <= 255 {
		provPtr = &msgID
	}
	senderID := snd.ID
	if _, err := h.store.RecordSMSInbound(c.Request.Context(), store.RecordSMSInboundInput{
		ProjectID: snd.ProjectID, SenderID: &senderID, FromNumber: from,
		ToNumber: inboundPtr(params.Get("to")), Body: body, ProviderMessageID: provPtr,
	}); err != nil {
		h.log.ErrorContext(c.Request.Context(), "record vonage sms inbound", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The inbound SMS could not be stored. Try again shortly.")
		return
	}
	c.Status(http.StatusOK)
}

// --- Plivo MO inbound + DLR webhooks ---

func (h *handlers) plivoVerifiedForm(c *gin.Context, what string) (store.SMSSender, url.Values, bool) {
	snd, ok := h.lookupEnabledSMSSender(c, "plivo", what)
	if !ok {
		return snd, nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The request body could not be read.")
		return snd, nil, false
	}
	params, err := url.ParseQuery(string(raw))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The request body is not valid form data.")
		return snd, nil, false
	}
	creds, err := h.openSMSCreds(snd)
	if err != nil || creds.AuthToken == "" {
		fail(c, http.StatusServiceUnavailable, "unavailable", "The sender credentials cannot be read with this instance key.")
		return snd, nil, false
	}
	fullURL := requestFullURL(c)
	sigV3 := c.GetHeader("X-Plivo-Signature-V3")
	nonceV3 := c.GetHeader("X-Plivo-Signature-V3-Nonce")
	sigV2 := c.GetHeader("X-Plivo-Signature-V2")
	nonceV2 := c.GetHeader("X-Plivo-Signature-V2-Nonce")
	verified := false
	if sigV3 != "" {
		verified = smsprovider.VerifyPlivoV3Signature(creds.AuthToken, c.Request.Method, fullURL, nonceV3, params, sigV3)
	} else if sigV2 != "" {
		verified = smsprovider.VerifyPlivoV2Signature(creds.AuthToken, fullURL, nonceV2, sigV2)
	}
	if !verified {
		fail(c, http.StatusUnauthorized, "unauthorized", "The Plivo webhook signature is missing or wrong.")
		return snd, nil, false
	}
	return snd, params, true
}

func (h *handlers) plivoSMSInbound(c *gin.Context) {
	snd, params, ok := h.plivoVerifiedForm(c, "inbound")
	if !ok {
		return
	}
	from := normalizeInboundNumber(params.Get("From"))
	if !validInboundNumber(from) {
		fail(c, http.StatusBadRequest, "invalid_request", "From is required.")
		return
	}
	body := params.Get("Text")
	if utf8.RuneCountInString(body) > maxSMSBodyRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "Text may be at most 1600 characters.")
		return
	}
	var mediaRaw []string
	for i := 0; i < maxSMSMediaURLs; i++ {
		if u := strings.TrimSpace(params.Get("Media" + strconv.Itoa(i))); u != "" {
			mediaRaw = append(mediaRaw, u)
		}
	}
	var provPtr *string
	if uuid := strings.TrimSpace(params.Get("MessageUUID")); uuid != "" && utf8.RuneCountInString(uuid) <= 255 {
		provPtr = &uuid
	}
	senderID := snd.ID
	if _, err := h.store.RecordSMSInbound(c.Request.Context(), store.RecordSMSInboundInput{
		ProjectID: snd.ProjectID, SenderID: &senderID, FromNumber: from,
		ToNumber: inboundPtr(params.Get("To")), Body: body, MediaURLs: filterHTTPMediaURLs(mediaRaw),
		ProviderMessageID: provPtr,
	}); err != nil {
		h.log.ErrorContext(c.Request.Context(), "record plivo sms inbound", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The inbound SMS could not be stored. Try again shortly.")
		return
	}
	c.Status(http.StatusOK)
}

func (h *handlers) plivoSMSStatus(c *gin.Context) {
	snd, params, ok := h.plivoVerifiedForm(c, "status")
	if !ok {
		return
	}
	uuid := strings.TrimSpace(params.Get("MessageUUID"))
	status := strings.ToLower(strings.TrimSpace(params.Get("Status")))
	if uuid == "" || utf8.RuneCountInString(uuid) > 255 || status == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "MessageUUID and Status are required.")
		return
	}
	mapped := status
	switch status {
	case "queued":
		mapped = "sent"
	case "undelivered", "rejected":
		mapped = "failed"
	}
	if _, _, err := h.store.ApplySMSProviderStatus(c.Request.Context(), store.SMSProviderStatusInput{
		SenderID: snd.ID, ProviderMessageID: uuid, Status: mapped,
		Provider: "plivo", ErrorCode: strings.TrimSpace(params.Get("ErrorCode")),
	}); err != nil {
		h.log.ErrorContext(c.Request.Context(), "apply plivo sms status", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID, "provider_message_id", uuid)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The status could not be stored. Try again shortly.")
		return
	}
	c.Status(http.StatusOK)
}

// --- Telnyx v2 messaging webhook (inbound + DLR) ---

type telnyxWebhookEnvelope struct {
	Data struct {
		EventType string `json:"event_type"`
		Payload   struct {
			ID   string `json:"id"`
			Text string `json:"text"`
			From struct {
				PhoneNumber string `json:"phone_number"`
			} `json:"from"`
			To []struct {
				PhoneNumber string `json:"phone_number"`
				Status      string `json:"status"`
			} `json:"to"`
			Media []struct {
				URL string `json:"url"`
			} `json:"media"`
			Errors []struct {
				Code   string `json:"code"`
				Title  string `json:"title"`
				Detail string `json:"detail"`
			} `json:"errors"`
		} `json:"payload"`
	} `json:"data"`
}

func (h *handlers) telnyxVerifiedEvent(c *gin.Context, what string) (store.SMSSender, telnyxWebhookEnvelope, bool) {
	var env telnyxWebhookEnvelope
	snd, ok := h.lookupEnabledSMSSender(c, "telnyx", what)
	if !ok {
		return snd, env, false
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The request body could not be read.")
		return snd, env, false
	}
	cfg := store.ParseSMSConfig(snd.ConfigJSON)
	cbSecret := h.smsCallbackSecret(snd)
	if h.strictCallbackAuth && cfg.WebhookPublicKey == "" && cbSecret == "" {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a webhook public key or callback secret on this Telnyx SMS sender.")
		return snd, env, false
	}
	if cfg.WebhookPublicKey != "" {
		if err := smsprovider.VerifyTelnyxWebhook(
			cfg.WebhookPublicKey,
			c.GetHeader("Telnyx-Timestamp"),
			c.GetHeader("Telnyx-Signature-Ed25519"),
			raw,
			5*time.Minute,
		); err != nil {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			fail(c, http.StatusUnauthorized, "unauthorized", "The Telnyx webhook signature is missing or wrong.")
			return snd, env, false
		}
	}
	if cbSecret != "" && !secretMatches(cbSecret, bearerOrQuerySecret(c)) {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "unauthorized", "The Telnyx callback secret is missing or wrong.")
		return snd, env, false
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid Telnyx webhook JSON.")
		return snd, env, false
	}
	return snd, env, true
}

func (h *handlers) applyTelnyxDLR(c *gin.Context, snd store.SMSSender, env telnyxWebhookEnvelope) {
	p := env.Data.Payload
	if p.ID == "" || utf8.RuneCountInString(p.ID) > 255 {
		fail(c, http.StatusBadRequest, "invalid_request", "data.payload.id is required.")
		return
	}
	status := "sent"
	if len(p.To) > 0 && p.To[0].Status != "" {
		status = strings.ToLower(strings.TrimSpace(p.To[0].Status))
	}
	switch status {
	case "delivered":
	case "sent", "queued", "sending":
		status = "sent"
	case "sending_failed", "delivery_failed", "delivery_unconfirmed", "failed":
		status = "failed"
	default:
		c.Status(http.StatusOK)
		return
	}
	errCode, errMsg := "", ""
	if len(p.Errors) > 0 {
		errCode = strings.TrimSpace(p.Errors[0].Code)
		errMsg = strings.TrimSpace(p.Errors[0].Detail)
		if errMsg == "" {
			errMsg = strings.TrimSpace(p.Errors[0].Title)
		}
	}
	if _, _, err := h.store.ApplySMSProviderStatus(c.Request.Context(), store.SMSProviderStatusInput{
		SenderID: snd.ID, ProviderMessageID: p.ID, Status: status,
		Provider: "telnyx", ErrorCode: errCode, ErrorMessage: errMsg,
	}); err != nil {
		h.log.ErrorContext(c.Request.Context(), "apply telnyx sms status", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID, "provider_message_id", p.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The status could not be stored. Try again shortly.")
		return
	}
	c.Status(http.StatusOK)
}

func (h *handlers) telnyxSMSInbound(c *gin.Context) {
	snd, env, ok := h.telnyxVerifiedEvent(c, "inbound")
	if !ok {
		return
	}
	switch env.Data.EventType {
	case "message.received":
		p := env.Data.Payload
		from := normalizeInboundNumber(p.From.PhoneNumber)
		if !validInboundNumber(from) {
			fail(c, http.StatusBadRequest, "invalid_request", "data.payload.from.phone_number is required.")
			return
		}
		if utf8.RuneCountInString(p.Text) > maxSMSBodyRunes {
			fail(c, http.StatusBadRequest, "invalid_request", "text may be at most 1600 characters.")
			return
		}
		var toPtr *string
		if len(p.To) > 0 {
			toPtr = inboundPtr(p.To[0].PhoneNumber)
		}
		mediaRaw := make([]string, 0, len(p.Media))
		for _, m := range p.Media {
			mediaRaw = append(mediaRaw, m.URL)
		}
		var provPtr *string
		if id := strings.TrimSpace(p.ID); id != "" && utf8.RuneCountInString(id) <= 255 {
			provPtr = &id
		}
		senderID := snd.ID
		if _, err := h.store.RecordSMSInbound(c.Request.Context(), store.RecordSMSInboundInput{
			ProjectID: snd.ProjectID, SenderID: &senderID, FromNumber: from,
			ToNumber: toPtr, Body: p.Text, MediaURLs: filterHTTPMediaURLs(mediaRaw),
			ProviderMessageID: provPtr,
		}); err != nil {
			h.log.ErrorContext(c.Request.Context(), "record telnyx sms inbound", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID)
			fail(c, http.StatusServiceUnavailable, "unavailable", "The inbound SMS could not be stored. Try again shortly.")
			return
		}
		c.Status(http.StatusOK)
	case "message.sent", "message.finalized":
		h.applyTelnyxDLR(c, snd, env)
	default:
		c.Status(http.StatusOK)
	}
}

func (h *handlers) telnyxSMSStatus(c *gin.Context) {
	snd, env, ok := h.telnyxVerifiedEvent(c, "status")
	if !ok {
		return
	}
	if env.Data.EventType != "" && env.Data.EventType != "message.sent" && env.Data.EventType != "message.finalized" {
		c.Status(http.StatusOK)
		return
	}
	h.applyTelnyxDLR(c, snd, env)
}

// --- Generic HTTP gateway inbound + DLR webhooks ---

type httpSMSInboundPayload struct {
	FromNumber        string   `json:"from_number"`
	ToNumber          *string  `json:"to_number"`
	Body              string   `json:"body"`
	MediaURLs         []string `json:"media_urls"`
	ProviderMessageID *string  `json:"provider_message_id"`
	ReceivedAt        *string  `json:"received_at"`
}

func (h *handlers) httpSMSInbound(c *gin.Context) {
	snd, ok := h.lookupEnabledSMSSender(c, "http", "inbound")
	if !ok {
		return
	}
	if cfgSecret := h.smsCallbackSecret(snd); cfgSecret != "" {
		if !secretMatches(cfgSecret, bearerOrQuerySecret(c)) {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			fail(c, http.StatusUnauthorized, "unauthorized", "The HTTP gateway callback secret is missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a callback secret on this HTTP SMS sender.")
		return
	}
	var req httpSMSInboundPayload
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid inbound SMS JSON.")
		return
	}
	from := normalizeInboundNumber(req.FromNumber)
	if !validInboundNumber(from) {
		fail(c, http.StatusBadRequest, "invalid_request", "from_number is required (at most 64 characters).")
		return
	}
	if n := utf8.RuneCountInString(req.Body); n < 1 || n > maxSMSBodyRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "body must be 1-1600 characters.")
		return
	}
	var toPtr, provPtr *string
	if req.ToNumber != nil && strings.TrimSpace(*req.ToNumber) != "" {
		if !validInboundNumber(strings.TrimSpace(*req.ToNumber)) {
			fail(c, http.StatusBadRequest, "invalid_request", "to_number may be at most 64 characters.")
			return
		}
		toPtr = inboundPtr(*req.ToNumber)
	}
	if req.ProviderMessageID != nil && strings.TrimSpace(*req.ProviderMessageID) != "" {
		v := strings.TrimSpace(*req.ProviderMessageID)
		if utf8.RuneCountInString(v) > 255 {
			fail(c, http.StatusBadRequest, "invalid_request", "provider_message_id may be at most 255 characters.")
			return
		}
		provPtr = &v
	}
	var receivedAt time.Time
	if req.ReceivedAt != nil && strings.TrimSpace(*req.ReceivedAt) != "" {
		t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*req.ReceivedAt))
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "received_at must be an RFC 3339 timestamp.")
			return
		}
		receivedAt = t
	}
	senderID := snd.ID
	m, err := h.store.RecordSMSInbound(c.Request.Context(), store.RecordSMSInboundInput{
		ProjectID: snd.ProjectID, SenderID: &senderID, FromNumber: from,
		ToNumber: toPtr, Body: req.Body, MediaURLs: filterHTTPMediaURLs(req.MediaURLs),
		ProviderMessageID: provPtr, ReceivedAt: receivedAt,
	})
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "record http sms inbound", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the inbound SMS. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, smsInboundJSON(m))
}

type httpSMSStatusPayload struct {
	ProviderMessageID string `json:"provider_message_id"`
	Status            string `json:"status"`
	ErrorCode         string `json:"error_code"`
	ErrorMessage      string `json:"error_message"`
	SuppressRecipient bool   `json:"suppress_recipient"`
}

func (h *handlers) httpSMSStatus(c *gin.Context) {
	snd, ok := h.lookupEnabledSMSSender(c, "http", "status")
	if !ok {
		return
	}
	if cfgSecret := h.smsCallbackSecret(snd); cfgSecret != "" {
		if !secretMatches(cfgSecret, bearerOrQuerySecret(c)) {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			fail(c, http.StatusUnauthorized, "unauthorized", "The HTTP gateway callback secret is missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a callback secret on this HTTP SMS sender.")
		return
	}
	var req httpSMSStatusPayload
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS status JSON.")
		return
	}
	id := strings.TrimSpace(req.ProviderMessageID)
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if id == "" || utf8.RuneCountInString(id) > 255 || status == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "provider_message_id and status are required.")
		return
	}
	if _, _, err := h.store.ApplySMSProviderStatus(c.Request.Context(), store.SMSProviderStatusInput{
		SenderID: snd.ID, ProviderMessageID: id, Status: status,
		Provider: "http", ErrorCode: strings.TrimSpace(req.ErrorCode),
		ErrorMessage: strings.TrimSpace(req.ErrorMessage), SuppressRecipient: req.SuppressRecipient,
	}); err != nil {
		h.log.ErrorContext(c.Request.Context(), "apply http sms status", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID, "provider_message_id", id)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The status could not be stored. Try again shortly.")
		return
	}
	c.Status(http.StatusOK)
}

func (h *handlers) registerSMSProviderWebhookRoutes(r gin.IRouter) {
	r.POST("/v1/sms-gateway/vonage/:sender_id", h.vonageSMSInbound)
	r.POST("/v1/sms-gateway/plivo/:sender_id", h.plivoSMSInbound)
	r.POST("/v1/sms-gateway/plivo/:sender_id/status", h.plivoSMSStatus)
	r.POST("/v1/sms-gateway/telnyx/:sender_id", h.telnyxSMSInbound)
	r.POST("/v1/sms-gateway/telnyx/:sender_id/status", h.telnyxSMSStatus)
	r.POST("/v1/sms-gateway/http/:sender_id", h.httpSMSInbound)
	r.POST("/v1/sms-gateway/http/:sender_id/status", h.httpSMSStatus)
	r.POST("/v1/sms-gateway/sns/:sender_id", h.smsSNSInbound)
}
