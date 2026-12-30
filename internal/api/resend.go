package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/domainname"
	"github.com/Dvorinka/herald/internal/messageid"
	"github.com/Dvorinka/herald/internal/store"
)

// The /resend/* surface speaks Resend's public API shapes so an existing
// Resend integration migrates by changing only the base URL and key. It is
// a translation layer over the same store paths /v1 uses — never a second
// implementation. Errors use Resend's {statusCode, name, message} envelope;
// name carries herald's stable error code.

func resendFail(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"statusCode": status, "name": code, "message": message})
}

// resendRecipients accepts Resend's string|string[] address fields.
type resendRecipients []string

func (r *resendRecipients) UnmarshalJSON(b []byte) error {
	var single string
	if err := json.Unmarshal(b, &single); err == nil {
		*r = []string{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*r = many
	return nil
}

type resendTag struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

var (
	resendTagName  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	resendTagValue = regexp.MustCompile(`^[A-Za-z0-9_-]{0,256}$`)
	resendRegion   = map[string]bool{"us-east-1": true, "eu-west-1": true, "sa-east-1": true, "ap-northeast-1": true}
)

// resendAttachment is Resend's attachment shape: exactly one of content
// (base64) or path (a URL to fetch once), mapped onto herald's send
// attachment content/url pair in toHerald.
type resendAttachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Content     string `json:"content"`
	Path        string `json:"path"`
}

type resendSendEmailRequest struct {
	From        string             `json:"from"`
	To          resendRecipients   `json:"to"`
	Subject     string             `json:"subject"`
	BCC         resendRecipients   `json:"bcc"`
	CC          resendRecipients   `json:"cc"`
	ReplyTo     resendRecipients   `json:"reply_to"`
	HTML        *string            `json:"html"`
	Text        *string            `json:"text"`
	Template    *resendTemplate    `json:"template"`
	Headers     map[string]string  `json:"headers"`
	ScheduledAt *time.Time         `json:"scheduled_at"`
	Attachments []resendAttachment `json:"attachments"`
	Tags        []resendTag        `json:"tags"`
	TopicID     *string            `json:"topic_id"`
}

// resendTemplate is Resend's template input: {id, variables}. Resend also
// accepts an alias in place of id; herald templates have no alias, so an
// alias-only input is rejected rather than silently ignored.
type resendTemplate struct {
	ID        string                     `json:"id"`
	Alias     string                     `json:"alias"`
	Variables map[string]json.RawMessage `json:"variables"`
}

func unsupportedOption(msg string) *requestError {
	return &requestError{status: http.StatusUnprocessableEntity, code: "unsupported_option", msg: msg}
}

// unsupported lists the Resend fields herald cannot honor in v0.2. They are
// rejected, never silently dropped.
func (r resendSendEmailRequest) unsupported() *requestError {
	if r.Template != nil && strings.TrimSpace(r.Template.Alias) != "" && strings.TrimSpace(r.Template.ID) == "" {
		return unsupportedOption("template alias is not supported; send the template id.")
	}
	return nil
}

// toHerald converts the Resend request into the canonical sendEmailRequest
// the shared queue path validates and hashes.
func (r resendSendEmailRequest) toHerald() (sendEmailRequest, *requestError) {
	if rerr := r.unsupported(); rerr != nil {
		return sendEmailRequest{}, rerr
	}
	tags := map[string]string{}
	for _, t := range r.Tags {
		if !resendTagName.MatchString(t.Name) || !resendTagValue.MatchString(t.Value) {
			return sendEmailRequest{}, badRequest("invalid_request", "tag names must match [A-Za-z0-9_-]{1,256} and values [A-Za-z0-9_-]{0,256}.")
		}
		tags[t.Name] = t.Value
	}
	// Resend accepts a reply_to list; herald stores the RFC 5322 header
	// value, so the addresses join with ", " (validated as a list by the
	// shared send path) and split again on the Resend read below.
	var replyTo *string
	var replyAddrs []string
	for _, a := range r.ReplyTo {
		if a = strings.TrimSpace(a); a != "" {
			replyAddrs = append(replyAddrs, a)
		}
	}
	if len(replyAddrs) > 0 {
		joined := strings.Join(replyAddrs, ", ")
		replyTo = &joined
	}
	attachments := make([]sendAttachment, 0, len(r.Attachments))
	for _, a := range r.Attachments {
		if (strings.TrimSpace(a.Content) == "") == (strings.TrimSpace(a.Path) == "") {
			return sendEmailRequest{}, badRequest("invalid_attachment", "Each attachment must send exactly one of content or path.")
		}
		attachments = append(attachments, sendAttachment{
			Filename: a.Filename, ContentType: a.ContentType,
			Content: a.Content, URL: a.Path,
		})
	}
	// Resend allows a caller-supplied Message-ID in the custom headers map.
	// Herald owns the standalone message_id column (unique per project), so
	// pull the field out of headers, validate it as a canonical RFC 5322
	// Message-ID, and hand it to the shared send path as req.MessageID.
	// Matching is case-insensitive; two different casings are ambiguous and
	// rejected rather than silently picking one.
	headers := make(map[string]string, len(r.Headers))
	messageID := ""
	messageIDSeen := false
	for name, value := range r.Headers {
		if strings.EqualFold(name, "Message-ID") {
			if messageIDSeen {
				return sendEmailRequest{}, badRequest("invalid_header", "headers may include at most one Message-ID field.")
			}
			messageIDSeen = true
			messageID = value
			continue
		}
		headers[name] = value
	}
	if messageIDSeen && !messageid.Valid(messageID) {
		return sendEmailRequest{}, badRequest("invalid_message_id", "The Message-ID header must be a valid RFC 5322 Message-ID in angle brackets, for example <id@example.com>.")
	}
	topicID := ""
	if r.TopicID != nil {
		topicID = *r.TopicID
	}
	out := sendEmailRequest{
		From: r.From, To: []string(r.To), Subject: r.Subject,
		CC: []string(r.CC), BCC: []string(r.BCC),
		HTML: r.HTML, Text: r.Text, ReplyTo: replyTo,
		MessageID: messageID, Headers: headers, Tags: tags, ScheduledAt: r.ScheduledAt,
		Attachments: attachments, TopicID: topicID,
	}
	if r.Template != nil {
		id := strings.TrimSpace(r.Template.ID)
		if id == "" {
			return sendEmailRequest{}, badRequest("invalid_request", "template id is required; send the template id.")
		}
		vars := make(map[string]string, len(r.Template.Variables))
		for name, raw := range r.Template.Variables {
			var s string
			if err := json.Unmarshal(raw, &s); err == nil {
				vars[name] = s
				continue
			}
			// Numbers and booleans render as their JSON literal; nested
			// values and null have no herald variable form.
			lit := strings.TrimSpace(string(raw))
			if lit == "null" || strings.HasPrefix(lit, "{") || strings.HasPrefix(lit, "[") {
				return sendEmailRequest{}, badRequest("invalid_variables", "template variables must be strings, numbers or booleans.")
			}
			var n json.Number
			dec := json.NewDecoder(strings.NewReader(lit))
			dec.UseNumber()
			if err := dec.Decode(&n); err != nil && lit != "true" && lit != "false" {
				return sendEmailRequest{}, badRequest("invalid_variables", "template variables must be strings, numbers or booleans.")
			}
			vars[name] = lit
		}
		out.TemplateID = id
		out.Variables = vars
	}
	return out, nil
}

// batchIdemKey derives a per-position idempotency key from the batch's
// Idempotency-Key. Position 0 uses the raw key so /resend/emails/batch and
// single sends (/v1/emails, /resend/emails, /v1/emails/batch items) share
// one idempotency namespace; later positions get a deterministic suffix so
// a retried batch still dedupes message-by-message.
func batchIdemKey(key string, i int) string {
	if i == 0 {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("batch:%x:%d", sum, i)
}

func (h *handlers) resendSendEmail(c *gin.Context) {
	var req resendSendEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON for an email.")
		return
	}
	in, rerr := req.toHerald()
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	e, _, rerr := h.queueEmail(c.Request.Context(), keyOf(c).ProjectID, keyOf(c).Mode, in, c.GetHeader("Idempotency-Key"), actorOf(c))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": e.ID})
}

func (h *handlers) resendSendBatch(c *gin.Context) {
	var raw []json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON array of emails.")
		return
	}
	if len(raw) == 0 || len(raw) > 100 {
		resendFail(c, http.StatusBadRequest, "invalid_request", "A batch takes between 1 and 100 messages.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	items := make([]sendEmailRequest, len(raw))
	for i, msg := range raw {
		var req resendSendEmailRequest
		if err := json.Unmarshal(msg, &req); err != nil {
			resendFail(c, http.StatusBadRequest, "invalid_json", fmt.Sprintf("Message %d is not valid JSON.", i+1))
			return
		}
		in, rerr := req.toHerald()
		if rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		// Validate every message before queueing any, so a bad item rejects
		// the whole batch instead of leaving a partial send behind.
		if rerr := normalizeEmailRequest(&in); rerr != nil {
			resendFail(c, rerr.status, rerr.code, fmt.Sprintf("Message %d: %s", i+1, rerr.msg))
			return
		}
		items[i] = in
	}
	idemKey := c.GetHeader("Idempotency-Key")
	data := make([]gin.H, 0, len(items))
	for i, in := range items {
		key := ""
		if idemKey != "" {
			key = batchIdemKey(idemKey, i)
		}
		e, _, rerr := h.queueEmail(ctx, projectID, keyOf(c).Mode, in, key, actorOf(c))
		if rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		data = append(data, gin.H{"id": e.ID})
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func resendLastEvent(status string) string {
	switch status {
	case "scheduled":
		return "scheduled"
	case "delayed":
		return "delivery_delayed"
	case "sent":
		return "sent"
	case "delivered":
		return "delivered"
	case "bounced":
		return "bounced"
	case "complained":
		return "complained"
	case "failed":
		return "failed"
	case "suppressed":
		return "suppressed"
	case "canceled":
		return "canceled"
	default: // queued, sending, anything new
		return "queued"
	}
}

func resendRecipientsOf(e store.Email, kind string) []string {
	out := []string{}
	for _, r := range e.Recipients {
		if r.Kind == kind {
			out = append(out, r.Address)
		}
	}
	return out
}

func resendTags(tags map[string]string) []gin.H {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]gin.H, 0, len(keys))
	for _, k := range keys {
		out = append(out, gin.H{"name": k, "value": tags[k]})
	}
	return out
}

func resendEmailItem(e store.Email) gin.H {
	var messageID any
	if e.MessageID != "" {
		messageID = e.MessageID
	}
	return gin.H{
		"id": e.ID, "message_id": messageID, "to": resendRecipientsOf(e, "to"),
		"from": e.Sender, "created_at": e.CreatedAt, "subject": e.Subject,
		"bcc": resendRecipientsOf(e, "bcc"), "cc": resendRecipientsOf(e, "cc"),
		"reply_to":     nil,
		"last_event":   resendLastEvent(e.Status),
		"scheduled_at": e.ScheduledAt,
	}
}

func resendEmailJSON(e store.Email) gin.H {
	out := resendEmailItem(e)
	out["object"] = "email"
	out["html"] = e.HTML
	out["text"] = e.Text
	if e.ReplyTo != nil && *e.ReplyTo != "" {
		if addrs, err := mail.ParseAddressList(*e.ReplyTo); err == nil {
			list := make([]string, len(addrs))
			for i, a := range addrs {
				list[i] = a.Address
			}
			out["reply_to"] = list
		} else {
			out["reply_to"] = []string{*e.ReplyTo}
		}
	}
	out["tags"] = resendTags(e.Tags)
	atts := make([]gin.H, 0, len(e.Attachments))
	for _, a := range e.Attachments {
		atts = append(atts, gin.H{"filename": a.Filename, "content_type": a.ContentType, "size_bytes": a.SizeBytes})
	}
	out["attachments"] = atts
	return out
}

func (h *handlers) resendListEmails(c *gin.Context) {
	if c.Query("before") != "" && c.Query("after") != "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", "Pass either after or before, not both.")
		return
	}
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			resendFail(c, http.StatusBadRequest, "invalid_request", "limit must be an integer between 1 and 100.")
			return
		}
		limit = n
	}
	emails, next, err := h.store.ListEmails(c.Request.Context(), keyOf(c).ProjectID, store.EmailFilter{
		Cursor: c.Query("after"), BeforeCursor: c.Query("before"), Limit: limit,
	})
	if errors.Is(err, store.ErrInvalidCursor) {
		resendFail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend list emails", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list emails. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, e := range emails {
		data = append(data, resendEmailItem(e))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": next != "", "data": data})
}

