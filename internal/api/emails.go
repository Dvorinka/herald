package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/domainname"
	"github.com/Dvorinka/herald/internal/messageid"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/store"
)

type sendEmailRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	CC      []string `json:"cc"`
	BCC     []string `json:"bcc"`
	Subject string   `json:"subject"`
	HTML    *string  `json:"html"`
	Text    *string  `json:"text"`
	ReplyTo *string  `json:"reply_to"`
	// MessageID lets callers preserve their own RFC 5322 Message-ID for
	// threading and delivery correlation. Omitted means herald derives one.
	MessageID   string            `json:"message_id,omitempty"`
	Headers     map[string]string `json:"headers"`
	Tags        map[string]string `json:"tags"`
	ScheduledAt *time.Time        `json:"scheduled_at"`
	// Template fields carry omitempty so the canonical idempotency hash of a
	// plain (template-less) send is byte-identical to the v0.1 hash.
	TemplateID      string            `json:"template_id,omitempty"`
	TemplateVersion int               `json:"template_version,omitempty"`
	Variables       map[string]string `json:"variables,omitempty"`
	// TopicID carries omitempty for the same reason as the template
	// fields: a plain send's canonical hash stays byte-identical.
	TopicID     string           `json:"topic_id,omitempty"`
	Attachments []sendAttachment `json:"attachments"`
	// Tracking narrows the project's tracking settings for this message
	// only. Omitted fields inherit; true never enables collection the
	// project did not opt into.
	Tracking *sendTracking `json:"tracking,omitempty"`
}

// sendTracking is the per-message tracking override object on a send.
type sendTracking struct {
	Open      *bool `json:"open"`
	Click     *bool `json:"click"`
	Plaintext *bool `json:"plaintext"`
}

// applyTrackingOverride turns the per-message tracking object into the
// internal X-Herald-Track header the outbox worker reads and strips before
// provider handoff.
func applyTrackingOverride(req *sendEmailRequest) {
	if req.Tracking == nil {
		return
	}
	var parts []string
	add := func(name string, v *bool) {
		if v == nil {
			return
		}
		if *v {
			parts = append(parts, name+"=on")
		} else {
			parts = append(parts, name+"=off")
		}
	}
	add("open", req.Tracking.Open)
	add("click", req.Tracking.Click)
	add("plaintext", req.Tracking.Plaintext)
	if len(parts) == 0 {
		return
	}
	if req.Headers == nil {
		req.Headers = map[string]string{}
	}
	req.Headers["X-Herald-Track"] = strings.Join(parts, ",")
}

type sendAttachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Content     string `json:"content"`
	URL         string `json:"url"`
}

const (
	maxAttachments      = 10
	maxAttachmentBytes  = 5 << 20
	maxAttachmentsTotal = 10 << 20
	maxAttachmentURL    = 8192
	// A caller-supplied URL is fetched synchronously at acceptance, so the
	// timeout bounds the send request, not a background job.
	attachmentFetchTimeout = 10 * time.Second
	maxAttachmentRedirects = 5
)

// pendingAttachment is one validated attachment before any URL fetch: base64
// ones already carry Content; URL ones carry URL and, when the caller omitted
// content_type, an empty ContentType to fill from the origin response.
type pendingAttachment struct {
	att store.Attachment
	url string
}

// prepareAttachments validates attachment shape and decodes base64 content.
// URL bytes are fetched later (fetchAttachmentURLs), after the idempotency
// check, so a replay never refetches.
func prepareAttachments(in []sendAttachment) ([]pendingAttachment, string, string) {
	if len(in) > maxAttachments {
		return nil, "too_many_attachments", "At most 10 attachments per email."
	}
	var out []pendingAttachment
	total := 0
	for _, a := range in {
		fn := strings.TrimSpace(a.Filename)
		if fn == "" || utf8.RuneCountInString(fn) > 255 || strings.ContainsAny(fn, "/\\\r\n") || strings.ContainsRune(fn, '\x00') || !utf8.ValidString(fn) {
			return nil, "invalid_attachment", "Attachment filename must be a valid UTF-8 name of at most 255 characters without path separators."
		}
		for _, r := range fn {
			if unicode.IsControl(r) || r == utf8.RuneError || !unicode.IsPrint(r) {
				return nil, "invalid_attachment", "Attachment filename must contain printable characters only."
			}
		}
		ct := strings.TrimSpace(a.ContentType)
		if ct != "" {
			if _, _, err := mime.ParseMediaType(ct); err != nil {
				return nil, "invalid_attachment", "Attachment content_type must be a valid MIME type."
			}
		}
		content := strings.TrimSpace(a.Content)
		rawURL := strings.TrimSpace(a.URL)
		if (content == "") == (rawURL == "") {
			return nil, "invalid_attachment", "Each attachment must send exactly one of content or url."
		}
		if rawURL != "" {
			if len(rawURL) > maxAttachmentURL {
				return nil, "invalid_attachment_url", "Attachment url must be at most 8192 characters."
			}
			out = append(out, pendingAttachment{att: store.Attachment{Filename: fn, ContentType: ct}, url: rawURL})
			continue
		}
		if ct == "" {
			ct = "application/octet-stream"
		}
		data, err := base64.StdEncoding.DecodeString(content)
		if err != nil {
			return nil, "invalid_attachment", "Attachment content must be base64."
		}
		if len(data) > maxAttachmentBytes {
			return nil, "attachment_too_large", "Each attachment may decode to at most 5 MiB."
		}
		total += len(data)
		if total > maxAttachmentsTotal {
			return nil, "attachment_too_large", "Attachments together may decode to at most 10 MiB."
		}
		out = append(out, pendingAttachment{att: store.Attachment{Filename: fn, ContentType: ct, Content: data}})
	}
	return out, "", ""
}

