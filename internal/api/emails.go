package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/mail"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/store"
)

type sendEmailRequest struct {
	From        string            `json:"from"`
	To          []string          `json:"to"`
	CC          []string          `json:"cc"`
	BCC         []string          `json:"bcc"`
	Subject     string            `json:"subject"`
	HTML        *string           `json:"html"`
	Text        *string           `json:"text"`
	ReplyTo     *string           `json:"reply_to"`
	Headers     map[string]string `json:"headers"`
	Tags        map[string]string `json:"tags"`
	ScheduledAt *time.Time        `json:"scheduled_at"`
	// Template fields carry omitempty so the canonical idempotency hash of a
	// plain (template-less) send is byte-identical to the v0.1 hash.
	TemplateID      string            `json:"template_id,omitempty"`
	TemplateVersion int               `json:"template_version,omitempty"`
	Variables       map[string]string `json:"variables,omitempty"`
	Attachments     []sendAttachment  `json:"attachments"`
}

type sendAttachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Content     string `json:"content"`
}

const (
	maxAttachments      = 10
	maxAttachmentBytes  = 5 << 20
	maxAttachmentsTotal = 10 << 20
)

func decodeAttachments(in []sendAttachment) ([]store.Attachment, string, string) {
	if len(in) > maxAttachments {
		return nil, "too_many_attachments", "At most 10 attachments per email."
	}
	var out []store.Attachment
	total := 0
	for _, a := range in {
		fn := strings.TrimSpace(a.Filename)
		if fn == "" || len(fn) > 255 || strings.ContainsAny(fn, "/\\\r\n") || strings.ContainsRune(fn, '\x00') {
			return nil, "invalid_attachment", "Attachment filename must be a bare name of at most 255 characters."
		}
		for _, r := range fn {
			if r < 32 || r > 126 {
				return nil, "invalid_attachment", "Attachment filename must be printable ASCII."
			}
		}
		ct := strings.TrimSpace(a.ContentType)
		if ct == "" {
			ct = "application/octet-stream"
		}
		if _, _, err := mime.ParseMediaType(ct); err != nil {
			return nil, "invalid_attachment", "Attachment content_type must be a valid MIME type."
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(a.Content))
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
		out = append(out, store.Attachment{Filename: fn, ContentType: ct, Content: data})
	}
	return out, "", ""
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
	sort.Strings(cp.To)
	sort.Strings(cp.CC)
	sort.Strings(cp.BCC)
	b, _ := json.Marshal(cp) // encoding/json orders map keys
	return b
}