type resendUpdateEmailRequest struct {
	ScheduledAt *string `json:"scheduled_at"`
}

// resendUpdateEmail moves a still-scheduled email to a new time through the
// same store path the outbox claims from, answering in Resend's envelope.
func (h *handlers) resendUpdateEmail(c *gin.Context) {
	var req resendUpdateEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid email JSON.")
		return
	}
	raw := ""
	if req.ScheduledAt != nil {
		raw = strings.TrimSpace(*req.ScheduledAt)
	}
	if raw == "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", "scheduled_at is required.")
		return
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_request", "scheduled_at must be a future RFC 3339 timestamp.")
		return
	}
	if !at.After(time.Now()) {
		resendFail(c, http.StatusBadRequest, "invalid_request", "scheduled_at must be a future RFC 3339 timestamp.")
		return
	}
	emailID := c.Param("email_id")
	e, err := h.store.RescheduleEmail(c.Request.Context(), keyOf(c).ProjectID, emailID, at, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no email with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrNotCancellable) {
		resendFail(c, http.StatusConflict, "email_not_scheduled", "Only a scheduled email can be rescheduled.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend update email", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not reschedule the email. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "email", "id": e.ID})
}

func (h *handlers) resendGetEmail(c *gin.Context) {
	e, err := h.store.GetEmail(c.Request.Context(), keyOf(c).ProjectID, c.Param("email_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no email with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend get email", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the email. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, resendEmailJSON(e))
}

func resendDomainStatus(d store.Domain) string {
	switch d.Status {
	case "verified":
		return "verified"
	case "failing":
		return "failed"
	default:
		if d.CheckedAt == nil {
			return "not_started"
		}
		return "pending"
	}
}

var resendRecordKind = map[string]string{
	"SPF sender policy": "SPF",
	"DKIM key 1":        "DKIM",
	"DMARC policy":      "DMARC",
}

func resendRecordStatus(r gin.H) string {
	if state, ok := r["state"].(string); ok {
		switch state {
		case "found":
			return "verified"
		case "mismatch":
			return "failed"
		case "missing", "error":
			// error = herald could not look the record up; not yet
			// verified, but not known-wrong either.
			return "pending"
		}
	}
	return "not_started"
}

func resendDomainRecord(r gin.H) gin.H {
	out := gin.H{
		"record": resendRecordKind[r["purpose"].(string)],
		"name":   r["host"], "type": r["type"], "ttl": "Auto",
		"status": resendRecordStatus(r), "value": r["value"],
	}
	if p, ok := r["priority"]; ok {
		out["priority"] = p
	}
	return out
}

func resendCapabilities(d store.Domain) gin.H {
	sending, receiving := "disabled", "disabled"
	if d.Sending {
		sending = "enabled"
	}
	if d.Receiving {
		receiving = "enabled"
	}
	return gin.H{"sending": sending, "receiving": receiving}
}

// resendDomainSwitches resolves Resend's capabilities onto herald's stored
// sending/receiving switches. Omitted fields default to enabled, matching
// herald's domain defaults and Resend's own defaults.
func resendDomainSwitches(caps *resendCaps) (sending, receiving bool, rerr *requestError) {
	sending, receiving = true, true
	if caps == nil {
		return sending, receiving, nil
	}
	if rerr := parseResendCapability(caps.Sending, "sending", &sending); rerr != nil {
		return false, false, rerr
	}
	if rerr := parseResendCapability(caps.Receiving, "receiving", &receiving); rerr != nil {
		return false, false, rerr
	}
	if !sending && !receiving {
		return false, false, &requestError{status: http.StatusBadRequest, code: "invalid_request", msg: "capabilities must enable sending or receiving."}
	}
	return sending, receiving, nil
}

func parseResendCapability(v *string, field string, dst *bool) *requestError {
	if v == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(*v)) {
	case "enabled":
		*dst = true
	case "disabled":
		*dst = false
	default:
		return &requestError{status: http.StatusBadRequest, code: "invalid_request", msg: "capabilities." + field + " must be enabled or disabled."}
	}
	return nil
}

