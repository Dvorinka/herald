package api

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"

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
	return gin.H{"id": m.ID, "status": m.Status, "source": m.Source, "from": from, "to": m.To, "cc": m.Cc,
		"recipients": m.EnvelopeRecipients, "subject": subject, "date": date,
		"size_bytes": m.SizeBytes, "received_at": m.ReceivedAt.UTC()}
}

func inboundDetail(m store.InboundMessage, parts []inbound.Part, text, html string, authSPF, authDKIM, authDMARC string) gin.H {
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
	var duplicateOf any
	if m.DuplicateOf != nil {
		duplicateOf = *m.DuplicateOf
	}
	out["duplicate_of"] = duplicateOf
	out["processed_at"] = m.ProcessedAt
	out["sha256"] = hex.EncodeToString(m.SHA256)
	out["auth"] = gin.H{"spf": authSPF, "dkim": authDKIM, "dmarc": authDMARC}
	out["parts"] = inboundPartsJSON(parts)
	out["text"] = text
	out["html"] = html
	out["headers"] = headers
	out["route"] = nil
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

// inboundPartsJSON renders the MIME tree for the detail read. An empty
// (non-nil) slice when the raw body is gone: the tree cannot be rebuilt
// from metadata once the sweeper has nulled the raw bytes.
func inboundPartsJSON(parts []inbound.Part) []gin.H {
	out := []gin.H{}
	for _, p := range parts {
		var filename, errText any
		if p.Filename != nil {
			filename = *p.Filename
		}
		if p.Error != nil {
			errText = *p.Error
		}
		out = append(out, gin.H{"path": p.Path, "content_type": p.ContentType, "size_bytes": p.SizeBytes, "depth": p.Depth, "filename": filename, "error": errText})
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

// acceptInbound is push transport v0.1. Its important property is invisible:
// inbound.Accept commits raw before this handler is allowed to answer 202.
func (h *handlers) acceptInbound(c *gin.Context) {
	var raw []byte
	var recipients []string
	ct := c.ContentType()
	if ct == "message/rfc822" {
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
	m, duplicate, err := inbound.Accept(c.Request.Context(), h.store, keyOf(c).ProjectID, "push", recipients, raw)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "accept inbound", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be stored; it was not acknowledged.")
		return
	}
	if !duplicate {
		h.processDSN(c.Request.Context(), raw)
	}
	out := gin.H{"id": m.ID, "duplicate": duplicate}
	if m.DuplicateOf != nil {
		out["duplicate_of"] = *m.DuplicateOf
	}
	c.JSON(http.StatusAccepted, out)
}

func (h *handlers) listInbound(c *gin.Context) {
	from := ""
	if raw, present := c.GetQuery("from"); present {
		addresses, err := parseAddressList([]string{raw})
		if err != nil || len(addresses) != 1 {
			fail(c, http.StatusBadRequest, "invalid_filter", "from must be one valid email address.")
			return
		}
		from = addresses[0]
	}
	domain := ""
	if raw, present := c.GetQuery("domain"); present {
		d, ok := validListDomain(raw)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_filter", "domain must be a valid domain name.")
			return
		}
		domain = d
	}
	msgs, next, err := h.store.ListInbound(c.Request.Context(), keyOf(c).ProjectID, c.Query("status"), c.Query("cursor"), pageLimit(c), from, domain, "")
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list inbound", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list inbound mail. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, m := range msgs {
		data = append(data, inboundSummary(m))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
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
	var parts []inbound.Part
	text, html := "", ""
	authSPF, authDKIM, authDMARC := "none", "none", "none"
	if m.RawPresent {
		if raw, err := h.store.GetInboundRaw(c.Request.Context(), keyOf(c).ProjectID, c.Param("id")); err == nil {
			parts = inbound.Parts(raw)
			text, html = inbound.Bodies(raw)
			authSPF, authDKIM, authDMARC = inbound.AuthResults(raw)
		}
	}
	c.JSON(http.StatusOK, inboundDetail(m, parts, text, html, authSPF, authDKIM, authDMARC))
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
	name := strings.NewReplacer("\r", "", "\n", "", `"`, "").Replace(*part.Filename)
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	c.Data(http.StatusOK, part.ContentType, part.Body)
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
	c.Data(http.StatusOK, "message/rfc822", raw)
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
	raw, err := h.store.GetInboundRaw(c.Request.Context(), projectID, messageID)
	if errors.Is(err, store.ErrRawExpired) {
		fail(c, http.StatusGone, "raw_expired", "The raw message was removed by the retention sweeper and cannot be reprocessed.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the raw message. Try again shortly.")
		return
	}
	if m.Status == "duplicate" || m.DuplicateOf != nil {
		err = h.store.CompleteDuplicateParse(c.Request.Context(), messageID, inbound.Parse(raw))
	} else {
		err = h.store.CompleteInboundParse(c.Request.Context(), messageID, inbound.Parse(raw))
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "reprocess inbound", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not reparse the message. Try again shortly.")
		return
	}
	// Reprocessing is also the replay path for stored DSNs.
	h.processDSN(c.Request.Context(), raw)
	m, _ = h.store.GetInbound(c.Request.Context(), projectID, messageID)
	c.JSON(http.StatusAccepted, inboundSummary(m))
}

type bulkReprocessRequest struct {
	Status *string `json:"status,omitempty"`
	Limit  *int    `json:"limit,omitempty"`
	After  *string `json:"after,omitempty"`
}

var inboundStatuses = map[string]bool{"received": true, "parsed": true, "duplicate": true, "routed": true, "failed": true}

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
	h.processDSN(ctx, raw)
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
			fail(c, http.StatusBadRequest, "invalid_request", "status must be one of received, parsed, duplicate, routed, failed.")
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
func (h *handlers) processDSN(ctx context.Context, raw []byte) {
	svc := feedback.NewService(h.store, h.log, h.softBounceThreshold)
	if err := svc.ProcessDSN(ctx, raw); err != nil {
		h.log.WarnContext(ctx, "dsn feedback failed", "error", err)
	}
}

func (h *handlers) registerInboundRoutes(v1 *gin.RouterGroup) {
	v1.POST("/inbound", need(apikey.Inbound), h.acceptInbound)
	v1.GET("/inbound", need(apikey.Read), h.listInbound)
	v1.GET("/inbound/:id", need(apikey.Read), h.getInbound)
	v1.GET("/inbound/:id/raw", need(apikey.Read), h.getInboundRaw)
	v1.GET("/inbound/:id/attachments/:part", need(apikey.Read), h.getInboundAttachment)
	v1.POST("/inbound/reprocess", need(apikey.Admin), h.bulkReprocessInbound)
	v1.POST("/inbound/:id/reprocess", need(apikey.Admin), h.reprocessInbound)
}