func emailSummary(e store.Email) gin.H {
	to := []string{}
	for _, r := range e.Recipients {
		if r.Kind == "to" {
			to = append(to, r.Address)
		}
	}
	return gin.H{
		"id": e.ID, "status": e.Status, "from": e.Sender, "to": to, "subject": e.Subject,
		"tags": e.Tags, "created_at": e.CreatedAt, "last_event_at": e.LastEventAt,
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
	vars := e.Variables
	if vars == nil {
		vars = map[string]string{}
	}
	out["variables"] = vars
	atts := []gin.H{}
	for _, a := range e.Attachments {
		atts = append(atts, gin.H{"filename": a.Filename, "content_type": a.ContentType, "size_bytes": a.SizeBytes})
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

func normalizeSendRequest(req *sendEmailRequest) (string, string) {
	hasTemplate := req.TemplateID != ""
	if hasTemplate {
		if (req.HTML != nil && *req.HTML != "") || (req.Text != nil && *req.Text != "") {
			return "invalid_request", "template_id provides html and text; omit them."
		}
		if req.TemplateVersion < 0 {
			return "invalid_request", "template_version must be a positive version number."
		}
	} else if len(req.Variables) > 0 || req.TemplateVersion != 0 {
		return "invalid_request", "variables and template_version require template_id."
	}
	if msg := validateVariables(req.Variables); msg != "" {
		return "invalid_variables", msg
	}
	req.From = strings.TrimSpace(req.From)
	subjectOK := strings.TrimSpace(req.Subject) != "" || hasTemplate
	if req.From == "" || len(req.To) == 0 || len(req.To) > 50 || len(req.CC) > 50 || len(req.BCC) > 50 || !subjectOK || len(req.Subject) > 998 {
		msg := "from, subject and one to fifty recipients are required."
		if hasTemplate {
			msg = "from and one to fifty recipients are required."
		}
		return "invalid_request", msg
	}
	if strings.ContainsAny(req.Subject, "\r\n") {
		return "invalid_subject", "subject must not contain newlines."
	}
	if _, err := mail.ParseAddress(req.From); err != nil {
		return "invalid_sender", "from must be a valid RFC 5322 address."
	}
	if req.ReplyTo != nil && *req.ReplyTo != "" {
		if _, err := mail.ParseAddress(*req.ReplyTo); err != nil {
			return "invalid_reply_to", "reply_to must be a valid RFC 5322 address."
		}
	}
	for name, value := range req.Headers {
		if !provider.ValidCustomHeader(name, value) {
			return "invalid_header", "Custom headers must be valid RFC 5322 fields and must not replace herald-controlled headers."
		}
	}
	if !hasTemplate && (req.HTML == nil || *req.HTML == "") && (req.Text == nil || *req.Text == "") {
		return "invalid_request", "Send html, text, or both."
	}
	var err error
	if req.To, err = parseAddressList(req.To); err != nil {
		return "invalid_recipient", err.Error()
	}
	if req.CC, err = parseAddressList(req.CC); err != nil {
		return "invalid_recipient", err.Error()
	}
	if req.BCC, err = parseAddressList(req.BCC); err != nil {
		return "invalid_recipient", err.Error()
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
	if _, code, msg := decodeAttachments(req.Attachments); code != "" {
		return code, msg
	}
	return "", ""
}

func (h *handlers) sendEmail(c *gin.Context) {
	var req sendEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON for an email.")
		return
	}
	h.queueEmail(c, &req)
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
	return store.EventActor{APIKeyID: sendingKeyID(c), UserID: actorUserID(c)}
}

// queueEmail is the one send path: POST /v1/emails and template test-sends
// both land here. With TemplateID set, the template supplies the subject
// (unless the request overrides it) and the bodies, rendered with Variables;
// the hash and the idempotency pre-check run on the client's fields before
// rendering, so a replay never depends on the template still existing.
func (h *handlers) queueEmail(c *gin.Context, req *sendEmailRequest) {
	projectID := keyOf(c).ProjectID
	hasTemplate := req.TemplateID != ""
	if code, message := normalizeSendRequest(req); code != "" {
		fail(c, http.StatusBadRequest, code, message)
		return
	}
	hash := sha256.Sum256(canonicalBody(*req))
	key := c.GetHeader("Idempotency-Key")
	if len(key) > 255 {
		fail(c, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.")
		return
	}
	if key != "" {
		e, duplicate, err := h.store.FindIdempotentEmail(c.Request.Context(), projectID, key, hash[:])
		if errors.Is(err, store.ErrIdempotencyConflict) {
			fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
			return
		}
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "check idempotency key", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the idempotency key. Try again shortly.")
			return
		}
		if duplicate {
			c.JSON(http.StatusOK, gin.H{"id": e.ID, "status": e.Status})
			return
		}
	}
	var templateIDPtr *string
	var templateVersionPtr *int
	if hasTemplate {
		src, ok := h.templateSource(c, projectID, req.TemplateID, req.TemplateVersion)
		if !ok {
			return
		}
		subjectSrc := src.Subject
		if strings.TrimSpace(req.Subject) != "" {
			subjectSrc = req.Subject
		}
		rendered, err := render.Render(render.Input{Subject: subjectSrc, HTML: src.HTML, Text: src.Text}, req.Variables)
		if h.failRender(c, err) {
			return
		}
		// A variable value can smuggle newlines into the subject line.
		if strings.ContainsAny(rendered.Subject, "\r\n") || len(rendered.Subject) > 998 {
			fail(c, http.StatusBadRequest, "invalid_subject", "The rendered subject must be one line of at most 998 characters.")
			return
		}
		req.Subject, req.HTML, req.Text = rendered.Subject, rendered.HTML, rendered.Text
		version := src.Version
		templateIDPtr, templateVersionPtr = &req.TemplateID, &version
	}
	attachments, _, _ := decodeAttachments(req.Attachments)
	all := append(append(append([]string{}, req.To...), req.CC...), req.BCC...)
	hits, err := h.store.SuppressedAddresses(c.Request.Context(), projectID, all)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "check suppressions", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check suppressions. Try again shortly.")
		return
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
	e, duplicate, err := h.store.CreateEmail(c.Request.Context(), store.CreateEmailInput{
		ProjectID: projectID, Sender: req.From, Subject: req.Subject, HTML: req.HTML, Text: req.Text,
		ReplyTo: req.ReplyTo, Headers: req.Headers, Tags: req.Tags, To: req.To, CC: req.CC, BCC: req.BCC,
		ScheduledAt: req.ScheduledAt, Attachments: attachments, IdempotencyKey: key, BodyHash: hash[:], Dropped: dropped,
		TemplateID: templateIDPtr, TemplateVersion: templateVersionPtr, Variables: req.Variables, APIKeyID: sendingKeyID(c), ActorUserID: actorUserID(c),
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "create email", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the email. Try again shortly.")
		return
	}
	status := http.StatusAccepted
	if duplicate {
		status = http.StatusOK
	}
	c.JSON(status, gin.H{"id": e.ID, "status": e.Status})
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

type batchEmailRequest struct {
	sendEmailRequest
	IdempotencyKey string `json:"idempotency_key"`
}

type batchSendRequest struct {
	Emails []batchEmailRequest `json:"emails"`
}

func batchError(code, message string) gin.H {
	return gin.H{"error": gin.H{"code": code, "message": message}}
}

// sendEmailsBatch queues up to 100 independent emails in one transaction.
// Each item follows single-send rules (validation, per-item idempotency,
// suppression before handoff); a rejected item reports its single-send
// error code in its result slot and never blocks its neighbours.
func (h *handlers) sendEmailsBatch(c *gin.Context) {
	var req batchSendRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON for an email batch.")
		return
	}
	if len(req.Emails) == 0 || len(req.Emails) > maxBatchEmails {
		fail(c, http.StatusBadRequest, "invalid_request", "A batch must contain between 1 and 100 emails.")
		return
	}
	projectID := keyOf(c).ProjectID
	results := make([]gin.H, len(req.Emails))
	var inputs []store.CreateEmailInput
	var pending []int
	for i := range req.Emails {
		item := &req.Emails[i]
		if code, message := normalizeSendRequest(&item.sendEmailRequest); code != "" {
			results[i] = batchError(code, message)
			continue
		}
		if item.TemplateID != "" {
			results[i] = batchError("invalid_request", "template_id is not supported in batch sends; use POST /v1/emails.")
			continue
		}
		if len(item.IdempotencyKey) > 255 {
			results[i] = batchError("invalid_idempotency_key", "idempotency_key may be at most 255 characters.")
			continue
		}
		hash := sha256.Sum256(canonicalBody(item.sendEmailRequest))
		if item.IdempotencyKey != "" {
			e, duplicate, err := h.store.FindIdempotentEmail(c.Request.Context(), projectID, item.IdempotencyKey, hash[:])
			if errors.Is(err, store.ErrIdempotencyConflict) {
				results[i] = batchError("idempotency_conflict", "That idempotency_key was already used with a different payload.")
				continue
			}
			if err != nil {
				h.log.ErrorContext(c.Request.Context(), "check idempotency key", "error", err)
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the idempotency key. Try again shortly.")
				return
			}
			if duplicate {
				results[i] = gin.H{"id": e.ID, "status": e.Status}
				continue
			}
		}
		pending = append(pending, i)
		inputs = append(inputs, store.CreateEmailInput{
			ProjectID: projectID, Sender: item.From, Subject: item.Subject, HTML: item.HTML, Text: item.Text,
			ReplyTo: item.ReplyTo, Headers: item.Headers, Tags: item.Tags, To: item.To, CC: item.CC, BCC: item.BCC,
			ScheduledAt: item.ScheduledAt, Attachments: func() []store.Attachment { a, _, _ := decodeAttachments(item.Attachments); return a }(), IdempotencyKey: item.IdempotencyKey, BodyHash: hash[:], APIKeyID: sendingKeyID(c), ActorUserID: actorUserID(c),
		})
	}
	if len(inputs) > 0 {
		seen := map[string]bool{}
		var all []string
		for _, in := range inputs {
			for _, a := range append(append(append([]string{}, in.To...), in.CC...), in.BCC...) {
				if !seen[a] {
					seen[a] = true
					all = append(all, a)
				}
			}
		}
		hits, err := h.store.SuppressedAddresses(c.Request.Context(), projectID, all)
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "check suppressions", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check suppressions. Try again shortly.")
			return
		}
		for j := range inputs {
			item := &req.Emails[pending[j]]
			in := &inputs[j]
			dropped := map[string]store.Suppression{}
			for _, list := range [][]string{item.To, item.CC, item.BCC} {
				for _, a := range list {
					if sup, blocked := hits[a]; blocked {
						dropped[a] = sup
					}
				}
			}
			in.To, in.CC, in.BCC = dropSuppressed(in.To, hits), dropSuppressed(in.CC, hits), dropSuppressed(in.BCC, hits)
			in.Dropped = dropped
		}
	}
	created, err := h.store.CreateEmailsBatch(c.Request.Context(), inputs)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "create email batch", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the emails. Try again shortly.")
		return
	}
	for j, cr := range created {
		i := pending[j]
		if cr.Err != nil {
			results[i] = batchError("idempotency_conflict", "That idempotency_key was already used with a different payload.")
			continue
		}
		results[i] = gin.H{"id": cr.Email.ID, "status": cr.Email.Status}
	}
	c.JSON(http.StatusAccepted, gin.H{"data": results})
}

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

func validListDomain(raw string) (string, bool) {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" || len(d) > 253 || !strings.Contains(d, ".") {
		return "", false
	}
	for _, label := range strings.Split(d, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", false
			}
		}
	}
	return d, true
}

