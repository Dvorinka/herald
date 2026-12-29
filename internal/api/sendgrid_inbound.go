package api

import (
	"bytes"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/store"
)

// sendgridInbound is the SendGrid Inbound Parse endpoint of one sendgrid
// inbound source: the token in the path names the source (like a ses
// source's SNS endpoint token). SendGrid posts multipart/form-data;
// with the raw option enabled the field `email` carries the full
// RFC 822 message, which is preferred and stored byte-identical. When
// raw is absent herald reassembles a message from the parsed fields
// (from/to/subject/text/html/cc plus any attachment parts). Envelope
// recipients come from the `to` field (and `cc` when present), parsed
// to addresses; with neither, the raw message's To/Cc headers are the
// fallback. Attachment parts posted alongside a raw `email` field are
// ignored: the raw MIME already carries them, so storing them again
// would double-count them.
//
// Authenticity: when the source stores an ECDSA public key
// (credentials.public_key), the SendGrid signature headers
// (X-Twilio-Email-Event-Webhook-Signature/-Timestamp over
// timestamp+body, the exact multipart bytes as received) must verify
// against it before anything is stored — the same helper the SendGrid
// event webhook uses. Without a key the unguessable source token in
// the path is the only credential, mirroring the event webhook's
// optional-auth stance. The message is committed through the one
// accept path before the 200; a storage failure answers 503 so
// SendGrid retries. A duplicate post answers 200 with one stored row
// (the accept path's fingerprint dedupe).
func (h *handlers) sendgridInbound(c *gin.Context) {
	ctx := c.Request.Context()
	token := c.Param("token")
	if !apikey.PlausibleSourceToken(token) {
		fail(c, http.StatusNotFound, "not_found", "There is no sendgrid inbound source with that token.")
		return
	}
	src, err := h.store.GetInboundSourceByTokenHashAndType(ctx, apikey.Hash(token), store.InboundSourceSendGrid)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no sendgrid inbound source with that token.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read sendgrid inbound source", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be checked; it was not acknowledged.")
		return
	}
	creds, err := h.storedCredentials(src)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored source credentials.")
		return
	}
	// Optional HTTP Basic Auth, mirroring the Postmark inbound source:
	// when the source stores a webhook_username/webhook_password pair
	// the post must carry matching credentials (constant-time compared)
	// before any body is read or stored.
	hasAuth := false
	if creds.WebhookUsername != "" {
		hasAuth = true
		user, pass, ok := c.Request.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(user), []byte(creds.WebhookUsername)) != 1 || subtle.ConstantTimeCompare([]byte(pass), []byte(creds.WebhookPassword)) != 1 {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			c.Header("WWW-Authenticate", `Basic realm="herald-sendgrid-inbound"`)
			fail(c, http.StatusUnauthorized, "unauthorized", "The SendGrid Inbound Parse credentials are missing or wrong.")
			return
		}
	}
	if strings.TrimSpace(creds.WebhookPublicKey) != "" {
		hasAuth = true
	}
	if h.strictCallbackAuth && !hasAuth {
		h.metrics.RecordAuthFailure("invalid_callback_auth")
		fail(c, http.StatusUnauthorized, "callback_auth_required", "Strict callback authentication requires Basic Auth or a public key on this SendGrid inbound source.")
		return
	}
	// The multipart body may carry the raw message plus separate
	// attachment copies, so allow slack over the raw-message limit;
	// the extracted raw message itself is capped below.
	bodyLimit := h.inboundMaxBytes + (16 << 20)
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, bodyLimit+1))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The request body could not be read.")
		return
	}
	if int64(len(rawBody)) > bodyLimit {
		fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
		return
	}
	if strings.TrimSpace(creds.WebhookPublicKey) != "" {
		ts := c.GetHeader("X-Twilio-Email-Event-Webhook-Timestamp")
		sig := c.GetHeader("X-Twilio-Email-Event-Webhook-Signature")
		if err := feedback.VerifySendGridSignature(rawBody, ts, sig, creds.WebhookPublicKey); err != nil {
			h.metrics.RecordAuthFailure("invalid_callback_auth")
			h.log.WarnContext(ctx, "sendgrid inbound rejected", "error", err, "source", src.ID)
			fail(c, http.StatusUnauthorized, "unauthorized", "The SendGrid Inbound Parse signature is missing or wrong.")
			return
		}
	}
	_, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || params["boundary"] == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "SendGrid Inbound Parse posts multipart/form-data.")
		return
	}
	parsed, err := parseSendGridInboundParse(rawBody, params["boundary"])
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The Inbound Parse body is not a valid SendGrid post.")
		return
	}
	raw := parsed.raw
	if len(raw) == 0 {
		reassembled, rerr := reassembleSendGridFields(parsed.fields, parsed.attachments)
		if rerr != nil {
			fail(c, http.StatusBadRequest, "invalid_request", rerr.Error())
			return
		}
		raw = reassembled
	}
	if int64(len(raw)) > h.inboundMaxBytes {
		fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
		return
	}
	recipients, err := sendGridRecipients(parsed.fields, raw)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_recipient", "Every recipient must be an email address.")
		return
	}
	if len(recipients) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "A SendGrid Inbound Parse post needs a raw email field or to/from fields naming recipients.")
		return
	}
	if len(recipients) > maxInboundRecipients {
		fail(c, http.StatusBadRequest, "invalid_recipient", "At most 100 envelope recipients are accepted.")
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
	m, duplicate, err := inbound.AcceptPushed(ctx, h.store, src.ProjectID, "sendgrid", recipients, raw, "", "")
	if err != nil {
		h.log.ErrorContext(ctx, "accept sendgrid inbound", "error", err, "source", src.ID)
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

func (h *handlers) registerSendGridInboundRoute(r gin.IRouter) {
	r.POST("/v1/inbound/sendgrid/:token", h.sendgridInbound)
}

type sendGridAttachment struct {
	filename    string
	contentType string
	data        []byte
}

type sendGridPost struct {
	raw         []byte
	fields      map[string]string
	attachments []sendGridAttachment
}

// parseSendGridInboundParse splits one Inbound Parse multipart body:
// the raw `email` field (kept byte-identical, first one wins), the
// scalar fields (from/to/subject/text/html/cc/bcc/...), and file parts
// (attachments). A part error fails the whole post: a truncated body
// must not store a partial message SendGrid will not retry.
func parseSendGridInboundParse(body []byte, boundary string) (sendGridPost, error) {
	out := sendGridPost{fields: map[string]string{}}
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return sendGridPost{}, err
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return sendGridPost{}, err
		}
		name := strings.ToLower(part.FormName())
		switch {
		case name == "email" && len(out.raw) == 0:
			out.raw = data
		case part.FileName() != "":
			ct := part.Header.Get("Content-Type")
			if mt, _, err := mime.ParseMediaType(ct); err == nil {
				ct = mt
			}
			if ct == "" {
				ct = "application/octet-stream"
			}
			out.attachments = append(out.attachments, sendGridAttachment{
				filename: part.FileName(), contentType: ct, data: data,
			})
		case name != "":
			if _, seen := out.fields[name]; !seen {
				out.fields[name] = string(data)
			}
		}
	}
	return out, nil
}