// fetchAttachmentURLs resolves every URL attachment to bytes, enforcing the
// same per-attachment and total caps as base64 ones. The guard validates the
// initial URL and every dial (redirects and rebinding included). Any failure
// returns before the email is created, so the same Idempotency-Key is safe
// to retry.
func (h *handlers) fetchAttachmentURLs(ctx context.Context, in []pendingAttachment) ([]store.Attachment, string, string, int) {
	// The common case is no URL attachments at all (plain sends): return
	// the already-decoded attachments without building an HTTP client and
	// transport for a fetch that will never happen.
	needsFetch := false
	for _, p := range in {
		if p.url != "" {
			needsFetch = true
			break
		}
	}
	if !needsFetch {
		out := make([]store.Attachment, len(in))
		for i, p := range in {
			out[i] = p.att
		}
		return out, "", "", http.StatusOK
	}
	guard := h.attachmentGuard
	if guard == nil {
		guard = netguard.NewDefault()
	}
	client := guard.HTTPClientWithMaxRedirects(attachmentFetchTimeout, maxAttachmentRedirects)
	total := 0
	for _, p := range in {
		total += len(p.att.Content)
	}
	out := make([]store.Attachment, 0, len(in))
	for _, p := range in {
		att := p.att
		if p.url != "" {
			u, err := url.Parse(p.url)
			if err != nil || u.User != nil {
				return nil, "invalid_attachment_url", "Attachment url must be http or https with a host and no credentials.", http.StatusBadRequest
			}
			if err := guard.ValidateURL(ctx, p.url); err != nil {
				return nil, "invalid_attachment_url", "Attachment url must be http or https and resolve only to public IP addresses. Private, loopback, link-local and metadata-service addresses are blocked unless the operator explicitly allowlists them.", http.StatusBadRequest
			}
			data, contentType, code, msg, status := fetchAttachment(ctx, client, p.url)
			if code != "" {
				return nil, code, msg, status
			}
			if len(data) > maxAttachmentBytes {
				return nil, "attachment_too_large", "Each attachment may fetch to at most 5 MiB.", http.StatusBadRequest
			}
			total += len(data)
			if total > maxAttachmentsTotal {
				return nil, "attachment_too_large", "Attachments together may fetch and decode to at most 10 MiB.", http.StatusBadRequest
			}
			att.Content = data
			if att.ContentType == "" {
				att.ContentType = contentType
			}
		}
		out = append(out, att)
	}
	return out, "", "", http.StatusOK
}

func fetchAttachment(ctx context.Context, client *http.Client, rawURL string) ([]byte, string, string, string, int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", "invalid_attachment_url", "Attachment url must be http or https with a host and no credentials.", http.StatusBadRequest
	}
	req.Header.Set("User-Agent", "herald-attachment-fetch")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "attachment_fetch_failed", "Could not fetch the attachment url. Try again shortly.", http.StatusBadGateway
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "attachment_fetch_failed", "Could not fetch the attachment url. Try again shortly.", http.StatusBadGateway
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAttachmentBytes+1))
	if err != nil {
		return nil, "", "attachment_fetch_failed", "Could not fetch the attachment url. Try again shortly.", http.StatusBadGateway
	}
	contentType := "application/octet-stream"
	if mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err == nil {
		contentType = mt
	}
	return data, contentType, "", "", http.StatusOK
}

func parseAddressList(values []string) ([]string, error) {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, v := range values {
		a, err := mail.ParseAddress(v)
		if err != nil || !strings.Contains(a.Address, "@") {
			return nil, errors.New(v + " is not a valid email address")
		}
		address := strings.ToLower(a.Address)
		if !seen[address] {
			seen[address] = true
			out = append(out, address)
		}
	}
	return out, nil
}

func canonicalBody(in sendEmailRequest) []byte {
	cp := in
	cp.To = append([]string{}, in.To...)
	cp.CC = append([]string{}, in.CC...)
	cp.BCC = append([]string{}, in.BCC...)
	if len(cp.Attachments) == 0 {
		cp.Attachments = nil
	}
	sort.Strings(cp.To)
	sort.Strings(cp.CC)
	sort.Strings(cp.BCC)
	b, _ := json.Marshal(cp) // encoding/json orders map keys
	return b
}

func emailMode(e store.Email) string {
	if e.Mode == "" {
		return string(apikey.Live)
	}
	return e.Mode
}

func emailSummary(e store.Email) gin.H {
	to := []string{}
	for _, r := range e.Recipients {
		if r.Kind == "to" {
			to = append(to, r.Address)
		}
	}
	return gin.H{
		"id": e.ID, "status": e.Status, "mode": emailMode(e), "from": e.Sender, "to": to, "subject": e.Subject,
		"tags": e.Tags, "created_at": e.CreatedAt, "last_event_at": e.LastEventAt,
		"provider": e.Provider, "attempts": e.Attempts, "sent_at": e.SentAt,
	}
}