// resendTracking reports the project's per-kind tracking switches on the
// matching Resend fields (projects.tracking_open / tracking_click, the same
// ones /v1/settings/tracking exposes).
func (h *handlers) resendTracking(c *gin.Context) (open, click, ok bool) {
	ts, err := h.store.TrackingSettings(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend domain tracking", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
		return false, false, false
	}
	return ts.Open, ts.Click, true
}

func resendDomainJSON(d store.Domain, records []gin.H, open, click bool) gin.H {
	out := gin.H{
		"object": "domain", "id": d.ID, "name": d.Name,
		"status": resendDomainStatus(d), "created_at": d.CreatedAt,
		"region": d.Region, "capabilities": resendCapabilities(d),
		"open_tracking": open, "click_tracking": click, "tracking_subdomain": nil,
	}
	if records != nil {
		rs := make([]gin.H, 0, len(records))
		for _, r := range records {
			rs = append(rs, resendDomainRecord(r))
		}
		out["records"] = rs
	}
	return out
}

func resendDomainListItem(d store.Domain, open, click bool) gin.H {
	return gin.H{
		"id": d.ID, "name": d.Name, "status": resendDomainStatus(d),
		"created_at": d.CreatedAt, "region": d.Region,
		"open_tracking": open, "click_tracking": click,
		"capabilities": resendCapabilities(d),
	}
}