func emailListFilter(c *gin.Context) (store.EmailFilter, bool) {
	filter := store.EmailFilter{
		Status: c.Query("status"), Q: c.Query("q"), Cursor: c.Query("cursor"), Limit: pageLimit(c),
	}
	if raw, present := c.GetQuery("tag"); present {
		key, value, ok := strings.Cut(raw, "=")
		if !ok || key == "" || value == "" {
			fail(c, http.StatusBadRequest, "invalid_filter", "tag must be an exact key=value pair.")
			return filter, false
		}
		filter.TagKey, filter.TagValue = key, value
	}
	if raw, present := c.GetQuery("from"); present {
		addresses, err := parseAddressList([]string{raw})
		if err != nil || len(addresses) != 1 {
			fail(c, http.StatusBadRequest, "invalid_filter", "from must be one valid email address.")
			return filter, false
		}
		filter.From = addresses[0]
	}
	if raw, present := c.GetQuery("domain"); present {
		domain, ok := validListDomain(raw)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_filter", "domain must be a valid domain name.")
			return filter, false
		}
		filter.Domain = domain
	}
	if raw, present := c.GetQuery("to"); present {
		addresses, err := parseAddressList([]string{raw})
		if err != nil || len(addresses) != 1 {
			fail(c, http.StatusBadRequest, "invalid_filter", "to must be one valid email address.")
			return filter, false
		}
		filter.To = addresses[0]
	}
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
	data := []gin.H{}
	for _, e := range emails {
		data = append(data, emailSummary(e))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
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

func (h *handlers) registerEmailRoutes(v1 *gin.RouterGroup) {
	v1.POST("/emails", need(apikey.Send), h.sendEmail)
	v1.GET("/emails", need(apikey.Read), h.listEmails)
	v1.GET("/emails/:id", need(apikey.Read), h.getEmail)
	v1.POST("/emails/:id/cancel", need(apikey.Send), h.cancelEmail)
	v1.POST("/emails/batch", need(apikey.Send), h.sendEmailsBatch)
}
