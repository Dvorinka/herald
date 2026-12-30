package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/store"
)

// This file holds the Mailgun Routes and Postmark inbound webhook
// adapters. Both mirror the SES adapter (ses_inbound.go): the token in
// the path names the source, provider authenticity is checked before
// anything is stored, the raw message is committed through the one
// inbound accept path, and 2xx is answered only after that commit — a
// storage failure answers 503 so the provider retries.

// providerInboundSource resolves the enabled source of typ named by the
// token in the path, answering 404 exactly like an unknown token (SES
// pattern) and 503 on a read failure (nothing acknowledged).
func (h *handlers) providerInboundSource(c *gin.Context, typ, label string) (store.InboundSource, bool) {
	ctx := c.Request.Context()
	token := c.Param("token")
	if !apikey.PlausibleSourceToken(token) {
		fail(c, http.StatusNotFound, "not_found", "There is no "+label+" inbound source with that token.")
		return store.InboundSource{}, false
	}
	src, err := h.store.GetInboundSourceByTokenHashAndType(ctx, apikey.Hash(token), typ)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no "+label+" inbound source with that token.")
		return store.InboundSource{}, false
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read "+label+" inbound source", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be checked; it was not acknowledged.")
		return store.InboundSource{}, false
	}
	return src, true
}

// storeProviderInbound is the shared tail of the Mailgun and Postmark
// adapters: size and recipient checks, the receiving-disabled refusal,
// then the one accept path. The caller has already verified provider
// authenticity, so a failure here is herald-side and answers 503 (or the
// documented 4xx refusals) with nothing stored.
func (h *handlers) storeProviderInbound(c *gin.Context, src store.InboundSource, source string, recipients []string, raw []byte) {
	ctx := c.Request.Context()
	if len(raw) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "The message is empty.")
		return
	}
	if int64(len(raw)) > h.inboundMaxBytes {
		fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
		return
	}
	if len(recipients) == 0 {
		fail(c, http.StatusBadRequest, "invalid_recipient", "The message names no envelope recipients.")
		return
	}
	if len(recipients) > maxInboundRecipients {
		fail(c, http.StatusBadRequest, "invalid_recipient", "At most 100 envelope recipients are accepted.")
		return
	}
	recipients, err := parseAddressList(recipients)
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
	m, duplicate, err := inbound.AcceptPushed(ctx, h.store, src.ProjectID, source, recipients, raw, "", "")
	if err != nil {
		h.log.ErrorContext(ctx, "accept "+source+" inbound", "error", err, "source", src.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be stored; it was not acknowledged.")
		return
	}
	if !duplicate {
		h.processDSN(ctx, src.ProjectID, recipients, raw)
	}
	if err := h.store.TouchInboundSource(ctx, src.ID); err != nil {
		h.log.WarnContext(ctx, "touch inbound source", "error", err, "source", src.ID)
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "id": m.ID, "duplicate": duplicate})
}

// parseRecipientString parses a comma-separated recipient header value
// ("Name <a@example.com>, b@example.com") into bare addresses.
func parseRecipientString(v string) ([]string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	addrs, err := mail.ParseAddressList(v)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.Address)
	}
	return out, nil
}

// --- Mailgun ----------------------------------------------------------

// verifyMailgunFormSignature checks a Mailgun Routes signature: the hex
// HMAC-SHA256 of timestamp+token keyed with the source's signing key
// (the same construction feedback.VerifyMailgunSignature checks for
// JSON event webhooks; Routes posts carry the trio as form fields, and
// the header spellings are accepted too).
func verifyMailgunFormSignature(signingKey, timestamp, token, signature string) bool {
	if timestamp == "" || token == "" || signature == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(signingKey))
	mac.Write([]byte(timestamp + token))
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(expected), []byte(strings.ToLower(strings.TrimSpace(signature)))) == 1
}

