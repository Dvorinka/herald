package api

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/store"
)

func resendInboundTo(m store.InboundMessage) []string {
	if len(m.EnvelopeRecipients) > 0 {
		return m.EnvelopeRecipients
	}
	if m.To == nil {
		return []string{}
	}
	return m.To
}

func resendInboundArray(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func resendInboundFrom(m store.InboundMessage) string {
	if m.From == nil {
		return ""
	}
	return *m.From
}

func resendInboundSubject(m store.InboundMessage) string {
	if m.Subject == nil {
		return ""
	}
	return *m.Subject
}

func resendInboundHeaders(m store.InboundMessage) map[string]string {
	out := map[string]string{}
	for _, h := range m.Headers {
		name := strings.ToLower(strings.TrimSpace(h["name"]))
		if name == "" {
			continue
		}
		if cur, ok := out[name]; ok && cur != "" {
			out[name] = cur + ", " + h["value"]
		} else {
			out[name] = h["value"]
		}
	}
	return out
}

func resendInboundReplyTo(m store.InboundMessage) []string {
	out := []string{}
	for _, h := range m.Headers {
		if !strings.EqualFold(strings.TrimSpace(h["name"]), "Reply-To") {
			continue
		}
		if addrs, err := parseAddressList([]string{h["value"]}); err == nil {
			out = append(out, addrs...)
		}
	}
	return out
}

var resendReceivedFor = regexp.MustCompile(`(?i)\bfor\s+<?([^<>\s;,]+@[^<>\s;,]+)>?`)

func resendInboundReceivedFor(m store.InboundMessage) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, h := range m.Headers {
		if !strings.EqualFold(strings.TrimSpace(h["name"]), "Received") {
			continue
		}
		for _, match := range resendReceivedFor.FindAllStringSubmatch(h["value"], -1) {
			addr := strings.TrimSpace(match[1])
			if addr != "" && !seen[strings.ToLower(addr)] {
				seen[strings.ToLower(addr)] = true
				out = append(out, addr)
			}
		}
	}
	return out
}

func resendAuthValue(v string) string {
	switch v {
	case "pass":
		return "pass"
	case "fail":
		return "fail"
	default:
		return "gray"
	}
}

func resendInboundAuthentication(raw []byte) gin.H {
	spf, dkim, dmarc := inbound.AuthResults(raw)
	return gin.H{"spf": resendAuthValue(spf), "dkim": resendAuthValue(dkim), "dmarc": resendAuthValue(dmarc)}
}

func resendAttachmentID(p inbound.Part) string {
	if p.Path == "" {
		return "0"
	}
	return p.Path
}

func resendAttachmentSummary(p inbound.Part) gin.H {
	name := ""
	if p.Filename != nil {
		name = *p.Filename
	}
	return gin.H{
		"id": resendAttachmentID(p), "filename": name, "content_type": p.ContentType,
		"content_id": nullablePtr(p.ContentID), "content_disposition": nullablePtr(p.ContentDisposition),
		"size": p.SizeBytes,
	}
}

func resendAttachmentDownloadURL(c *gin.Context, emailID string, p inbound.Part) string {
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	u := url.URL{Scheme: scheme, Host: c.Request.Host, Path: "/v1/inbound/" + url.PathEscape(emailID) + "/attachments/" + url.PathEscape(resendAttachmentID(p))}
	return u.String()
}

func resendAttachmentDetail(c *gin.Context, emailID string, p inbound.Part) gin.H {
	out := resendAttachmentSummary(p)
	out["download_url"] = resendAttachmentDownloadURL(c, emailID, p)
	out["expires_at"] = nil
	return out
}

func resendInboundAttachmentParts(raw []byte) []inbound.Part {
	if len(raw) == 0 {
		return nil
	}
	out := []inbound.Part{}
	for _, p := range inbound.Parts(raw) {
		if p.Filename != nil {
			out = append(out, p)
		}
	}
	return out
}

var resendCIDRef = regexp.MustCompile(`cid:([^"'\s)>]+)`)

// inlineResendCID replaces cid: references with data: URIs when the matching
// inline part carries a Content-ID. Over-long results stay as cid refs.
func inlineResendCID(raw []byte, html string, parts []inbound.Part) (string, string) {
	byCID := map[string]inbound.Part{}
	for _, p := range parts {
		if p.ContentID != nil && p.Filename != nil {
			byCID[*p.ContentID] = p
		}
	}
	if len(byCID) == 0 {
		return html, "data_uri"
	}
	replaced := resendCIDRef.ReplaceAllStringFunc(html, func(m string) string {
		id := strings.TrimPrefix(m, "cid:")
		if dec, err := url.QueryUnescape(id); err == nil {
			id = dec
		}
		id = strings.Trim(id, "<>")
		p, ok := byCID[id]
		if !ok {
			return m
		}
		body, ok := inbound.PartBody(raw, p.Path)
		if !ok {
			return m
		}
		return "data:" + p.ContentType + ";base64," + base64.StdEncoding.EncodeToString(body.Body)
	})
	if len(replaced) > 100<<20 {
		return html, "cid"
	}
	return replaced, "data_uri"
}