func emailJSON(e store.Email) gin.H {
	out := emailSummary(e)
	headers := []gin.H{}
	keys := make([]string, 0, len(e.Headers))
	for k := range e.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		headers = append(headers, gin.H{"name": k, "value": e.Headers[k]})
	}
	out["message_id"] = e.MessageID
	out["reply_to"] = e.ReplyTo
	out["scheduled_at"] = e.ScheduledAt
	out["sent_at"] = e.SentAt
	out["provider"] = e.Provider
	out["provider_message_id"] = e.ProviderMessageID
	out["last_error"] = e.LastError
	out["next_attempt_at"] = e.NextAttemptAt
	out["updated_at"] = e.UpdatedAt
	out["headers"] = headers
	out["html"] = e.HTML
	out["text"] = e.Text
	out["template_id"] = e.TemplateID
	out["template_version"] = e.TemplateVersion
	out["topic_id"] = e.TopicID
	vars := e.Variables
	if vars == nil {
		vars = map[string]string{}
	}
	out["variables"] = vars
	atts := []gin.H{}
	for i, a := range e.Attachments {
		atts = append(atts, gin.H{"index": i, "filename": a.Filename, "content_type": a.ContentType, "size_bytes": a.SizeBytes})
	}
	out["attachments"] = atts
	recipients := []gin.H{}
	for _, r := range e.Recipients {
		recipients = append(recipients, gin.H{"kind": r.Kind, "address": r.Address, "status": r.Status})
	}
	out["recipients"] = recipients
	out["attempts"] = e.Attempts
	out["idempotency_key"] = e.IdempotencyKey
	size := int64(0)
	if e.HTML != nil {
		size += int64(len(*e.HTML))
	}
	if e.Text != nil {
		size += int64(len(*e.Text))
	}
	for _, a := range e.Attachments {
		size += a.SizeBytes
	}
	out["size_bytes"] = size
	out["api_key_id"] = e.APIKeyID
	out["api_key_name"] = e.APIKeyName
	out["body_retention_days"] = e.BodyRetentionDays
	out["body_present"] = e.BodyPresent
	var bounce any
	if e.Bounce != nil {
		bounce = gin.H{"type": e.Bounce.Type, "smtp_code": e.Bounce.SMTPCode, "diagnostic": e.Bounce.Diagnostic, "suppressed": e.Bounce.Suppressed}
	}
	out["bounce"] = bounce
	return out
}

// requestError is a rejection the caller maps onto its own error shape:
// /v1 answers {error:{code,message}}, /resend/* answers Resend's envelope.
type requestError struct {
	status int
	code   string
	msg    string
}

func badRequest(code, msg string) *requestError {
	return &requestError{status: http.StatusBadRequest, code: code, msg: msg}
}

// normalizeEmailRequest validates req and rewrites it into the canonical
// form the idempotency hash and the store see: trimmed addresses, deduped
// recipients, empty optional fields dropped.
func normalizeEmailRequest(req *sendEmailRequest) *requestError {
	hasTemplate := req.TemplateID != ""
	if hasTemplate {
		if (req.HTML != nil && *req.HTML != "") || (req.Text != nil && *req.Text != "") {
			return badRequest("invalid_request", "template_id provides html and text; omit them.")
		}
		if req.TemplateVersion < 0 {
			return badRequest("invalid_request", "template_version must be a positive version number.")
		}
	} else if len(req.Variables) > 0 || req.TemplateVersion != 0 {
		return badRequest("invalid_request", "variables and template_version require template_id.")
	}
	if msg := validateVariables(req.Variables); msg != "" {
		return badRequest("invalid_variables", msg)
	}
	req.From = strings.TrimSpace(req.From)
	subjectOK := strings.TrimSpace(req.Subject) != "" || hasTemplate
	if req.From == "" || len(req.To) == 0 || len(req.To) > 50 || len(req.CC) > 50 || len(req.BCC) > 50 || !subjectOK || len(req.Subject) > 998 {
		msg := "from, subject and one to fifty recipients are required."
		if hasTemplate {
			msg = "from and one to fifty recipients are required."
		}
		return badRequest("invalid_request", msg)
	}
	if strings.ContainsAny(req.Subject, "\r\n") {
		return badRequest("invalid_subject", "subject must not contain newlines.")
	}
	if strings.ContainsAny(req.From, "\r\n") {
		return badRequest("invalid_sender", "from must not contain newlines.")
	}
	if _, err := mail.ParseAddress(req.From); err != nil {
		return badRequest("invalid_sender", "from must be a valid RFC 5322 address.")
	}
	if req.ReplyTo != nil && *req.ReplyTo != "" {
		if strings.ContainsAny(*req.ReplyTo, "\r\n") {
			return badRequest("invalid_reply_to", "reply_to must not contain newlines.")
		}
		if _, err := mail.ParseAddressList(*req.ReplyTo); err != nil {
			return badRequest("invalid_reply_to", "reply_to must be a valid RFC 5322 address list.")
		}
	}
	req.MessageID = strings.TrimSpace(req.MessageID)
	if req.MessageID != "" && !messageid.Valid(req.MessageID) {
		return badRequest("invalid_message_id", "message_id must be a valid RFC 5322 Message-ID in angle brackets, for example <id@example.com>.")
	}
	for name, value := range req.Headers {
		if !provider.ValidCustomHeader(name, value) {
			return badRequest("invalid_header", "Custom headers must be valid RFC 5322 fields and must not replace herald-controlled headers.")
		}
	}
	if !hasTemplate && (req.HTML == nil || *req.HTML == "") && (req.Text == nil || *req.Text == "") {
		return badRequest("invalid_request", "Send html, text, or both.")
	}
	var err error
	if req.To, err = parseAddressList(req.To); err != nil {
		return badRequest("invalid_recipient", err.Error())
	}
	if req.CC, err = parseAddressList(req.CC); err != nil {
		return badRequest("invalid_recipient", err.Error())
	}
	if req.BCC, err = parseAddressList(req.BCC); err != nil {
		return badRequest("invalid_recipient", err.Error())
	}
	if req.HTML != nil && *req.HTML == "" {
		req.HTML = nil
	}
	if req.Text != nil && *req.Text == "" {
		req.Text = nil
	}
	if req.ReplyTo != nil && *req.ReplyTo == "" {
		req.ReplyTo = nil
	}
	if req.Headers == nil {
		req.Headers = map[string]string{}
	}
	if req.Tags == nil {
		req.Tags = map[string]string{}
	}
	if req.Variables == nil {
		req.Variables = map[string]string{}
	}
	// Validate attachment shape here so batch pre-validation rejects the
	// whole batch before anything is queued; URL bytes are not fetched
	// until queueEmail, after the idempotency check.
	if _, badCode, badMsg := prepareAttachments(req.Attachments); badCode != "" {
		return badRequest(badCode, badMsg)
	}
	return nil
}