func (h *handlers) resendListDomains(c *gin.Context) {
	ds, err := h.store.ListDomains(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend list domains", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list domains. Try again shortly.")
		return
	}
	open, click, ok := h.resendTracking(c)
	if !ok {
		return
	}
	data := []gin.H{}
	for _, d := range ds {
		data = append(data, resendDomainListItem(d, open, click))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": false, "data": data})
}

type resendCreateDomainRequest struct {
	Name              string      `json:"name"`
	Region            *string     `json:"region"`
	CustomReturnPath  *string     `json:"custom_return_path"`
	OpenTracking      *bool       `json:"open_tracking"`
	ClickTracking     *bool       `json:"click_tracking"`
	TLS               *string     `json:"tls"`
	Capabilities      *resendCaps `json:"capabilities"`
	TrackingSubdomain *string     `json:"tracking_subdomain"`
}

type resendCaps struct {
	Sending   *string `json:"sending"`
	Receiving *string `json:"receiving"`
}

func (r resendCreateDomainRequest) unsupported() *requestError {
	if r.CustomReturnPath != nil && *r.CustomReturnPath != "" {
		return unsupportedOption("custom_return_path is not supported; herald uses the provider default.")
	}
	if r.TLS != nil && *r.TLS == "enforced" {
		return unsupportedOption("tls enforced is not supported; herald uses opportunistic TLS.")
	}
	if r.TrackingSubdomain != nil && *r.TrackingSubdomain != "" {
		return unsupportedOption("tracking_subdomain is not supported; herald tracks on the sending domain itself, with no separate tracking subdomain.")
	}
	return nil
}

