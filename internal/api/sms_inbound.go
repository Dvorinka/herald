package api

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Twilio's documented signature scheme is HMAC-SHA1.
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/store"
)

// --- inbound SMS read side ---

func smsInboundJSON(m store.SMSInboundMessage) gin.H {
	out := gin.H{
		"id": m.ID, "sender_id": nullablePtr(m.SenderID),
		"from_number": m.FromNumber, "to_number": nullablePtr(m.ToNumber),
		"body": m.Body, "action": m.Action,
		"keyword": nullablePtr(m.Keyword), "suppression_id": nullablePtr(m.SuppressionID),
		"provider_message_id": nullablePtr(m.ProviderMessageID),
		"received_at":         m.ReceivedAt, "created_at": m.CreatedAt,
	}
	return out
}

func (h *handlers) listSMSInbound(c *gin.Context) {
	f := store.SMSInboundFilter{
		SenderID: c.Query("sender_id"), Action: c.Query("action"),
	}
	if from := c.Query("from_number"); from != "" {
		if n, ok := normalizeE164(from); ok {
			f.FromNumber = n
		} else {
			f.FromNumber = from
		}
	}
	msgs, next, err := h.store.ListSMSInbound(c.Request.Context(), keyOf(c).ProjectID, f, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list inbound SMS. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, m := range msgs {
		data = append(data, smsInboundJSON(m))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getSMSInbound(c *gin.Context) {
	m, err := h.store.GetSMSInbound(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_inbound_not_found", "No such inbound SMS message in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound SMS message. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsInboundJSON(m))
}

// --- inbound SMS write side (shared normalization) ---

// normalizeInboundNumber returns the E.164 form when the value normalizes,
// else the trimmed raw string (alphanumeric originators, national formats
// and Android subscription identifiers are stored as received).
func normalizeInboundNumber(raw string) string {
	s := strings.TrimSpace(raw)
	if n, ok := normalizeE164(s); ok {
		return n
	}
	return s
}

func validInboundNumber(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 64 {
		return false
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

func inboundPtr(s string) *string {
	s = normalizeInboundNumber(s)
	if s == "" {
		return nil
	}
	return &s
}

type smsInboundRequest struct {
	FromNumber        string  `json:"from_number"`
	ToNumber          *string `json:"to_number"`
	Body              string  `json:"body"`
	ProviderMessageID *string `json:"provider_message_id"`
	ReceivedAt        *string `json:"received_at"`
}

// inboundSMS is the Android gateway report: device-token auth (the group
// middleware already resolved an enabled android sender), stored and
// keyword-processed before the 201.
func (h *handlers) inboundSMS(c *gin.Context) {
	snd := smsSenderOf(c)
	var req smsInboundRequest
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
		fail(c, http.StatusBadRequest, "invalid_request", "body must be 1–1600 characters.")
		return
	}
	var toPtr, provPtr *string
	if req.ToNumber != nil {
		if v := strings.TrimSpace(*req.ToNumber); v != "" {
			if !validInboundNumber(v) {
				fail(c, http.StatusBadRequest, "invalid_request", "to_number may be at most 64 characters.")
				return
			}
			toPtr = inboundPtr(v)
		}
	}
	if req.ProviderMessageID != nil {
		if v := strings.TrimSpace(*req.ProviderMessageID); v != "" {
			if utf8.RuneCountInString(v) > 255 {
				fail(c, http.StatusBadRequest, "invalid_request", "provider_message_id may be at most 255 characters.")
				return
			}
			provPtr = &v
		}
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
		ToNumber: toPtr, Body: req.Body, ProviderMessageID: provPtr, ReceivedAt: receivedAt,
	})
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "record sms inbound", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the inbound SMS. Try again shortly.")
		return
	}
	_ = h.store.TouchSMSSenderHeartbeat(c.Request.Context(), snd.ID, nil, nil, nil)
	c.JSON(http.StatusCreated, smsInboundJSON(m))
}

// --- Twilio inbound webhook ---

// twilioSignatureValid checks Twilio's scheme: base64(HMAC-SHA1(auth_token,
// url + each POST param as key+value in sorted key order)).
func twilioSignatureValid(authToken, fullURL, signature string, params url.Values) bool {
	if signature == "" {
		return false
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(fullURL)
	for _, k := range keys {
		for _, v := range params[k] {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(b.String()))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

// twilioSMSInbound receives Twilio's inbound-SMS webhook for one twilio
// sender (the sender id in the path names whose sealed auth_token verifies
// X-Twilio-Signature). Stored (and keyword-processed) before the 200; a
// storage failure answers 503 so Twilio retries.
func (h *handlers) twilioSMSInbound(c *gin.Context) {
	ctx := c.Request.Context()
	snd, err := h.store.SMSSenderByID(ctx, c.Param("sender_id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && (snd.Kind != "twilio" || !snd.Enabled)) {
		fail(c, http.StatusNotFound, "not_found", "There is no enabled twilio SMS sender with that id.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "twilio sms inbound sender lookup", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "The sender could not be read. Try again shortly.")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The request body could not be read.")
		return
	}
	params, err := url.ParseQuery(string(raw))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The request body is not valid form data.")
		return
	}
	creds, err := h.openSMSCreds(snd)
	if err != nil || creds.AuthToken == "" {
		fail(c, http.StatusServiceUnavailable, "unavailable", "The sender credentials cannot be read with this instance key.")
		return
	}
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	fullURL := scheme + "://" + c.Request.Host + c.Request.URL.EscapedPath()
	if c.Request.URL.RawQuery != "" {
		fullURL += "?" + c.Request.URL.RawQuery
	}
	if !twilioSignatureValid(creds.AuthToken, fullURL, c.GetHeader("X-Twilio-Signature"), params) {
		fail(c, http.StatusUnauthorized, "unauthorized", "The Twilio webhook signature is missing or wrong.")
		return
	}
	from := normalizeInboundNumber(params.Get("From"))
	if !validInboundNumber(from) {
		fail(c, http.StatusBadRequest, "invalid_request", "From is required.")
		return
	}
	body := params.Get("Body")
	if utf8.RuneCountInString(body) > maxSMSBodyRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "Body may be at most 1600 characters.")
		return
	}
	var provPtr *string
	if sid := strings.TrimSpace(params.Get("MessageSid")); sid != "" {
		if utf8.RuneCountInString(sid) > 255 {
			fail(c, http.StatusBadRequest, "invalid_request", "MessageSid may be at most 255 characters.")
			return
		}
		provPtr = &sid
	}
	senderID := snd.ID
	if _, err := h.store.RecordSMSInbound(ctx, store.RecordSMSInboundInput{
		ProjectID: snd.ProjectID, SenderID: &senderID, FromNumber: from,
		ToNumber: inboundPtr(params.Get("To")), Body: body, ProviderMessageID: provPtr,
	}); err != nil {
		h.log.ErrorContext(ctx, "record twilio sms inbound", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The inbound SMS could not be stored. Try again shortly.")
		return
	}
	c.Status(http.StatusOK)
}

func (h *handlers) registerSMSTwilioInboundRoute(r *gin.Engine) {
	r.POST("/v1/sms-gateway/twilio/:sender_id", h.twilioSMSInbound)
}