func (h *handlers) resendInboundRaw(c *gin.Context, projectID, messageID string) ([]byte, bool) {
	raw, err := h.store.GetInboundRaw(c.Request.Context(), projectID, messageID)
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrRawExpired) {
		return nil, true
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend received raw", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the received email. Try again shortly.")
		return nil, false
	}
	return raw, true
}

func resendReceivedSummary(m store.InboundMessage, raw []byte, hasRaw bool) gin.H {
	attachments := []gin.H{}
	if hasRaw {
		for _, p := range resendInboundAttachmentParts(raw) {
			attachments = append(attachments, resendAttachmentSummary(p))
		}
	}
	return gin.H{
		"id": m.ID, "to": resendInboundArray(resendInboundTo(m)),
		"from": resendInboundFrom(m), "created_at": m.ReceivedAt.UTC(),
		"subject": resendInboundSubject(m), "bcc": []string{}, "cc": resendInboundArray(m.Cc),
		"reply_to": resendInboundReplyTo(m), "message_id": nullablePtr(m.MessageID),
		"attachments": attachments,
	}
}

func resendReceivedDetail(c *gin.Context, m store.InboundMessage, raw []byte, hasRaw bool, wantFormat string) gin.H {
	summary := resendReceivedSummary(m, raw, hasRaw)
	out := gin.H{}
	for k, v := range summary {
		out[k] = v
	}
	out["object"] = "email"
	out["headers"] = resendInboundHeaders(m)
	out["received_for"] = resendInboundReceivedFor(m)
	out["raw"] = nil
	format := wantFormat
	if !hasRaw {
		out["html"] = nil
		out["text"] = nil
		out["html_format"] = format
		out["authentication"] = gin.H{"spf": "gray", "dkim": "gray", "dmarc": "gray"}
		return out
	}
	text, html := inbound.Bodies(raw)
	if html != "" && format == "data_uri" {
		html, format = inlineResendCID(raw, html, inbound.Parts(raw))
	}
	out["html_format"] = format
	if text != "" {
		out["text"] = text
	} else {
		out["text"] = nil
	}
	if html != "" {
		out["html"] = html
	} else {
		out["html"] = nil
	}
	out["authentication"] = resendInboundAuthentication(raw)
	return out
}