// sendingKeyID is the api_keys row id behind this request, or "" for a
// dashboard session (whose synthetic key id is not a key row) — session
// sends store no API-key identity.
func sendingKeyID(c *gin.Context) string {
	if sessionOf(c).ID != "" {
		return ""
	}
	return keyOf(c).ID
}

// actorUserID is the dashboard user behind this request, or "" for an
// API-key request. Together with sendingKeyID it snapshots the actor
// onto acceptance and cancel events at insert time.
func actorUserID(c *gin.Context) string {
	if sessionOf(c).ID == "" {
		return ""
	}
	return sessionOf(c).UserID
}

func actorOf(c *gin.Context) store.EventActor {
	return store.EventActor{APIKeyID: sendingKeyID(c), UserID: actorUserID(c), IP: peerIP(c)}
}

// senderDomains extracts the normalized domains from the From address and
// every Reply-To mailbox, so both must be owned by the sending project.
func senderDomains(from string, replyTo *string) ([]string, *requestError) {
	var domains []string
	seen := map[string]bool{}
	add := func(address string) *requestError {
		addr, err := mail.ParseAddress(address)
		if err != nil {
			return &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_owned", msg: "The sender domain must be a verified, sending-enabled domain in this project."}
		}
		_, rawDomain, ok := strings.Cut(addr.Address, "@")
		if !ok {
			return &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_owned", msg: "The sender domain must be a verified, sending-enabled domain in this project."}
		}
		domain, ok := domainname.Normalize(rawDomain)
		if !ok {
			return &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_owned", msg: "The sender domain must be a verified, sending-enabled domain in this project."}
		}
		if !seen[domain] {
			seen[domain] = true
			domains = append(domains, domain)
		}
		return nil
	}
	if strings.TrimSpace(from) != "" {
		if rerr := add(from); rerr != nil {
			return nil, rerr
		}
	}
	if replyTo != nil && strings.TrimSpace(*replyTo) != "" {
		addrs, err := mail.ParseAddressList(*replyTo)
		if err != nil {
			return nil, &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_owned", msg: "The reply_to domain must be a verified, sending-enabled domain in this project."}
		}
		for _, a := range addrs {
			if rerr := add(a.Address); rerr != nil {
				return nil, rerr
			}
		}
	}
	return domains, nil
}

// checkSenderDomain requires a live sender domain to be registered for this
// project, verified and sending-enabled. The lightweight read avoids pulling
// the domain row's encrypted DKIM private key on the accept path.
func (h *handlers) checkSenderDomain(ctx context.Context, projectID, domain string) *requestError {
	name, status, sending, found, err := h.store.DomainSendingByName(ctx, projectID, domain)
	if err != nil {
		h.log.ErrorContext(ctx, "read sender domain", "error", err)
		return &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check the sender domain. Try again shortly."}
	}
	if !found {
		return &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_owned", msg: "The sender domain must be a verified, sending-enabled domain in this project."}
	}
	if status != "verified" {
		return &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_verified", msg: "The sender domain " + name + " is not verified. Verify its DNS records in the Domains screen before sending from it."}
	}
	if !sending {
		return &requestError{status: http.StatusUnprocessableEntity, code: "domain_sending_disabled", msg: "Sending is disabled for the domain " + name + ". Re-enable it in the Domains screen to send from it."}
	}
	return nil
}

// senderDomainGate refuses a live send whose From or Reply-To domains are not
// verified sending domains owned by the project. Already-queued mail is
// caught again at provider handoff in the worker. Test-mode sends are exempt
// (sandbox only, never handed to a provider).
func (h *handlers) senderDomainGate(ctx context.Context, projectID, mode, from string, replyTo *string) *requestError {
	if apikey.Mode(mode) == apikey.Test {
		return nil
	}
	domains, rerr := senderDomains(from, replyTo)
	if rerr != nil {
		return rerr
	}
	for _, domain := range domains {
		if rerr := h.checkSenderDomain(ctx, projectID, domain); rerr != nil {
			return rerr
		}
	}
	return nil
}

// replyToDomainGate applies the sender-domain ownership rules to Reply-To
// when the From domain was already checked by the combined preflight query.
func (h *handlers) replyToDomainGate(ctx context.Context, projectID, mode string, replyTo *string) *requestError {
	if apikey.Mode(mode) == apikey.Test || replyTo == nil || strings.TrimSpace(*replyTo) == "" {
		return nil
	}
	domains, rerr := senderDomains("", replyTo)
	if rerr != nil {
		return rerr
	}
	for _, domain := range domains {
		if rerr := h.checkSenderDomain(ctx, projectID, domain); rerr != nil {
			return rerr
		}
	}
	return nil
}

