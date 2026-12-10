package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	out["bounce"] = nil
	return out
}

func (h *handlers) sendEmail(c *gin.Context) {
	var req sendEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON for an email.")
		return
	}
	h.queueEmail(c, &req)
}

// queueEmail is the one send path: POST /v1/emails and template test-sends
// both land here. With TemplateID set, the template supplies the subject
// (unless the request overrides it) and the bodies, rendered with Variables;
// the hash and the idempotency pre-check run on the client's fields before
// rendering, so a replay never depends on the template still existing.
func (h *handlers) queueEmail(c *gin.Context, req *sendEmailRequest) {
	projectID := keyOf(c).ProjectID
	hasTemplate := req.TemplateID != ""
	if hasTemplate {
		if (req.HTML != nil && *req.HTML != "") || (req.Text != nil && *req.Text != "") {
			fail(c, http.StatusBadRequest, "invalid_request", "template_id provides html and text; omit them.")
			return
		}
		if req.TemplateVersion < 0 {
			fail(c, http.StatusBadRequest, "invalid_request", "template_version must be a positive version number.")
			return
		}
	} else if len(req.Variables) > 0 || req.TemplateVersion != 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "variables and template_version require template_id.")
		return
	}
	if msg := validateVariables(req.Variables); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_variables", msg)
		return
	}
	req.From = strings.TrimSpace(req.From)
	subjectOK := strings.TrimSpace(req.Subject) != "" || hasTemplate
	if req.From == "" || len(req.To) == 0 || len(req.To) > 50 || len(req.CC) > 50 || len(req.BCC) > 50 || !subjectOK || len(req.Subject) > 998 {
		msg := "from, subject and one to fifty recipients are required."
		if hasTemplate {
			msg = "from and one to fifty recipients are required."
		}
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if strings.ContainsAny(req.Subject, "\r\n") {
		fail(c, http.StatusBadRequest, "invalid_subject", "subject must not contain newlines.")
		return
	}
	if _, err := mail.ParseAddress(req.From); err != nil {
		fail(c, http.StatusBadRequest, "invalid_sender", "from must be a valid RFC 5322 address.")
		return
	}
	if req.ReplyTo != nil && *req.ReplyTo != "" {
		if _, err := mail.ParseAddress(*req.ReplyTo); err != nil {
			fail(c, http.StatusBadRequest, "invalid_reply_to", "reply_to must be a valid RFC 5322 address.")
			return
		}
	}
	for name, value := range req.Headers {
		if !provider.ValidCustomHeader(name, value) {
			fail(c, http.StatusBadRequest, "invalid_header", "Custom headers must be valid RFC 5322 fields and must not replace herald-controlled headers.")
			return
		}
	}
	if !hasTemplate && (req.HTML == nil || *req.HTML == "") && (req.Text == nil || *req.Text == "") {
		fail(c, http.StatusBadRequest, "invalid_request", "Send html, text, or both.")
		return
	}
	var err error
	if req.To, err = parseAddressList(req.To); err != nil {
		fail(c, http.StatusBadRequest, "invalid_recipient", err.Error())
		return
	}
	if req.CC, err = parseAddressList(req.CC); err != nil {
		fail(c, http.StatusBadRequest, "invalid_recipient", err.Error())
		return
	}
	if req.BCC, err = parseAddressList(req.BCC); err != nil {
		fail(c, http.StatusBadRequest, "invalid_recipient", err.Error())
		return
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
		ScheduledAt: req.ScheduledAt, IdempotencyKey: key, BodyHash: hash[:], Dropped: dropped,
		TemplateID: templateIDPtr, TemplateVersion: templateVersionPtr, Variables: req.Variables,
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

func (h *handlers) registerEmailRoutes(v1 *gin.RouterGroup) {
	v1.POST("/emails", need(apikey.Send), h.sendEmail)
	v1.GET("/emails", need(apikey.Read), h.listEmails)
	v1.GET("/emails/:id", need(apikey.Read), h.getEmail)
}
