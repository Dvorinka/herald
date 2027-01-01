package api

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/store"
)

const maxInboundRecipients = 100

type inboundJSONRequest struct {
	Raw        []byte   `json:"raw"`
	Recipients []string `json:"recipients"`
}

func inboundSummary(m store.InboundMessage) gin.H {
	from, subject := "", ""
	if m.From != nil {
		from = *m.From
	}
	if m.Subject != nil {
		subject = *m.Subject
	}
	var date any
	if m.HeaderDate != nil {
		date = m.HeaderDate.UTC()
	}
	authHeaders := make([]string, 0, 1)
	for _, h := range m.Headers {
		if strings.EqualFold(h["name"], "Authentication-Results") {
			authHeaders = append(authHeaders, h["value"])
		}
	}
	spf, dkim, dmarc := inbound.AuthResultsFromHeaders(authHeaders)
	return gin.H{"id": m.ID, "status": m.Status, "source": m.Source, "from": from, "to": m.To, "cc": m.Cc,
		"recipients": m.EnvelopeRecipients, "subject": subject, "date": date,
		"size_bytes": m.SizeBytes, "received_at": m.ReceivedAt.UTC(),
		"auth": gin.H{"spf": spf, "dkim": dkim, "dmarc": dmarc}, "route_rule_id": m.RouteRuleID}
}

func inboundDetail(m store.InboundMessage, parts []inbound.Part, text, html string, authSPF, authDKIM, authDMARC string, verdictSpam, verdictVirus string) gin.H {
	out := inboundSummary(m)
	headers := []gin.H{}
	for _, h := range m.Headers {
		headers = append(headers, gin.H{"name": h["name"], "value": h["value"]})
	}
	messageID, inReplyTo := "", ""
	if m.MessageID != nil {
		messageID = *m.MessageID
	}
	if m.InReplyTo != nil {
		inReplyTo = *m.InReplyTo
	}
	out["message_id"] = messageID
	out["in_reply_to"] = inReplyTo
	out["reference_ids"] = m.ReferenceIDs
	out["replied_email_id"] = m.RepliedEmailID
	var duplicateOf any
	if m.DuplicateOf != nil {
		duplicateOf = *m.DuplicateOf
	}
	out["duplicate_of"] = duplicateOf
	out["processed_at"] = m.ProcessedAt
	out["sha256"] = hex.EncodeToString(m.SHA256)
	out["source"] = m.Source
	out["pusher_api_key_id"] = m.PusherAPIKeyID
	out["pusher_api_key_name"] = m.PusherAPIKeyName
	out["pusher_ip"] = m.PusherIP
	out["auth"] = gin.H{"spf": authSPF, "dkim": authDKIM, "dmarc": authDMARC}
	out["verdicts"] = gin.H{"spam": verdictSpam, "virus": verdictVirus}
	partList := []gin.H{}
	for _, p := range parts {
		partList = append(partList, gin.H{"path": p.Path, "content_type": p.ContentType, "charset": p.Charset,
			"filename": p.Filename, "size_bytes": p.SizeBytes, "depth": p.Depth, "error": p.Error})
	}
	out["parts"] = partList
	out["text"] = text
	out["html"] = html
	out["headers"] = headers
	out["route"] = m.RouteRuleID
	out["route_rule_id"] = m.RouteRuleID
	out["raw_retention_days"] = m.RawRetentionDays
	out["raw_present"] = m.RawPresent
	if m.ParseError != nil {
		var part any
		for _, p := range parts {
			if p.Error != nil {
				part = p.Path
				break
			}
		}
		out["error"] = gin.H{"code": "parse_failed", "message": *m.ParseError, "part": part}
	} else {
		out["error"] = nil
	}
	return out
}

func parseRecipientsHeader(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if x := strings.TrimSpace(part); x != "" {
			out = append(out, strings.ToLower(x))
		}
	}
	return out
}