// queueEmail validates, dedupes and suppresses-filter req, then creates the
// outbound row. It is the single send path for /v1/emails, template
// test-sends and /resend/emails. With TemplateID set, the template supplies
// the subject (unless the request overrides it) and the bodies, rendered
// with Variables; the hash and the idempotency pre-check run on the
// client's fields before rendering, so a replay never depends on the
// template still existing.
func (h *handlers) queueEmail(ctx context.Context, projectID string, mode string, req sendEmailRequest, idemKey string, actor store.EventActor) (store.Email, bool, *requestError) {
	if strings.TrimSpace(req.From) == "" {
		if def, derr := h.store.GetDefaultSenderIdentity(ctx, projectID); derr == nil {
			req.From = formatSenderFrom(def)
			if (req.ReplyTo == nil || strings.TrimSpace(*req.ReplyTo) == "") && def.ReplyTo != "" {
				rt := def.ReplyTo
				req.ReplyTo = &rt
			}
		} else if !errors.Is(derr, store.ErrNotFound) {
			return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read default sender identity. Try again shortly."}
		}
	}
	if rerr := normalizeEmailRequest(&req); rerr != nil {
		return store.Email{}, false, rerr
	}
	if len(idemKey) > 255 {
		return store.Email{}, false, badRequest("invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.")
	}
	// The canonical-body hash exists only to dedupe/conflict-check a
	// keyed send; hashing every non-keyed request was pure accept-path
	// CPU (and a full second marshal of the bodies).
	var hash [sha256.Size]byte
	if idemKey != "" {
		hash = sha256.Sum256(canonicalBody(req))
		e, duplicate, err := h.store.FindIdempotentEmailScoped(ctx, projectID, "http", mode, idemKey, hash[:])
		if errors.Is(err, store.ErrIdempotencyConflict) {
			return store.Email{}, false, &requestError{status: http.StatusConflict, code: "idempotency_conflict", msg: "That Idempotency-Key was already used with a different payload."}
		}
		if err != nil {
			h.log.ErrorContext(ctx, "check idempotency key", "error", err)
			return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check the idempotency key. Try again shortly."}
		}
		if duplicate {
			return e, true, nil
		}
	}
	applyTrackingOverride(&req)
	// Plain sends (no template, no attachments) have nothing between the
	// three read gates, so one combined statement answers the sender-domain
	// switch, organization quota and suppression check before the write.
	// Template/attachment sends keep the original step order.
	plain := req.TemplateID == "" && len(req.Attachments) == 0
	var preflight store.SendPreflight
	if plain {
		all := append(append(append([]string{}, req.To...), req.CC...), req.BCC...)
		domain := ""
		if addr, err := mail.ParseAddress(req.From); err == nil {
			if _, d, ok := strings.Cut(addr.Address, "@"); ok {
				domain = d
			}
		}
		live := mode != string(apikey.Test)
		pf, err := h.store.SendPreflight(ctx, projectID, domain, live, all)
		if err != nil {
			h.log.ErrorContext(ctx, "check send gate", "error", err)
			return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check the sender domain. Try again shortly."}
		}
		preflight = pf
		if live {
			if !preflight.DomainFound {
				return store.Email{}, false, &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_owned", msg: "The sender domain must be a verified, sending-enabled domain in this project."}
			}
			if preflight.DomainStatus != "verified" {
				return store.Email{}, false, &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_verified", msg: "The sender domain " + preflight.DomainName + " is not verified. Verify its DNS records in the Domains screen before sending from it."}
			}
			if !preflight.DomainSending {
				return store.Email{}, false, &requestError{status: http.StatusUnprocessableEntity, code: "domain_sending_disabled", msg: "Sending is disabled for the domain " + preflight.DomainName + ". Re-enable it in the Domains screen to send from it."}
			}
			if rerr := h.replyToDomainGate(ctx, projectID, mode, req.ReplyTo); rerr != nil {
				return store.Email{}, false, rerr
			}
		}
		if live && preflight.OrgQuotaExceeded {
			return store.Email{}, false, &requestError{status: http.StatusTooManyRequests, code: "org_quota_exceeded", msg: "The monthly message limit for this organization is exhausted."}
		}
		if live && preflight.ProjectQuotaExceeded {
			return store.Email{}, false, &requestError{status: http.StatusTooManyRequests, code: "project_quota_exceeded", msg: "The monthly message limit for this project is exhausted."}
		}
	} else {
		if rerr := h.senderDomainGate(ctx, projectID, mode, req.From, req.ReplyTo); rerr != nil {
			return store.Email{}, false, rerr
		}
		if mode != string(apikey.Test) {
			over, err := h.store.OrgQuotaExceeded(ctx, projectID)
			if err != nil {
				h.log.ErrorContext(ctx, "check organization quota", "error", err)
				return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check the organization quota. Try again shortly."}
			}
			if over {
				return store.Email{}, false, &requestError{status: http.StatusTooManyRequests, code: "org_quota_exceeded", msg: "The monthly message limit for this organization is exhausted."}
			}
			over, err = h.store.ProjectQuotaExceeded(ctx, projectID)
			if err != nil {
				h.log.ErrorContext(ctx, "check project quota", "error", err)
				return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check the project quota. Try again shortly."}
			}
			if over {
				return store.Email{}, false, &requestError{status: http.StatusTooManyRequests, code: "project_quota_exceeded", msg: "The monthly message limit for this project is exhausted."}
			}
		}
	}
	var templateIDPtr *string
	var templateVersionPtr *int
	if req.TemplateID != "" {
		src, rerr := h.templateSourceCtx(ctx, projectID, req.TemplateID, req.TemplateVersion)
		if rerr != nil {
			return store.Email{}, false, rerr
		}
		subjectSrc := src.Subject
		if strings.TrimSpace(req.Subject) != "" {
			subjectSrc = req.Subject
		}
		rendered, err := render.Render(render.Input{Subject: subjectSrc, HTML: src.HTML, Text: src.Text, Format: src.Format}, req.Variables)
		if rerr := h.renderRequestError(ctx, err); rerr != nil {
			return store.Email{}, false, rerr
		}
		// A variable value can smuggle newlines into the subject line.
		if strings.ContainsAny(rendered.Subject, "\r\n") || len(rendered.Subject) > 998 {
			return store.Email{}, false, badRequest("invalid_subject", "The rendered subject must be one line of at most 998 characters.")
		}
		req.Subject, req.HTML, req.Text = rendered.Subject, rendered.HTML, rendered.Text
		version := src.Version
		templateIDPtr, templateVersionPtr = &req.TemplateID, &version
	}
	// URL attachments fetch only now: an idempotent replay above returns the
	// original without touching the origin, and a fetch failure below still
	// creates no email, so the caller may retry with the same key.
	pending, badCode, badMsg := prepareAttachments(req.Attachments)
	if badCode != "" {
		return store.Email{}, false, badRequest(badCode, badMsg)
	}
	attachments, badCode, badMsg, badStatus := h.fetchAttachmentURLs(ctx, pending)
	if badCode != "" {
		return store.Email{}, false, &requestError{status: badStatus, code: badCode, msg: badMsg}
	}
	all := append(append(append([]string{}, req.To...), req.CC...), req.BCC...)
	var hits map[string]store.Suppression
	if plain {
		hits = preflight.Suppressions
	} else {
		var err error
		hits, err = h.store.SuppressedAddresses(ctx, projectID, all)
		if err != nil {
			h.log.ErrorContext(ctx, "check suppressions", "error", err)
			return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check suppressions. Try again shortly."}
		}
	}
	without := func(values []string) []string {
		out := []string{}
		for _, v := range values {
			if _, blocked := hits[v]; !blocked {
				out = append(out, v)
			}
		}
		return out
	}
	dropped := hits
	req.To, req.CC, req.BCC = without(req.To), without(req.CC), without(req.BCC)
	// A topic-scoped send drops recipients whose contact explicitly
	// unsubscribed from the topic (section 4.7). Acceptance-time only,
	// like the suppression drop above; non-contacts and unset rows pass.
	var topicIDPtr *string
	if req.TopicID != "" {
		if _, err := h.store.GetTopic(ctx, projectID, req.TopicID); errors.Is(err, store.ErrNotFound) {
			return store.Email{}, false, badRequest("invalid_request", "topic_id does not exist in this project.")
		} else if err != nil {
			h.log.ErrorContext(ctx, "read topic", "error", err)
			return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check the topic. Try again shortly."}
		}
		topicIDPtr = &req.TopicID
		remaining := append(append(append([]string{}, req.To...), req.CC...), req.BCC...)
		unsub, err := h.store.TopicUnsubscribedAddresses(ctx, projectID, req.TopicID, remaining)
		if err != nil {
			h.log.ErrorContext(ctx, "check topic subscriptions", "error", err)
			return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check topic subscriptions. Try again shortly."}
		}
		keep := func(values []string) []string {
			out := []string{}
			for _, v := range values {
				if !unsub[v] {
					out = append(out, v)
				}
			}
			return out
		}
		req.To, req.CC, req.BCC = keep(req.To), keep(req.CC), keep(req.BCC)
	}
	e, duplicate, err := h.store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Mode: mode, Sender: req.From, MessageID: req.MessageID, Subject: req.Subject, HTML: req.HTML, Text: req.Text,
		ReplyTo: req.ReplyTo, Headers: req.Headers, Tags: req.Tags, To: req.To, CC: req.CC, BCC: req.BCC,
		ScheduledAt: req.ScheduledAt, Attachments: attachments, IdempotencyKey: idemKey, IdempotencyTransport: "http", BodyHash: hash[:], Dropped: dropped,
		TemplateID: templateIDPtr, TemplateVersion: templateVersionPtr, Variables: req.Variables, TopicID: topicIDPtr, APIKeyID: actor.APIKeyID, ActorUserID: actor.UserID,
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		return store.Email{}, false, &requestError{status: http.StatusConflict, code: "idempotency_conflict", msg: "That Idempotency-Key was already used with a different payload."}
	}
	if errors.Is(err, store.ErrMessageIDExists) {
		return store.Email{}, false, &requestError{status: http.StatusConflict, code: "message_id_exists", msg: "That message_id is already used by another email in this project."}
	}
	if err != nil {
		h.log.ErrorContext(ctx, "create email", "error", err)
		return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not queue the email. Try again shortly."}
	}
	return e, duplicate, nil
}