func parseResendReceivingDate(raw string, end bool) (time.Time, time.Time, error) {
	raw = strings.TrimSpace(raw)
	if t, err := time.Parse(time.DateOnly, raw); err == nil {
		bound := t
		if end {
			return t, t.Add(24 * time.Hour), nil
		}
		return t, bound, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if end {
		return t, t.Add(time.Nanosecond), nil
	}
	return t, t, nil
}

func (h *handlers) collectResendInbound(c *gin.Context, projectID string, filter store.InboundFilter, tos []string) ([]store.InboundMessage, bool) {
	ctx := c.Request.Context()
	byID := map[string]store.InboundMessage{}
	collect := func(to string) bool {
		cursor := ""
		for {
			f := filter
			f.To = to
			f.Cursor = cursor
			f.Limit = 200
			msgs, next, err := h.store.ListInbound(ctx, projectID, f)
			if err != nil {
				resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list received emails. Try again shortly.")
				return false
			}
			for _, m := range msgs {
				byID[m.ID] = m
			}
			if next == "" {
				return true
			}
			cursor = next
		}
	}
	if len(tos) == 0 {
		if !collect("") {
			return nil, false
		}
	} else {
		for _, to := range tos {
			if !collect(to) {
				return nil, false
			}
		}
	}
	out := make([]store.InboundMessage, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, true
}

func (h *handlers) resendListReceivedEmails(c *gin.Context) {
	limit, ok := resendLimit(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()["to"]) > 1 {
		resendFail(c, http.StatusBadRequest, "invalid_request", "The to parameter can only be provided once.")
		return
	}
	tos := []string{}
	if raw := strings.TrimSpace(c.Query("to")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			addr, msg := normalizeContactEmail(part)
			if msg != "" {
				resendFail(c, http.StatusBadRequest, "invalid_request", "to must be a comma-separated list of valid email addresses.")
				return
			}
			tos = append(tos, addr)
		}
		if len(tos) > 20 {
			resendFail(c, http.StatusBadRequest, "invalid_request", "to must contain at most 20 values.")
			return
		}
	}
	filter := store.InboundFilter{}
	var startRaw, endRaw *time.Time
	if raw := strings.TrimSpace(c.Query("start_date")); raw != "" {
		start, _, err := parseResendReceivingDate(raw, false)
		if err != nil {
			resendFail(c, http.StatusBadRequest, "invalid_request", "start_date must be a valid ISO 8601 date.")
			return
		}
		filter.After = &start
		startRaw = &start
	}
	if raw := strings.TrimSpace(c.Query("end_date")); raw != "" {
		end, bound, err := parseResendReceivingDate(raw, true)
		if err != nil {
			resendFail(c, http.StatusBadRequest, "invalid_request", "end_date must be a valid ISO 8601 date.")
			return
		}
		if startRaw != nil && startRaw.After(end) {
			resendFail(c, http.StatusBadRequest, "invalid_request", "start_date must be on or before end_date.")
			return
		}
		filter.Before = &bound
		endRaw = &bound
	}
	_ = endRaw
	msgs, ok := h.collectResendInbound(c, keyOf(c).ProjectID, filter, tos)
	if !ok {
		return
	}
	page, hasMore, rerr := resendPage(msgs, func(m store.InboundMessage) string { return m.ID }, limit, c.Query("after"), c.Query("before"))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	data := []gin.H{}
	for _, m := range page {
		raw, ok := h.resendInboundRaw(c, keyOf(c).ProjectID, m.ID)
		if !ok {
			return
		}
		hasRaw := len(raw) > 0
		data = append(data, resendReceivedSummary(m, raw, hasRaw))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": hasMore, "data": data})
}

func (h *handlers) resendGetReceivedEmail(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	m, err := h.store.GetInbound(c.Request.Context(), projectID, c.Param("email_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no received email with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the received email. Try again shortly.")
		return
	}
	wantFormat := strings.TrimSpace(c.Query("html_format"))
	if wantFormat == "" {
		wantFormat = "data_uri"
	}
	if wantFormat != "data_uri" && wantFormat != "cid" {
		resendFail(c, http.StatusBadRequest, "invalid_request", "html_format must be data_uri or cid.")
		return
	}
	raw, ok := h.resendInboundRaw(c, projectID, m.ID)
	if !ok {
		return
	}
	hasRaw := len(raw) > 0
	c.JSON(http.StatusOK, resendReceivedDetail(c, m, raw, hasRaw, wantFormat))
}

func (h *handlers) resendListReceivedEmailAttachments(c *gin.Context) {
	limit, ok := resendLimit(c)
	if !ok {
		return
	}
	projectID := keyOf(c).ProjectID
	m, err := h.store.GetInbound(c.Request.Context(), projectID, c.Param("email_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no received email with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the received email. Try again shortly.")
		return
	}
	raw, ok := h.resendInboundRaw(c, projectID, m.ID)
	if !ok {
		return
	}
	parts := resendInboundAttachmentParts(raw)
	page, hasMore, rerr := resendPage(parts, func(p inbound.Part) string { return resendAttachmentID(p) }, limit, c.Query("after"), c.Query("before"))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	data := []gin.H{}
	for _, p := range page {
		data = append(data, resendAttachmentDetail(c, m.ID, p))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": hasMore, "data": data})
}

func (h *handlers) resendGetReceivedEmailAttachment(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	m, err := h.store.GetInbound(c.Request.Context(), projectID, c.Param("email_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no received email with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the received email. Try again shortly.")
		return
	}
	raw, ok := h.resendInboundRaw(c, projectID, m.ID)
	if !ok {
		return
	}
	attachmentID := c.Param("attachment_id")
	for _, p := range resendInboundAttachmentParts(raw) {
		if resendAttachmentID(p) == attachmentID || (p.Path == "" && attachmentID == "0") {
			out := resendAttachmentDetail(c, m.ID, p)
			out["object"] = "attachment"
			c.JSON(http.StatusOK, out)
			return
		}
	}
	resendFail(c, http.StatusNotFound, "not_found", "There is no attachment with that id in this received email.")
}

func (h *handlers) registerResendReceivingRoutes(g *gin.RouterGroup) {
	g.GET("/emails/receiving", needWith(apikey.InboundRead, resendFail), h.resendListReceivedEmails)
	g.GET("/emails/receiving/:email_id", needWith(apikey.InboundRead, resendFail), h.resendGetReceivedEmail)
	g.GET("/emails/receiving/:email_id/attachments", needWith(apikey.InboundRead, resendFail), h.resendListReceivedEmailAttachments)
	g.GET("/emails/receiving/:email_id/attachments/:attachment_id", needWith(apikey.InboundRead, resendFail), h.resendGetReceivedEmailAttachment)
}