func (h *handlers) resendCreateDomain(c *gin.Context) {
	var req resendCreateDomainRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid domain JSON.")
		return
	}
	if rerr := req.unsupported(); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	name, ok := domainname.Normalize(req.Name)
	if !ok {
		resendFail(c, http.StatusBadRequest, "invalid_domain", "name must be a valid DNS domain such as example.com.")
		return
	}
	var region *string
	if req.Region != nil {
		trimmed := strings.ToLower(strings.TrimSpace(*req.Region))
		if !resendRegion[trimmed] {
			resendFail(c, http.StatusBadRequest, "invalid_request", "region must be one of us-east-1, eu-west-1, sa-east-1, ap-northeast-1.")
			return
		}
		region = &trimmed
	}
	sending, receiving, cerr := resendDomainSwitches(req.Capabilities)
	if cerr != nil {
		resendFail(c, cerr.status, cerr.code, cerr.msg)
		return
	}
	d, rerr := h.insertDomain(c.Request.Context(), keyOf(c).ProjectID, name, h.outboundProvider, nil, region, actorOf(c))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	if d.Sending != sending || d.Receiving != receiving {
		updated, err := h.store.UpdateDomainSwitches(c.Request.Context(), keyOf(c).ProjectID, d.ID, sending, receiving, actorOf(c))
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "resend create domain switches", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the domain capabilities. Try again shortly.")
			return
		}
		d = updated
	}
	// Explicit tracking flags set the project's own open/click switches;
	// omitted fields keep their stored values.
	open, click, ok := h.resendTracking(c)
	if !ok {
		return
	}
	if req.OpenTracking != nil || req.ClickTracking != nil {
		cur, err := h.store.TrackingSettings(c.Request.Context(), keyOf(c).ProjectID)
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "resend read tracking", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
			return
		}
		flags := store.TrackingFlags{Open: cur.Open, Click: cur.Click, Plaintext: cur.Plaintext, Metadata: cur.Metadata}
		if req.OpenTracking != nil {
			flags.Open = *req.OpenTracking
		}
		if req.ClickTracking != nil {
			flags.Click = *req.ClickTracking
		}
		if err := h.store.SetTrackingFlags(c.Request.Context(), keyOf(c).ProjectID, flags, actorOf(c)); err != nil {
			h.log.ErrorContext(c.Request.Context(), "resend create domain tracking", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the tracking setting. Try again shortly.")
			return
		}
		open, click = flags.Open, flags.Click
		if !flags.Open && !flags.Click {
			open, click = false, false
		}
	}
	records := dnsRecords(d, h.outboundProvider)
	c.JSON(http.StatusCreated, resendDomainJSON(d, records, open, click))
}