// sendGridRecipients derives envelope recipients from the post's `to`
// (and `cc` when present) fields, falling back to the raw message's
// To/Cc headers when the fields name nobody.
func sendGridRecipients(fields map[string]string, raw []byte) ([]string, error) {
	var values []string
	for _, field := range []string{"to", "cc"} {
		v := strings.TrimSpace(fields[field])
		if v == "" {
			continue
		}
		addrs, err := mail.ParseAddressList(v)
		if err != nil {
			// A lone bare address parses as a list too; anything
			// else is not a recipient list SendGrid would post.
			return nil, err
		}
		for _, a := range addrs {
			values = append(values, a.Address)
		}
	}
	if len(values) == 0 {
		parsed := inbound.Parse(raw)
		values = append(values, parsed.To...)
		values = append(values, parsed.Cc...)
	}
	if len(values) == 0 {
		return nil, nil
	}
	return parseAddressList(values)
}

// reassembleSendGridFields builds an RFC 822 message from the parsed
// Inbound Parse fields when no raw `email` field arrived. Header
// values lose CR/LF so a field cannot inject headers; bodies and
// attachments are base64 parts, so arbitrary field bytes survive.
func reassembleSendGridFields(fields map[string]string, attachments []sendGridAttachment) ([]byte, error) {
	header := func(name string) string {
		return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(fields[strings.ToLower(name)]))
	}
	from, to, cc, subject := header("from"), header("to"), header("cc"), header("subject")
	text, html := fields["text"], fields["html"]
	if from == "" && to == "" && cc == "" && subject == "" && text == "" && html == "" && len(attachments) == 0 {
		return nil, fmt.Errorf("A SendGrid Inbound Parse post needs a raw email field or from/to/subject/text/html fields.")
	}
	if to == "" && cc == "" {
		return nil, fmt.Errorf("A SendGrid Inbound Parse post without a raw email field needs a to (or cc) recipient.")
	}
	var b strings.Builder
	writeHeader := func(name, value string) {
		if value != "" {
			b.WriteString(name + ": " + value + "\r\n")
		}
	}
	writeHeader("From", from)
	writeHeader("To", to)
	writeHeader("Cc", cc)
	writeHeader("Subject", subject)
	writeHeader("MIME-Version", "1.0")

	bodyPart := func(ct, content string) string {
		var p strings.Builder
		p.WriteString("Content-Type: " + ct + "\r\n")
		p.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		p.WriteString(wrapBase64([]byte(content)))
		return p.String()
	}
	var inner string
	switch {
	case text != "" && html != "":
		inner = "Content-Type: multipart/alternative; boundary=\"herald-sg-alt\"\r\n\r\n" +
			"--herald-sg-alt\r\n" + bodyPart("text/plain; charset=utf-8", text) + "\r\n" +
			"--herald-sg-alt\r\n" + bodyPart("text/html; charset=utf-8", html) + "\r\n" +
			"--herald-sg-alt--\r\n"
	case html != "":
		inner = bodyPart("text/html; charset=utf-8", html)
	default:
		inner = bodyPart("text/plain; charset=utf-8", text)
	}
	if len(attachments) == 0 {
		b.WriteString(inner)
		if !strings.HasSuffix(inner, "\r\n") {
			b.WriteString("\r\n")
		}
		return []byte(b.String()), nil
	}
	b.WriteString("Content-Type: multipart/mixed; boundary=\"herald-sg-mix\"\r\n\r\n")
	b.WriteString("--herald-sg-mix\r\n")
	b.WriteString(inner)
	if !strings.HasSuffix(inner, "\r\n") {
		b.WriteString("\r\n")
	}
	for _, att := range attachments {
		filename := strings.NewReplacer("\r", "", "\n", "", "\"", "", "\\", "").Replace(att.filename)
		b.WriteString("--herald-sg-mix\r\n")
		b.WriteString("Content-Type: " + att.contentType + "; name=\"" + filename + "\"\r\n")
		b.WriteString("Content-Transfer-Encoding: base64\r\n")
		b.WriteString("Content-Disposition: attachment; filename=\"" + filename + "\"\r\n\r\n")
		b.WriteString(wrapBase64(att.data))
		b.WriteString("\r\n")
	}
	b.WriteString("--herald-sg-mix--\r\n")
	return []byte(b.String()), nil
}

func wrapBase64(data []byte) string {
	encoded := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	for len(encoded) > 76 {
		b.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded)
	return b.String()
}
