package api

import (
	"context"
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
	out["bounce"] = nil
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
	req.From = strings.TrimSpace(req.From)
	if req.From == "" || len(req.To) == 0 || len(req.To) > 50 || len(req.CC) > 50 || len(req.BCC) > 50 || strings.TrimSpace(req.Subject) == "" || len(req.Subject) > 998 {
		return badRequest("invalid_request", "from, subject and one to fifty recipients are required.")
	}
	if strings.ContainsAny(req.Subject, "\r\n") {
		return badRequest("invalid_subject", "subject must not contain newlines.")
	}
	if _, err := mail.ParseAddress(req.From); err != nil {
		return badRequest("invalid_sender", "from must be a valid RFC 5322 address.")
	}
	if req.ReplyTo != nil && *req.ReplyTo != "" {
		if _, err := mail.ParseAddress(*req.ReplyTo); err != nil {
			return badRequest("invalid_reply_to", "reply_to must be a valid RFC 5322 address.")
		}
	}
	for name, value := range req.Headers {
		if !provider.ValidCustomHeader(name, value) {
			return badRequest("invalid_header", "Custom headers must be valid RFC 5322 fields and must not replace herald-controlled headers.")
		}
	}
	if (req.HTML == nil || *req.HTML == "") && (req.Text == nil || *req.Text == "") {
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
	return nil
}

// queueEmail validates, dedupes and suppresses-filter req, then creates the
// outbound row. It is the single send path for /v1/emails and /resend/emails.
func (h *handlers) queueEmail(ctx context.Context, projectID string, req sendEmailRequest, idemKey string) (store.Email, bool, *requestError) {
	if rerr := normalizeEmailRequest(&req); rerr != nil {
		return store.Email{}, false, rerr
	}
	if len(idemKey) > 255 {
		return store.Email{}, false, badRequest("invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.")
	}
	hash := sha256.Sum256(canonicalBody(req))
	if idemKey != "" {
		e, duplicate, err := h.store.FindIdempotentEmail(ctx, projectID, idemKey, hash[:])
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
	all := append(append(append([]string{}, req.To...), req.CC...), req.BCC...)
	hits, err := h.store.SuppressedAddresses(ctx, projectID, all)
	if err != nil {
		h.log.ErrorContext(ctx, "check suppressions", "error", err)
		return store.Email{}, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check suppressions. Try again shortly."}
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
	e, duplicate, err := h.store.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: req.From, Subject: req.Subject, HTML: req.HTML, Text: req.Text,
		ReplyTo: req.ReplyTo, Headers: req.Headers, Tags: req.Tags, To: req.To, CC: req.CC, BCC: req.BCC,
		ScheduledAt: req.ScheduledAt, IdempotencyKey: idemKey, BodyHash: hash[:], Dropped: dropped,
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		return store.Email{}, false, &requestError{status: http.StatusConflict, code: "idempotency_conflict", msg: "That Idempotency-Key was already used with a different payload."}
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
	e, duplicate, rerr := h.queueEmail(c.Request.Context(), keyOf(c).ProjectID, req, c.GetHeader("Idempotency-Key"))
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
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