func (h *handlers) resendGetDomain(c *gin.Context) {
	d, records, _, _, rerr := h.domainWithRecords(c.Request.Context(), keyOf(c).ProjectID, c.Param("domain_id"))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	open, click, ok := h.resendTracking(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, resendDomainJSON(d, records, open, click))
}

type resendUpdateDomainRequest struct {
	OpenTracking      *bool       `json:"open_tracking"`
	ClickTracking     *bool       `json:"click_tracking"`
	TLS               *string     `json:"tls"`
	Capabilities      *resendCaps `json:"capabilities"`
	TrackingSubdomain *string     `json:"tracking_subdomain"`
	CustomReturnPath  *string     `json:"custom_return_path"`
}

func (r resendUpdateDomainRequest) unsupported() *requestError {
	if r.CustomReturnPath != nil && *r.CustomReturnPath != "" {
		return unsupportedOption("custom_return_path is not supported; herald uses the provider default.")
	}
	if r.TLS != nil {
		switch strings.ToLower(strings.TrimSpace(*r.TLS)) {
		case "opportunistic":
		case "enforced":
			return unsupportedOption("tls enforced is not supported; herald uses opportunistic TLS.")
		default:
			return &requestError{status: http.StatusBadRequest, code: "invalid_request", msg: "tls must be opportunistic or enforced."}
		}
	}
	if r.TrackingSubdomain != nil && *r.TrackingSubdomain != "" {
		return unsupportedOption("tracking_subdomain is not supported; herald tracks on the sending domain itself, with no separate tracking subdomain.")
	}
	return nil
}