func (h *handlers) sendEmail(c *gin.Context) {
	var req sendEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON for an email.")
		return
	}
	h.queueAndRespond(c, req, c.GetHeader("Idempotency-Key"))
}

// queueAndRespond runs the shared send path and writes the /v1 response:
// POST /v1/emails and template test-sends both land here.
func (h *handlers) queueAndRespond(c *gin.Context, req sendEmailRequest, idemKey string) {
	e, duplicate, rerr := h.queueEmail(c.Request.Context(), keyOf(c).ProjectID, keyOf(c).Mode, req, idemKey, actorOf(c))
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	status := http.StatusAccepted
	if duplicate {
		status = http.StatusOK
	}
	c.JSON(status, gin.H{"id": e.ID, "status": e.Status, "mode": emailMode(e), "message_id": e.MessageID})
}

func dropSuppressed(values []string, hits map[string]store.Suppression) []string {
	out := []string{}
	for _, v := range values {
		if _, blocked := hits[v]; !blocked {
			out = append(out, v)
		}
	}
	return out
}

const maxBatchEmails = 100

func (h *handlers) getEmail(c *gin.Context) {
	e, err := h.store.GetEmail(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no email with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get email", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the email. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, emailJSON(e))
}

func pageLimit(c *gin.Context) int {
	var q struct {
		Limit int `form:"limit"`
	}
	_ = c.ShouldBindQuery(&q)
	return q.Limit
}

func parseCreatedBound(raw string) (time.Time, error) {
	if t, err := time.Parse(time.DateOnly, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

func emailListFilter(c *gin.Context) (store.EmailFilter, bool) {
	filter := store.EmailFilter{
		Status: c.Query("status"), Q: c.Query("q"), Cursor: c.Query("cursor"), Limit: pageLimit(c),
	}
	if raw, present := c.GetQuery("mode"); present {
		if raw != string(apikey.Live) && raw != string(apikey.Test) {
			fail(c, http.StatusBadRequest, "invalid_filter", "mode must be live or test.")
			return filter, false
		}
		filter.Mode = raw
	}
	if raw, present := c.GetQuery("tag"); present {
		key, value, ok := strings.Cut(raw, "=")
		if !ok || key == "" || value == "" {
			fail(c, http.StatusBadRequest, "invalid_filter", "tag must be an exact key=value pair.")
			return filter, false
		}
		filter.TagKey, filter.TagValue = key, value
	}
	if raw, present := c.GetQuery("to"); present {
		addresses, err := parseAddressList([]string{raw})
		if err != nil || len(addresses) != 1 {
			fail(c, http.StatusBadRequest, "invalid_filter", "to must be one valid email address.")
			return filter, false
		}
		filter.To = addresses[0]
	}
	if raw, present := c.GetQuery("from"); present {
		addresses, err := parseAddressList([]string{raw})
		if err != nil || len(addresses) != 1 {
			fail(c, http.StatusBadRequest, "invalid_filter", "from must be one valid email address.")
			return filter, false
		}
		filter.From = addresses[0]
	}
	if domain, ok := queryDomain(c); !ok {
		return filter, false
	} else {
		filter.Domain = domain
	}
	if raw, present := c.GetQuery("provider"); present {
		provider := strings.TrimSpace(raw)
		if provider == "" || len(provider) > 100 || strings.ContainsAny(provider, " \t\r\n") {
			fail(c, http.StatusBadRequest, "invalid_filter", "provider must be one provider name like ses.")
			return filter, false
		}
		filter.Provider = provider
	}
	if raw, present := c.GetQuery("api_key_id"); present {
		keyID := strings.TrimSpace(raw)
		if keyID == "" || len(keyID) > 100 || strings.ContainsAny(keyID, " \t\r\n") {
			fail(c, http.StatusBadRequest, "invalid_filter", "api_key_id must be one API key id like ak_...")
			return filter, false
		}
		filter.APIKeyID = keyID
	}
	filter.Subject = c.Query("subject")
	filter.ID = c.Query("id")
	for _, param := range []string{"after", "before"} {
		raw, present := c.GetQuery(param)
		if !present {
			continue
		}
		bound, err := parseCreatedBound(raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", param+" must be an RFC 3339 timestamp or YYYY-MM-DD.")
			return filter, false
		}
		if param == "after" {
			filter.After = &bound
		} else {
			filter.Before = &bound
		}
	}
	return filter, true
}

// queryDomain reads the exact sender-domain query filter (domain),
// normalized the same way on the email and inbound lists. Absent means
// ("", true).
func queryDomain(c *gin.Context) (string, bool) {
	raw, present := c.GetQuery("domain")
	if !present {
		return "", true
	}
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	if domain == "" || len(domain) > 253 || strings.ContainsAny(domain, " @/\\<>") {
		fail(c, http.StatusBadRequest, "invalid_filter", "domain must be a plain domain name like mail.example.com.")
		return "", false
	}
	return domain, true
}

// queryMailbox reads one exact-mailbox query filter (from/to) already
// validated the same way as the email list `to` filter. Absent means ("", true).
func queryMailbox(c *gin.Context, param string) (string, bool) {
	raw, present := c.GetQuery(param)
	if !present {
		return "", true
	}
	addresses, err := parseAddressList([]string{raw})
	if err != nil || len(addresses) != 1 {
		fail(c, http.StatusBadRequest, "invalid_filter", param+" must be one valid email address.")
		return "", false
	}
	return addresses[0], true
}

func (h *handlers) listEmails(c *gin.Context) {
	filter, ok := emailListFilter(c)
	if !ok {
		return
	}
	emails, next, err := h.store.ListEmails(c.Request.Context(), keyOf(c).ProjectID, filter)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list emails", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list emails. Try again shortly.")
		return
	}
	counts, err := h.store.CountEmailsByStatus(c.Request.Context(), keyOf(c).ProjectID, filter)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "count emails by status", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not count emails. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, e := range emails {
		data = append(data, emailSummary(e))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next), "status_counts": counts})
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (h *handlers) clearSandbox(c *gin.Context) {
	deleted, err := h.store.ClearTestEmails(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "clear sandbox", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not clear the sandbox. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": deleted})
}

func (h *handlers) cancelEmail(c *gin.Context) {
	e, err := h.store.CancelScheduledEmail(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no email with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrNotCancellable) {
		fail(c, http.StatusConflict, "email_not_cancellable", "Only a scheduled email can be canceled.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "cancel email", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not cancel the email. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": e.ID, "status": e.Status})
}

// attachmentDisposition renders a safe Content-Disposition header for a
// download. ASCII names keep the historical quoted form with quotes, newlines
// and backslashes stripped; non-ASCII names include an ASCII fallback filename
// alongside RFC 2231 / RFC 5987 encoding (RFC 6266 section 4.3).
func attachmentDisposition(filename string) string {
	name := strings.NewReplacer("\r", "", "\n", "", `"`, "", `\`, "").Replace(filename)
	ascii := true
	for i := 0; i < len(name); i++ {
		if name[i] < 32 || name[i] > 126 {
			ascii = false
			break
		}
	}
	if ascii {
		if name == "" {
			name = "download"
		}
		return `attachment; filename="` + name + `"`
	}
	var fb strings.Builder
	for _, r := range name {
		if r >= 32 && r <= 126 {
			fb.WriteRune(r)
		} else {
			fb.WriteByte('_')
		}
	}
	fallback := strings.TrimSpace(fb.String())
	if fallback == "" {
		fallback = "download"
	}
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		if strings.Contains(v, "filename*=") && !strings.Contains(v, "filename=") {
			return strings.Replace(v, "attachment; ", `attachment; filename="`+fallback+`"; `, 1)
		}
		return v
	}
	return `attachment; filename="` + fallback + `"`
}

// getEmailAttachment serves one stored outbound attachment by its
// zero-based index from the detail read's attachments list. Mirrors the
// inbound attachment download; unknown/foreign/out-of-range is a 404.
func (h *handlers) getEmailAttachment(c *gin.Context) {
	idx, err := strconv.Atoi(c.Param("index"))
	if err != nil || idx < 0 {
		fail(c, http.StatusNotFound, "not_found", "There is no attachment at that index on this email.")
		return
	}
	a, err := h.store.GetEmailAttachment(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), idx)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no attachment at that index on this email.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get email attachment", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the attachment. Try again shortly.")
		return
	}
	if len(a.Content) == 0 && a.SizeBytes > 0 {
		fail(c, http.StatusGone, "attachment_purged", "This attachment was removed by the project retention policy.")
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", attachmentDisposition(a.Filename))
	c.Data(http.StatusOK, a.ContentType, a.Content)
}

// getEmailReplies lists inbound messages threaded as replies to one
// outbound email (matched on In-Reply-To/References at parse time).
func (h *handlers) getEmailReplies(c *gin.Context) {
	projectID, emailID := keyOf(c).ProjectID, c.Param("id")
	if _, err := h.store.GetEmail(c.Request.Context(), projectID, emailID); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no email with that id in this project.")
		return
	} else if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read email for replies", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the email. Try again shortly.")
		return
	}
	msgs, err := h.store.ListInboundReplies(c.Request.Context(), projectID, emailID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list email replies", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list replies. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, m := range msgs {
		data = append(data, inboundSummary(m))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

// resendEmail queues a new email copied from a stored one: sender, the
// to/cc/bcc recipient split, subject, bodies, reply-to, custom headers,
// tags, topic and attachment bytes all carry over, and the copy goes
// through the same send path as POST /v1/emails (sender-domain gate,
// suppression and topic-unsubscribe drops, events). Bodies are the stored
// rendered ones, so a template send resends even after its template is
// gone. An email whose bodies retention swept returns 409
// email_body_swept instead of queueing an empty send.
func (h *handlers) resendEmail(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	src, err := h.store.GetEmail(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no email with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read email to resend", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the email. Try again shortly.")
		return
	}
	if !src.BodyPresent {
		fail(c, http.StatusConflict, "email_body_swept", "That email's bodies were removed by the retention policy; there is nothing to resend.")
		return
	}
	req := sendEmailRequest{
		From: src.Sender, Subject: src.Subject, HTML: src.HTML, Text: src.Text,
		ReplyTo: src.ReplyTo, Headers: src.Headers, Tags: src.Tags,
	}
	for _, r := range src.Recipients {
		switch r.Kind {
		case "to":
			req.To = append(req.To, r.Address)
		case "cc":
			req.CC = append(req.CC, r.Address)
		case "bcc":
			req.BCC = append(req.BCC, r.Address)
		}
	}
	if src.TopicID != nil {
		req.TopicID = *src.TopicID
	}
	for _, a := range src.Attachments {
		if len(a.Content) == 0 && a.SizeBytes > 0 {
			fail(c, http.StatusConflict, "email_body_swept", "An attachment was removed by the retention policy.")
			return
		}
		req.Attachments = append(req.Attachments, sendAttachment{
			Filename: a.Filename, ContentType: a.ContentType,
			Content: base64.StdEncoding.EncodeToString(a.Content),
		})
	}
	h.queueAndRespond(c, req, c.GetHeader("Idempotency-Key"))
}

func (h *handlers) registerEmailRoutes(v1 *gin.RouterGroup) {
	v1.POST("/emails", need(apikey.EmailsSend), h.sendEmail)
	v1.GET("/emails", need(apikey.EmailsRead), h.listEmails)
	v1.GET("/emails/:id", need(apikey.EmailsRead), h.getEmail)
	v1.GET("/emails/:id/attachments/:index", need(apikey.EmailsRead), h.getEmailAttachment)
	v1.GET("/emails/:id/replies", need(apikey.EmailsRead), h.getEmailReplies)
	v1.POST("/emails/clear-sandbox", need(apikey.EmailsAdmin), needLiveKey(), h.clearSandbox)
	v1.POST("/emails/:id/cancel", need(apikey.EmailsSend), h.cancelEmail)
	v1.POST("/emails/:id/resend", need(apikey.EmailsSend), h.resendEmail)
	v1.POST("/emails/batch", need(apikey.EmailsSend), h.sendEmailsBatch)
	v1.POST("/sandbox/simulate", need(apikey.EmailsSend), h.simulateSandboxEmail)
}