// acceptInbound is push transport v0.1, authenticated by an inbound-scope
// API key. Push sources managed over the API (see inbound_sources.go) share
// the same accept path with their own token; both name their source in the
// stored message and its events.
// pusherKeyID is the api_keys row id behind this push, or "" for a
// dashboard session (whose synthetic key id is not a key row) — session
// pushes store no API-key identity.
func pusherKeyID(c *gin.Context) string {
	if sessionOf(c).ID != "" {
		return ""
	}
	return keyOf(c).ID
}

// pusherIP is the TCP peer this push arrived from. RemoteAddr is the
// address herald accepted the connection from; forwarded headers are
// never trusted for this fact, so behind a proxy it names the proxy.
func pusherIP(c *gin.Context) string {
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil || net.ParseIP(host) == nil {
		return ""
	}
	return host
}

// acceptInbound is push transport v0.1. Its important property is invisible:
// inbound.Accept commits raw before this handler is allowed to answer 202.
func (h *handlers) acceptInbound(c *gin.Context) {
	h.acceptInboundRaw(c, keyOf(c).ProjectID, "push")
}

// acceptInboundRaw's important property is invisible: inbound.Accept
// commits raw before this handler is allowed to answer 202.
func (h *handlers) acceptInboundRaw(c *gin.Context, projectID, source string) {
	var raw []byte
	var recipients []string
	ct := c.ContentType()
	if ct == "message/rfc822" {
		if c.Request.ContentLength > h.inboundMaxBytes {
			fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
			return
		}
		var err error
		raw, err = io.ReadAll(io.LimitReader(c.Request.Body, h.inboundMaxBytes+1))
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_body", "The raw message could not be read.")
			return
		}
		if int64(len(raw)) > h.inboundMaxBytes {
			fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
			return
		}
		recipients = parseRecipientsHeader(c.GetHeader("X-Herald-Rcpt-To"))
	} else if ct == "application/json" {
		jsonLimit := ((h.inboundMaxBytes+2)/3)*4 + 64*1024 // base64 inflation plus recipients and JSON punctuation
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, jsonLimit)
		var req inboundJSONRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
			} else {
				fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid inbound JSON.")
			}
			return
		}
		raw, recipients = req.Raw, req.Recipients
		if int64(len(raw)) > h.inboundMaxBytes {
			fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
			return
		}
	} else {
		fail(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "Use message/rfc822 or application/json.")
		return
	}
	if len(raw) == 0 || len(recipients) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "A raw message and at least one recipient are required.")
		return
	}
	if len(recipients) > maxInboundRecipients {
		fail(c, http.StatusBadRequest, "invalid_recipient", "At most 100 envelope recipients are accepted.")
		return
	}
	if _, err := parseAddressList(recipients); err != nil {
		fail(c, http.StatusBadRequest, "invalid_recipient", "Every recipient must be an email address.")
		return
	}
	allDisabled, err := h.allReceivingDisabled(c.Request.Context(), projectID, recipients)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read recipient domain", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be checked; it was not acknowledged.")
		return
	}
	if allDisabled {
		fail(c, http.StatusForbidden, "domain_receiving_disabled", "Receiving is disabled for every recipient domain. Nothing was stored; retry after the operator re-enables receiving.")
		return
	}
	m, duplicate, err := inbound.AcceptPushed(c.Request.Context(), h.store, projectID, source, recipients, raw, pusherKeyID(c), pusherIP(c))
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "accept inbound", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be stored; it was not acknowledged.")
		return
	}
	if !duplicate {
		h.processDSN(c.Request.Context(), projectID, recipients, raw)
	}
	out := gin.H{"id": m.ID, "duplicate": duplicate}
	if m.DuplicateOf != nil {
		out["duplicate_of"] = *m.DuplicateOf
	}
	c.JSON(http.StatusAccepted, out)
}