// resendUpdateDomain maps Resend's partial domain update onto the stored
// sending/receiving switches and the project's single tracking switch.
func (h *handlers) resendUpdateDomain(c *gin.Context) {
	var req resendUpdateDomainRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid domain JSON.")
		return
	}
	if rerr := req.unsupported(); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	d, err := h.store.GetDomain(ctx, projectID, c.Param("domain_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "resend get domain for update", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the domain. Try again shortly.")
		return
	}
	if req.Capabilities != nil {
		sending, receiving := d.Sending, d.Receiving
		if rerr := parseResendCapability(req.Capabilities.Sending, "sending", &sending); rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		if rerr := parseResendCapability(req.Capabilities.Receiving, "receiving", &receiving); rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		if !sending && !receiving {
			resendFail(c, http.StatusBadRequest, "invalid_request", "capabilities must enable sending or receiving.")
			return
		}
		if sending != d.Sending || receiving != d.Receiving {
			updated, err := h.store.UpdateDomainSwitches(ctx, projectID, d.ID, sending, receiving, actorOf(c))
			if errors.Is(err, store.ErrNotFound) {
				resendFail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
				return
			}
			if err != nil {
				h.log.ErrorContext(ctx, "resend update domain capabilities", "error", err)
				resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the domain capabilities. Try again shortly.")
				return
			}
			d = updated
		}
	}
	if req.OpenTracking != nil || req.ClickTracking != nil {
		cur, err := h.store.TrackingSettings(ctx, projectID)
		if err != nil {
			h.log.ErrorContext(ctx, "resend read tracking", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
			return
		}
		flags := store.TrackingFlags{Open: cur.Open, Click: cur.Click, Plaintext: cur.Plaintext, Metadata: cur.Metadata}
		if req.OpenTracking != nil {
			flags.Open = *req.OpenTracking
		}
		if req.ClickTracking != nil {
			flags.Click = *req.ClickTracking
		}
		if err := h.store.SetTrackingFlags(ctx, projectID, flags, actorOf(c)); err != nil {
			h.log.ErrorContext(ctx, "resend update domain tracking", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the tracking setting. Try again shortly.")
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"object": "domain", "id": d.ID})
}

func (h *handlers) resendDeleteDomain(c *gin.Context) {
	id := c.Param("domain_id")
	if err := h.store.DeleteDomain(c.Request.Context(), keyOf(c).ProjectID, id, actorOf(c)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
			return
		}
		if errors.Is(err, store.ErrInUse) {
			resendFail(c, http.StatusConflict, "domain_in_use", "Mail from this domain is still scheduled, queued or sending. Wait for it to finish or cancel it, then delete the domain.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "resend delete domain", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the domain. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "domain", "id": id, "deleted": true})
}

func (h *handlers) resendVerifyDomain(c *gin.Context) {
	d, records, _, rerr := h.checkAndMarkDomain(c.Request.Context(), keyOf(c).ProjectID, c.Param("domain_id"))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	open, click, ok := h.resendTracking(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, resendDomainJSON(d, records, open, click))
}

func resendAPIKeyJSON(k store.APIKey) gin.H {
	return gin.H{"id": k.ID, "name": k.Name, "created_at": k.CreatedAt, "last_used_at": k.LastUsedAt}
}

func (h *handlers) resendListAPIKeys(c *gin.Context) {
	keys, err := h.store.ListAPIKeys(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend list api keys", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list API keys. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, k := range keys {
		if k.RevokedAt == nil {
			data = append(data, resendAPIKeyJSON(k))
		}
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": false, "data": data})
}

func (h *handlers) resendCreateAPIKey(c *gin.Context) {
	var req struct {
		Name       string  `json:"name"`
		Permission *string `json:"permission"`
		DomainID   *string `json:"domain_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid API-key JSON.")
		return
	}
	if req.DomainID != nil && *req.DomainID != "" {
		resendFail(c, http.StatusUnprocessableEntity, "unsupported_option", "domain_id is not supported; herald keys are project-scoped.")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 50 {
		resendFail(c, http.StatusBadRequest, "invalid_request", "name is required and may be at most 50 characters.")
		return
	}
	var scopes []apikey.Scope
	switch {
	case req.Permission == nil || *req.Permission == "" || *req.Permission == "full_access":
		scopes = []apikey.Scope{apikey.Send, apikey.Read, apikey.Inbound, apikey.Admin}
	case *req.Permission == "sending_access":
		scopes = []apikey.Scope{apikey.Send}
	default:
		resendFail(c, http.StatusBadRequest, "invalid_request", "permission must be full_access or sending_access.")
		return
	}
	// Same anti-escalation rule as POST /v1/api-keys: a caller may mint only
	// scopes it effectively holds (the legacy full_access/sending_access
	// mapping above is unchanged for admin callers).
	if !apikey.CanGrant(keyOf(c).Scopes, scopes) {
		resendFail(c, http.StatusForbidden, "forbidden", "This API key cannot grant scopes it does not hold.")
		return
	}
	k, plain, err := h.store.CreateAPIKey(c.Request.Context(), keyOf(c).ProjectID, name, scopes, apikey.Live, actorOf(c))
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend create api key", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the API key. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"object": "api_key", "id": k.ID, "token": plain})
}

func (h *handlers) resendDeleteAPIKey(c *gin.Context) {
	id := c.Param("api_key_id")
	if id == keyOf(c).ID {
		resendFail(c, http.StatusBadRequest, "cannot_revoke_current_key", "Use another key to revoke the one making this request.")
		return
	}
	if err := h.store.RevokeAPIKey(c.Request.Context(), keyOf(c).ProjectID, id, actorOf(c)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no active API key with that id in this project.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "resend revoke api key", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not revoke the API key. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "api_key", "id": id, "deleted": true})
}

// resendCancelEmail cancels a scheduled email through the same store path
// as POST /v1/emails/:id/cancel, answering in Resend's envelope.
func (h *handlers) resendCancelEmail(c *gin.Context) {
	e, err := h.store.CancelScheduledEmail(c.Request.Context(), keyOf(c).ProjectID, c.Param("email_id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no email with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrNotCancellable) {
		resendFail(c, http.StatusConflict, "email_not_cancellable", "Only a scheduled email can be canceled.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend cancel email", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not cancel the email. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "email", "id": e.ID, "status": resendLastEvent(e.Status)})
}

func (h *handlers) registerResendRoutes(g *gin.RouterGroup) {
	g.POST("/emails", needWith(apikey.EmailsSend, resendFail), h.resendSendEmail)
	g.GET("/emails", needWith(apikey.EmailsRead, resendFail), h.resendListEmails)
	g.POST("/emails/batch", needWith(apikey.EmailsSend, resendFail), h.resendSendBatch)
	h.registerResendReceivingRoutes(g)
	g.PATCH("/emails/:email_id", needWith(apikey.EmailsSend, resendFail), h.resendUpdateEmail)
	g.GET("/emails/:email_id", needWith(apikey.EmailsRead, resendFail), h.resendGetEmail)
	g.POST("/emails/:email_id/cancel", needWith(apikey.EmailsSend, resendFail), h.resendCancelEmail)
	g.GET("/domains", needWith(apikey.DomainsRead, resendFail), h.resendListDomains)
	g.POST("/domains", needWith(apikey.DomainsWrite, resendFail), h.resendCreateDomain)
	g.PATCH("/domains/:domain_id", needWith(apikey.DomainsWrite, resendFail), h.resendUpdateDomain)
	g.GET("/domains/:domain_id", needWith(apikey.DomainsRead, resendFail), h.resendGetDomain)
	g.DELETE("/domains/:domain_id", needWith(apikey.DomainsWrite, resendFail), h.resendDeleteDomain)
	g.POST("/domains/:domain_id/verify", needWith(apikey.DomainsWrite, resendFail), h.resendVerifyDomain)
	h.registerResendTemplateRoutes(g)
	h.registerResendAudienceRoutes(g)
	h.registerResendBroadcastRoutes(g)
	g.GET("/api-keys", needLiveKeyWith(resendFail), needWith(apikey.ApiKeysAdmin, resendFail), h.resendListAPIKeys)
	g.POST("/api-keys", needLiveKeyWith(resendFail), needWith(apikey.ApiKeysAdmin, resendFail), h.resendCreateAPIKey)
	g.DELETE("/api-keys/:api_key_id", needLiveKeyWith(resendFail), needWith(apikey.ApiKeysAdmin, resendFail), h.resendDeleteAPIKey)
	g.POST("/webhooks", needWith(apikey.WebhooksWrite, resendFail), h.resendCreateWebhook)
	g.GET("/webhooks", needWith(apikey.WebhooksRead, resendFail), h.resendListWebhooks)
	g.GET("/webhooks/:webhook_id", needWith(apikey.WebhooksRead, resendFail), h.resendGetWebhook)
	g.PATCH("/webhooks/:webhook_id", needWith(apikey.WebhooksWrite, resendFail), h.resendUpdateWebhook)
	g.DELETE("/webhooks/:webhook_id", needWith(apikey.WebhooksWrite, resendFail), h.resendDeleteWebhook)
}
