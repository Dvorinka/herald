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
	return gin.H{"id": m.ID, "status": m.Status, "from": from, "to": m.To, "cc": m.Cc,
		"recipients": m.EnvelopeRecipients, "subject": subject, "date": date,
		"size_bytes": m.SizeBytes, "received_at": m.ReceivedAt.UTC()}
}

func inboundDetail(m store.InboundMessage) gin.H {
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
	out["sha256"] = hex.EncodeToString(m.SHA256)
	out["auth"] = gin.H{"spf": "none", "dkim": "none", "dmarc": "none"}
	out["parts"] = []gin.H{}
	out["headers"] = headers
	out["route"] = nil
	if m.ParseError != nil {
		out["error"] = gin.H{"code": "parse_failed", "message": *m.ParseError, "part": nil}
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
	out := gin.H{"id": m.ID, "duplicate": duplicate}
	if m.DuplicateOf != nil {
		out["duplicate_of"] = *m.DuplicateOf
	}
	c.JSON(http.StatusAccepted, out)
}

func (h *handlers) listInbound(c *gin.Context) {
	msgs, next, err := h.store.ListInbound(c.Request.Context(), keyOf(c).ProjectID, c.Query("status"), c.Query("cursor"), pageLimit(c))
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
	c.JSON(http.StatusOK, inboundDetail(m))
}

func (h *handlers) getInboundRaw(c *gin.Context) {
	raw, err := h.store.GetInboundRaw(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound message with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get inbound raw", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the raw message. Try again shortly.")
		return
	}
	c.Data(http.StatusOK, "message/rfc822", raw)
}

// reprocessMessage reparses one stored message from its raw bytes and
// returns its updated row. Shared by the single and bulk endpoints.
func (h *handlers) reprocessMessage(ctx context.Context, projectID string, m store.InboundMessage) (store.InboundMessage, error) {
	raw, err := h.store.GetInboundRaw(ctx, projectID, m.ID)
	if err != nil {
		return store.InboundMessage{}, err
	}
	if m.Status == "duplicate" || m.DuplicateOf != nil {
		err = h.store.CompleteDuplicateParse(ctx, m.ID, inbound.Parse(raw))
	} else {
		err = h.store.CompleteInboundParse(ctx, m.ID, inbound.Parse(raw))
	}
	if err != nil {
		return store.InboundMessage{}, err
	}
	return h.store.GetInbound(ctx, projectID, m.ID)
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
	updated, err := h.reprocessMessage(c.Request.Context(), projectID, m)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "reprocess inbound", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not reparse the message. Try again shortly.")
		return
	}
	c.JSON(http.StatusAccepted, inboundSummary(updated))
}

const maxBulkReprocess = 100

var inboundStatuses = map[string]bool{"received": true, "parsed": true, "duplicate": true, "routed": true, "failed": true}

type bulkReprocessRequest struct {
	Status string `json:"status"`
}

// bulkReprocessInbound reparses the oldest matching messages after a parser
// fix. Each message completes in its own transaction, so a failure partway
// leaves the already-reprocessed messages done and reports 503.
func (h *handlers) bulkReprocessInbound(c *gin.Context) {
	var req bulkReprocessRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	status := req.Status
	if status == "" {
		status = "failed"
	}
	if !inboundStatuses[status] {
		fail(c, http.StatusBadRequest, "invalid_filter", "status must be one of received, parsed, duplicate, routed, failed.")
		return
	}
	projectID := keyOf(c).ProjectID
	msgs, matched, err := h.store.ListInboundForReprocess(c.Request.Context(), projectID, status, maxBulkReprocess)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list inbound for reprocess", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list matching inbound mail. Try again shortly.")
		return
	}
	results := []gin.H{}
	for _, m := range msgs {
		updated, err := h.reprocessMessage(c.Request.Context(), projectID, m)
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "bulk reprocess inbound", "error", err, "inbound_id", m.ID)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not reprocess every matching message. Messages already reprocessed stay reprocessed; try again.")
			return
		}
		results = append(results, inboundSummary(updated))
	}
	c.JSON(http.StatusAccepted, gin.H{"matched": matched, "reprocessed": len(results), "results": results})
}

func (h *handlers) registerInboundRoutes(v1 *gin.RouterGroup) {
	v1.POST("/inbound", need(apikey.Inbound), h.acceptInbound)
	v1.GET("/inbound", need(apikey.Read), h.listInbound)
	v1.GET("/inbound/:id", need(apikey.Read), h.getInbound)
	v1.GET("/inbound/:id/raw", need(apikey.Read), h.getInboundRaw)
	v1.POST("/inbound/reprocess", need(apikey.Admin), h.bulkReprocessInbound)
	v1.POST("/inbound/:id/reprocess", need(apikey.Admin), h.reprocessInbound)
}