// mailgunInbound receives one Mailgun Routes post. The raw MIME arrives
// in the `message` field when the route forwards with MIME (the
// `body-mime` spelling is accepted too) and is stored byte-identical;
// without a raw field the message is reconstructed from the posted
// fields as a best-effort copy (see docs/transports.md).
func (h *handlers) mailgunInbound(c *gin.Context) {
	src, ok := h.providerInboundSource(c, store.InboundSourceMailgun, "mailgun")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	// One overall cap on the post: the raw message (bounded again
	// after extraction) plus the duplicate text fields a Routes post
	// carries alongside it.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, h.inboundMaxBytes+(16<<20))
	mr, err := c.Request.MultipartReader()
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "A mailgun source expects a multipart/form-data post.")
		return
	}
	fields := map[string][]byte{}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "The multipart post could not be read.")
			return
		}
		name := part.FormName()
		data, err := io.ReadAll(io.LimitReader(part, h.inboundMaxBytes+(1<<20)))
		_ = part.Close()
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "The multipart post could not be read.")
			return
		}
		if name == "" || strings.HasPrefix(name, "attachment") {
			continue // attachments ride inside the raw MIME when present; a reconstructed copy cannot carry them
		}
		fields[name] = data
	}
	field := func(name string) string { return string(fields[name]) }

	creds, err := h.storedCredentials(src)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored source credentials.")
		return
	}
	if creds.SigningKey != "" {
		timestamp, token, signature := field("timestamp"), field("token"), field("signature")
		if signature == "" {
			signature = firstHeader(c, "signature", "X-Mailgun-Signature", "Mailgun-Signature")
		}
		if timestamp == "" {
			timestamp = firstHeader(c, "timestamp", "X-Mailgun-Timestamp", "Mailgun-Timestamp")
		}
		if token == "" {
			token = firstHeader(c, "token", "X-Mailgun-Token", "Mailgun-Token")
		}
		if !verifyMailgunFormSignature(creds.SigningKey, timestamp, token, signature) {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			h.log.WarnContext(ctx, "mailgun inbound rejected", "source", src.ID)
			fail(c, http.StatusUnauthorized, "unauthorized", "The Mailgun signature is missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires a signing key on this Mailgun inbound source.")
		return
	}

	raw := fields["message"]
	if len(raw) == 0 {
		raw = fields["body-mime"]
	}
	if len(raw) == 0 {
		raw = reconstructMailgunMIME(fields, firstHeader(c, "Mailgun-Message-Id", "X-Mailgun-Message-Id"))
	}
	if len(raw) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "The post carries no message.")
		return
	}
	recipients, err := parseRecipientString(field("recipient"))
	if err != nil || len(recipients) == 0 {
		// No (usable) posted recipient: fall back to the raw message's
		// own To/Cc headers. A malformed recipient field is a 400 only
		// when there is nothing to fall back to — the raw headers are
		// the sender's authoritative copy.
		parsed := inbound.Parse(raw)
		recipients = append(parsed.To, parsed.Cc...)
	}
	h.storeProviderInbound(c, src, store.InboundSourceMailgun, recipients, raw)
}

func firstHeader(c *gin.Context, names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(c.GetHeader(n)); v != "" {
			return v
		}
	}
	return ""
}