// allReceivingDisabled reports whether receiving is disabled for every
// recipient domain: the push (and SES) transports refuse those before
// anything is stored. Any recipient outside a receiving-disabled domain
// stores normally, as do unregistered recipient domains (v0.1 behaviour).
func (h *handlers) allReceivingDisabled(ctx context.Context, projectID string, recipients []string) (bool, error) {
	disabled := map[string]bool{}
	for _, rcpt := range recipients {
		domain := rcpt[strings.LastIndex(rcpt, "@")+1:]
		off, seen := disabled[domain]
		if !seen {
			d, err := h.store.DomainByName(ctx, projectID, domain)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return false, err
			}
			off = err == nil && !d.Receiving
			disabled[domain] = off
		}
		if !off {
			return false, nil
		}
	}
	return true, nil
}

func parseInboundWait(c *gin.Context) (time.Duration, bool) {
	raw, present := c.GetQuery("wait")
	if !present {
		return 0, true
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds < 0 || seconds > 30 {
		fail(c, http.StatusBadRequest, "invalid_filter", "wait must be a whole number of seconds from 0 to 30.")
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
}

func (h *handlers) listInbound(c *gin.Context) {
	filter := store.InboundFilter{
		Status: c.Query("status"), Subject: c.Query("subject"), Q: c.Query("q"),
		Cursor: c.Query("cursor"), Limit: pageLimit(c),
	}
	from, ok := queryMailbox(c, "from")
	if !ok {
		return
	}
	filter.From = from
	to, ok := queryMailbox(c, "to")
	if !ok {
		return
	}
	filter.To = to
	domain, ok := queryDomain(c)
	if !ok {
		return
	}
	filter.Domain = domain
	for _, param := range []string{"after", "before"} {
		raw, present := c.GetQuery(param)
		if !present {
			continue
		}
		bound, err := parseCreatedBound(raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", param+" must be an RFC 3339 timestamp or YYYY-MM-DD.")
			return
		}
		if param == "after" {
			filter.After = &bound
		} else {
			filter.Before = &bound
		}
	}
	// wait holds the list open while no message matches the filters, so an
	// agent waiting on a fresh inbox address can poll in one request. It is
	// bounded to 30 seconds and returns the ordinary empty list on timeout.
	wait, ok := parseInboundWait(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	deadline := time.Now().Add(wait)
	var msgs []store.InboundMessage
	var next string
	for {
		var err error
		msgs, next, err = h.store.ListInbound(ctx, projectID, filter)
		if errors.Is(err, store.ErrInvalidCursor) {
			fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
			return
		}
		if err != nil {
			h.log.ErrorContext(ctx, "list inbound", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list inbound mail. Try again shortly.")
			return
		}
		if len(msgs) > 0 || wait <= 0 || !time.Now().Before(deadline) {
			break
		}
		delay := 200 * time.Millisecond
		if remaining := time.Until(deadline); remaining < delay {
			delay = remaining
		}
		if delay <= 0 {
			break
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	counts, err := h.store.CountInboundByStatus(ctx, projectID, filter)
	if err != nil {
		h.log.ErrorContext(ctx, "count inbound by status", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not count inbound mail. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, m := range msgs {
		data = append(data, inboundSummary(m))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next), "status_counts": counts})
}

func (h *handlers) getInbound(c *gin.Context) {
	m, err := h.store.GetInbound(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound message with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get inbound", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound message. Try again shortly.")
		return
	}
	// The MIME tree is derived from the stored raw bytes on every read, so
	// it can never drift from them. A missing raw body (retention removed
	// it) yields an empty tree rather than an error.
	raw, err := h.store.GetInboundRaw(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrRawExpired) {
		h.log.ErrorContext(c.Request.Context(), "get inbound raw for parts", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound message. Try again shortly.")
		return
	}
	text, html := inbound.Bodies(raw)
	authSPF, authDKIM, authDMARC := inbound.AuthResults(raw)
	verdictSpam, verdictVirus := inbound.Verdicts(raw)
	c.JSON(http.StatusOK, inboundDetail(m, inbound.Parts(raw), text, html, authSPF, authDKIM, authDMARC, verdictSpam, verdictVirus))
}

func (h *handlers) getInboundRaw(c *gin.Context) {
	raw, err := h.store.GetInboundRaw(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound message with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrRawExpired) {
		fail(c, http.StatusGone, "raw_expired", "The raw message was removed by the retention sweeper.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get inbound raw", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the raw message. Try again shortly.")
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Data(http.StatusOK, "message/rfc822", raw)
}

// getInboundAttachment serves one attachment part of the stored message,
// transfer-decoded. Only parts carrying a filename are downloadable.
func (h *handlers) getInboundAttachment(c *gin.Context) {
	raw, err := h.store.GetInboundRaw(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound message with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrRawExpired) {
		fail(c, http.StatusGone, "raw_expired", "The raw message was removed by the retention sweeper.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get inbound attachment", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound message. Try again shortly.")
		return
	}
	part, ok := inbound.PartBody(raw, c.Param("part"))
	if !ok {
		fail(c, http.StatusNotFound, "not_found", "There is no attachment at that part path in this message.")
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", attachmentDisposition(*part.Filename))
	c.Data(http.StatusOK, part.ContentType, part.Body)
}

// reprocessMessage reparses one stored message from its raw bytes and
// returns its updated row plus the raw bytes (for DSN replay). Shared by
// the single and bulk endpoints.
func (h *handlers) reprocessMessage(ctx context.Context, projectID string, m store.InboundMessage) (store.InboundMessage, []byte, error) {
	raw, err := h.store.GetInboundRaw(ctx, projectID, m.ID)
	if err != nil {
		return store.InboundMessage{}, nil, err
	}
	if m.Status == "duplicate" || m.DuplicateOf != nil {
		err = h.store.CompleteDuplicateParse(ctx, m.ID, inbound.Parse(raw))
	} else {
		err = h.store.CompleteInboundParse(ctx, m.ID, inbound.Parse(raw))
	}
	if err != nil {
		return store.InboundMessage{}, nil, err
	}
	updated, err := h.store.GetInbound(ctx, projectID, m.ID)
	return updated, raw, err
}

func (h *handlers) reprocessInbound(c *gin.Context) {
	projectID, messageID := keyOf(c).ProjectID, c.Param("id")
	m, err := h.store.GetInbound(c.Request.Context(), projectID, messageID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound message with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound message. Try again shortly.")
		return
	}
	updated, raw, err := h.reprocessMessage(c.Request.Context(), projectID, m)
	if errors.Is(err, store.ErrRawExpired) {
		fail(c, http.StatusGone, "raw_expired", "The raw message was removed by the retention sweeper and cannot be reprocessed.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "reprocess inbound", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not reparse the message. Try again shortly.")
		return
	}
	// Reprocessing is also the replay path for stored DSNs.
	h.processDSN(c.Request.Context(), projectID, m.EnvelopeRecipients, raw)
	c.JSON(http.StatusAccepted, inboundSummary(updated))
}

func (h *handlers) processDSN(ctx context.Context, projectID string, recipients []string, raw []byte) {
	svc := feedback.NewService(h.store, h.log, h.softBounceThreshold, h.secretKey, h.bounceDomain).WithKeyring(h.secretKeyring)
	if err := svc.ProcessDSN(ctx, projectID, recipients, raw); err != nil {
		h.log.WarnContext(ctx, "dsn feedback failed", "error", err)
	}
	if err := svc.ProcessARF(ctx, projectID, raw); err != nil {
		h.log.WarnContext(ctx, "arf feedback failed", "error", err)
	}
}

type bulkReprocessRequest struct {
	Status *string `json:"status,omitempty"`
	Limit  *int    `json:"limit,omitempty"`
	After  *string `json:"after,omitempty"`
}

var inboundStatuses = map[string]bool{"received": true, "parsed": true, "duplicate": true, "routed": true, "failed": true, "dropped": true}

// reprocessOne reparses one stored message. rawExpired reports a swept raw
// body; other errors are per-message failures in a bulk sweep.
func (h *handlers) reprocessOne(ctx context.Context, projectID string, m store.InboundMessage) (store.InboundMessage, bool, error) {
	raw, err := h.store.GetInboundRaw(ctx, projectID, m.ID)
	if errors.Is(err, store.ErrRawExpired) {
		return m, true, nil
	}
	if err != nil {
		return m, false, err
	}
	if m.Status == "duplicate" || m.DuplicateOf != nil {
		err = h.store.CompleteDuplicateParse(ctx, m.ID, inbound.Parse(raw))
	} else {
		err = h.store.CompleteInboundParse(ctx, m.ID, inbound.Parse(raw))
	}
	if err != nil {
		return m, false, err
	}
	h.processDSN(ctx, projectID, m.EnvelopeRecipients, raw)
	out, err := h.store.GetInbound(ctx, projectID, m.ID)
	if err != nil {
		return m, false, err
	}
	return out, false, nil
}

func (h *handlers) bulkReprocessInbound(c *gin.Context) {
	var req bulkReprocessRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "Request body must be a JSON object with optional status and limit.")
			return
		}
	}
	status := ""
	if req.Status != nil {
		if !inboundStatuses[*req.Status] {
			fail(c, http.StatusBadRequest, "invalid_request", "status must be one of received, parsed, duplicate, routed, failed, dropped.")
			return
		}
		status = *req.Status
	}
	limit := 100
	if req.Limit != nil {
		if *req.Limit < 1 || *req.Limit > 100 {
			fail(c, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 100.")
			return
		}
		limit = *req.Limit
	}
	projectID := keyOf(c).ProjectID
	ctx := c.Request.Context()
	after := ""
	if req.After != nil {
		after = *req.After
	}
	// Fetch one extra row so next_after is null exactly at the end of the sweep.
	msgs, err := h.store.ListInboundOldest(ctx, projectID, status, after, limit+1)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That after cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Bulk reprocess failed. Try again shortly.")
		return
	}
	var nextAfter any
	if len(msgs) > limit {
		nextAfter = msgs[limit-1].ID
		msgs = msgs[:limit]
	}
	out := []gin.H{}
	skipped, failed := 0, 0
	for _, m := range msgs {
		updated, rawExpired, err := h.reprocessOne(ctx, projectID, m)
		switch {
		case rawExpired:
			skipped++
		case err != nil:
			h.log.ErrorContext(ctx, "bulk reprocess inbound", "id", m.ID, "error", err)
			failed++
		default:
			out = append(out, inboundSummary(updated))
		}
	}
	c.JSON(http.StatusAccepted, gin.H{
		"reprocessed":         out,
		"skipped_raw_expired": skipped,
		"failed":              failed,
		"next_after":          nextAfter,
	})
}

// processDSN applies delivery-status reports found in inbound raw through
// any source. It is best-effort: the raw message is already committed, so a
// failure is logged and never surfaced to the source — the stored raw stays
// replayable through POST /v1/inbound/:id/reprocess.

func (h *handlers) registerInboundRoutes(v1 *gin.RouterGroup) {
	v1.POST("/inbound", need(apikey.InboundWrite), needLiveKey(), h.acceptInbound)
	v1.GET("/inbound", need(apikey.InboundRead), h.listInbound)
	v1.GET("/inbound/:id", need(apikey.InboundRead), h.getInbound)
	v1.GET("/inbound/:id/raw", need(apikey.InboundRead), h.getInboundRaw)
	v1.GET("/inbound/:id/attachments/:part", need(apikey.InboundRead), h.getInboundAttachment)
	v1.POST("/inbound/reprocess", need(apikey.InboundAdmin), h.bulkReprocessInbound)
	v1.POST("/inbound/:id/reprocess", need(apikey.InboundAdmin), h.reprocessInbound)
}