// sanitizeMailgunHeader strips CR/LF so a posted field can never inject
// extra headers into a reconstructed message.
func sanitizeMailgunHeader(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

// reconstructMailgunMIME builds an RFC 822 message from a Routes post
// that carries no raw field. It is a best-effort copy: original headers,
// MIME structure and attachments are lost, and the dedupe fingerprint
// covers only what is rebuilt here.
func reconstructMailgunMIME(fields map[string][]byte, messageID string) []byte {
	var b strings.Builder
	writeHeader := func(name, value string) {
		if value = sanitizeMailgunHeader(value); value != "" {
			b.WriteString(name + ": " + value + "\r\n")
		}
	}
	textOf := func(names ...string) string {
		for _, n := range names {
			if v := string(fields[n]); v != "" {
				return v
			}
		}
		return ""
	}
	writeHeader("From", textOf("sender"))
	writeHeader("To", textOf("recipient"))
	writeHeader("Subject", textOf("subject"))
	if id := sanitizeMailgunHeader(messageID); id != "" {
		if !strings.HasPrefix(id, "<") {
			id = "<" + id + ">"
		}
		b.WriteString("Message-ID: " + id + "\r\n")
	}
	plain := textOf("body-plain", "stripped-text")
	html := textOf("body-html", "stripped-html")
	switch {
	case plain != "" && html != "":
		const boundary = "herald-mailgun-reconstructed-boundary"
		b.WriteString("MIME-Version: 1.0\r\n")
		b.WriteString("Content-Type: multipart/alternative; boundary=\"" + boundary + "\"\r\n\r\n")
		b.WriteString("--" + boundary + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n")
		b.WriteString(plain)
		if !strings.HasSuffix(plain, "\n") {
			b.WriteString("\r\n")
		}
		b.WriteString("--" + boundary + "\r\nContent-Type: text/html; charset=utf-8\r\n\r\n")
		b.WriteString(html)
		if !strings.HasSuffix(html, "\n") {
			b.WriteString("\r\n")
		}
		b.WriteString("--" + boundary + "--\r\n")
	case html != "":
		b.WriteString("Content-Type: text/html; charset=utf-8\r\n\r\n")
		b.WriteString(html)
	default:
		b.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n")
		b.WriteString(plain)
	}
	return []byte(b.String())
}

// --- Postmark ---------------------------------------------------------

type postmarkInboundPayload struct {
	RawEmail  string `json:"RawEmail"`
	From      string `json:"From"`
	To        string `json:"To"`
	Cc        string `json:"Cc"`
	Subject   string `json:"Subject"`
	MessageID string `json:"MessageID"`
	TextBody  string `json:"TextBody"`
	HtmlBody  string `json:"HtmlBody"`
}

// decodePostmarkRaw turns Postmark's RawEmail into raw bytes: base64
// (whitespace-tolerant) when that is what arrived, else the string
// itself as already-raw MIME.
func decodePostmarkRaw(s string) []byte {
	compact := strings.Join(strings.Fields(s), "")
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if decoded, err := enc.DecodeString(compact); err == nil && len(decoded) > 0 {
			return decoded
		}
	}
	return []byte(s)
}

// postmarkInbound receives one Postmark inbound webhook. Postmark
// webhooks are unsigned by default, so when the source stores a
// Basic Auth pair the request must carry it (mirroring the Postmark
// event webhook); otherwise the token in the path is the credential.
func (h *handlers) postmarkInbound(c *gin.Context) {
	src, ok := h.providerInboundSource(c, store.InboundSourcePostmark, "postmark")
	if !ok {
		return
	}
	creds, err := h.storedCredentials(src)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored source credentials.")
		return
	}
	if creds.WebhookUsername != "" {
		user, pass, hasAuth := c.Request.BasicAuth()
		if !hasAuth || subtle.ConstantTimeCompare([]byte(user), []byte(creds.WebhookUsername)) != 1 || subtle.ConstantTimeCompare([]byte(pass), []byte(creds.WebhookPassword)) != 1 {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			c.Header("WWW-Authenticate", `Basic realm="herald-postmark-inbound"`)
			fail(c, http.StatusUnauthorized, "unauthorized", "The Postmark webhook credentials are missing or wrong.")
			return
		}
	} else if h.strictCallbackAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires webhook credentials on this Postmark inbound source.")
		return
	}
	jsonLimit := ((h.inboundMaxBytes+2)/3)*4 + (1 << 20)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, jsonLimit)
	var payload postmarkInboundPayload
	if err := c.ShouldBindJSON(&payload); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
		} else {
			fail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON Postmark inbound webhook.")
		}
		return
	}
	if strings.TrimSpace(payload.RawEmail) == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "The webhook carries no RawEmail; enable the raw-content option on the Postmark server so the raw message can be stored byte-identical.")
		return
	}
	raw := decodePostmarkRaw(payload.RawEmail)
	var recipients []string
	for _, v := range []string{payload.To, payload.Cc} {
		addrs, err := parseRecipientString(v)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_recipient", "Every recipient must be an email address.")
			return
		}
		recipients = append(recipients, addrs...)
	}
	if len(recipients) == 0 {
		parsed := inbound.Parse(raw)
		recipients = append(parsed.To, parsed.Cc...)
	}
	h.storeProviderInbound(c, src, store.InboundSourcePostmark, recipients, raw)
}

func (h *handlers) registerProviderInboundRoutes(r gin.IRouter) {
	r.POST("/v1/inbound/mailgun/:token", h.mailgunInbound)
	r.POST("/v1/inbound/postmark/:token", h.postmarkInbound)
}
