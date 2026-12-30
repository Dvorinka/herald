package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/store"
)

func resendBroadcastStatus(status string) string {
	switch status {
	case "draft":
		return "draft"
	case "scheduled":
		return "scheduled"
	case "sending", "paused":
		return "queued"
	case "completed":
		return "sent"
	case "canceled":
		return "canceled"
	default:
		return status
	}
}

// resendBroadcastAudience maps herald's segment/topic target onto Resend's
// segment_id/audience_id (which share a value) and topic_id. A topic-only
// broadcast reports its topic id in all three fields.
func resendBroadcastAudience(b store.Broadcast) (segment, audience, topic *string) {
	if b.SegmentID != nil {
		segment = b.SegmentID
	} else if b.TopicID != nil {
		segment = b.TopicID
	}
	audience = segment
	topic = b.TopicID
	return segment, audience, topic
}

func resendBroadcastSentAt(b store.Broadcast) any {
	if b.Status == "completed" {
		return b.UpdatedAt
	}
	return nil
}

func resendBroadcastJSON(b store.Broadcast, t store.Template) gin.H {
	seg, aud, topic := resendBroadcastAudience(b)
	return gin.H{
		"object": "broadcast", "id": b.ID, "name": b.Name,
		"audience_id": nullablePtr(aud), "segment_id": nullablePtr(seg),
		"from": b.From, "subject": t.Subject, "reply_to": nil, "preview_text": nil,
		"html": t.HTML, "text": t.Text,
		"status":     resendBroadcastStatus(b.Status),
		"created_at": b.CreatedAt, "scheduled_at": nullableTime(b.ScheduledAt),
		"sent_at":  resendBroadcastSentAt(b),
		"topic_id": nullablePtr(topic),
	}
}

func resendBroadcastListItem(b store.Broadcast) gin.H {
	seg, aud, _ := resendBroadcastAudience(b)
	return gin.H{
		"id": b.ID, "name": b.Name,
		"audience_id": nullablePtr(aud), "segment_id": nullablePtr(seg),
		"status":     resendBroadcastStatus(b.Status),
		"created_at": b.CreatedAt, "scheduled_at": nullableTime(b.ScheduledAt),
		"sent_at": resendBroadcastSentAt(b),
	}
}

func resendBroadcastUnsupported(replyTo json.RawMessage, previewText *string, react json.RawMessage) *requestError {
	if resendJSONSet(replyTo) {
		return unsupportedOption("reply_to is not supported on broadcasts; herald templates do not store reply_to.")
	}
	if previewText != nil && strings.TrimSpace(*previewText) != "" {
		return unsupportedOption("preview_text is not supported on broadcasts.")
	}
	if resendJSONSet(react) {
		return unsupportedOption("react is not supported; send html or text.")
	}
	return nil
}

func (h *handlers) resendBroadcastFrom(c *gin.Context, projectID, raw string) (string, *requestError) {
	from, msg := normalizeContactEmail(raw)
	if msg != "" {
		return "", badRequest("invalid_request", "from must be a valid email address.")
	}
	domain := from[strings.LastIndex(from, "@")+1:]
	dom, err := h.store.DomainByName(c.Request.Context(), projectID, domain)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (dom.Status != "verified" || !dom.Sending)) {
		return "", &requestError{status: http.StatusUnprocessableEntity, code: "domain_not_verified", msg: "The from domain must be a verified, sending-enabled domain in this project."}
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend broadcast from domain", "error", err)
		return "", &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not create the broadcast. Try again shortly."}
	}
	return from, nil
}

func (h *handlers) resendBroadcastTarget(c *gin.Context, projectID string, segmentRef, audienceRef, topicRef *string) (segmentID, topicID *string, ok bool) {
	idOf := func(p *string) string {
		if p == nil {
			return ""
		}
		return strings.TrimSpace(*p)
	}
	ref := idOf(segmentRef)
	legacy := idOf(audienceRef)
	if ref != "" && legacy != "" && ref != legacy {
		resendFail(c, http.StatusBadRequest, "invalid_request", "segment_id and audience_id must match.")
		return nil, nil, false
	}
	if ref == "" {
		ref = legacy
	}
	ctx := c.Request.Context()
	if ref != "" {
		if seg, err := h.store.GetSegment(ctx, projectID, ref); err == nil {
			segmentID = &seg.ID
		} else if !errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the segment. Try again shortly.")
			return nil, nil, false
		} else if topic, terr := h.store.GetTopic(ctx, projectID, ref); terr == nil {
			topicID = &topic.ID
		} else if !errors.Is(terr, store.ErrNotFound) {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the audience. Try again shortly.")
			return nil, nil, false
		} else {
			resendFail(c, http.StatusBadRequest, "invalid_request", "segment_id does not name a segment or audience in this project.")
			return nil, nil, false
		}
	}
	if topicRef != nil && strings.TrimSpace(*topicRef) != "" {
		topic, err := h.store.GetTopic(ctx, projectID, strings.TrimSpace(*topicRef))
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusBadRequest, "invalid_request", "topic_id does not exist in this project.")
			return nil, nil, false
		}
		if err != nil {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the topic. Try again shortly.")
			return nil, nil, false
		}
		if topicID != nil && *topicID != topic.ID {
			resendFail(c, http.StatusBadRequest, "invalid_request", "segment_id/audience_id targets a different topic than topic_id.")
			return nil, nil, false
		}
		tid := topic.ID
		topicID = &tid
	}
	if segmentID == nil && topicID == nil {
		resendFail(c, http.StatusBadRequest, "invalid_request", "Give a segment_id/audience_id and/or topic_id audience.")
		return nil, nil, false
	}
	return segmentID, topicID, true
}

func resendBroadcastTemplateName(base string) string {
	name := strings.TrimSpace("Broadcast: " + base)
	if name == "Broadcast:" {
		name = "Broadcast"
	}
	runes := []rune(name)
	if len(runes) > 120 {
		name = string(runes[:120])
	}
	return name
}

func (h *handlers) createResendBroadcastTemplate(c *gin.Context, projectID, baseName, subject string, html, text *string) (store.Template, *requestError) {
	base := []rune(resendBroadcastTemplateName(baseName))
	for i := 1; i <= 100; i++ {
		suffix := ""
		if i > 1 {
			suffix = " (" + strconv.Itoa(i) + ")"
		}
		keep := 120 - utf8.RuneCountInString(suffix)
		name := string(base)
		if len(base) > keep {
			name = string(base[:keep])
		}
		name += suffix
		t, err := h.store.CreateTemplate(c.Request.Context(), projectID, name, subject, html, text, nil)
		if errors.Is(err, store.ErrExists) {
			continue
		}
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "resend broadcast template", "error", err)
			return store.Template{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not create the broadcast. Try again shortly."}
		}
		return t, nil
	}
	return store.Template{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not allocate a template name for the broadcast."}
}

type resendCreateBroadcastRequest struct {
	SegmentID   *string         `json:"segment_id"`
	AudienceID  *string         `json:"audience_id"`
	TopicID     *string         `json:"topic_id"`
	From        string          `json:"from"`
	Subject     string          `json:"subject"`
	HTML        *string         `json:"html"`
	Text        *string         `json:"text"`
	Name        *string         `json:"name"`
	ReplyTo     json.RawMessage `json:"reply_to"`
	PreviewText *string         `json:"preview_text"`
	React       json.RawMessage `json:"react"`
	Send        bool            `json:"send"`
	ScheduledAt *string         `json:"scheduled_at"`
}

func (h *handlers) resendCreateBroadcast(c *gin.Context) {
	var req resendCreateBroadcastRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid broadcast JSON.")
		return
	}
	if rerr := resendBroadcastUnsupported(req.ReplyTo, req.PreviewText, req.React); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	name := "Broadcast"
	if req.Name != nil {
		n, msg := validTopicName(*req.Name)
		if msg != "" {
			resendFail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		name = n
	}
	subject := strings.TrimSpace(req.Subject)
	if !validTemplateSubject(subject) {
		resendFail(c, http.StatusBadRequest, "invalid_request", "subject is required, one line, at most 998 characters.")
		return
	}
	if (req.HTML == nil || *req.HTML == "") && (req.Text == nil || *req.Text == "") {
		resendFail(c, http.StatusBadRequest, "invalid_request", "html or text is required.")
		return
	}
	if templatePartTooLarge(req.HTML, req.Text) {
		resendFail(c, http.StatusBadRequest, "invalid_request", "html and text may each be at most 1 MiB.")
		return
	}
	if err := render.Validate(&subject, req.HTML, req.Text); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_template", "The subject or a body contains a malformed {{placeholder}}.")
		return
	}
	projectID := keyOf(c).ProjectID
	var scheduledAt *time.Time
	if req.ScheduledAt != nil && strings.TrimSpace(*req.ScheduledAt) != "" {
		if !req.Send {
			resendFail(c, http.StatusBadRequest, "invalid_request", "scheduled_at requires send: true.")
			return
		}
		at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*req.ScheduledAt))
		if err != nil || !at.After(time.Now()) {
			resendFail(c, http.StatusBadRequest, "invalid_request", "scheduled_at must be a future RFC 3339 timestamp.")
			return
		}
		utc := at.UTC()
		scheduledAt = &utc
	}
	from, rerr := h.resendBroadcastFrom(c, projectID, req.From)
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	segmentID, topicID, ok := h.resendBroadcastTarget(c, projectID, req.SegmentID, req.AudienceID, req.TopicID)
	if !ok {
		return
	}
	tpl, rerr := h.createResendBroadcastTemplate(c, projectID, name, subject, req.HTML, req.Text)
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	warning := ""
	if segmentID != nil {
		seg, err := h.store.GetSegment(c.Request.Context(), projectID, *segmentID)
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "resend broadcast segment", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the broadcast. Try again shortly.")
			return
		}
		prev, err := h.store.MaxBroadcastRecipientsForSegment(c.Request.Context(), projectID, *segmentID)
		if err != nil {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the broadcast. Try again shortly.")
			return
		}
		if prev > 0 && seg.ContactCount > 2*prev {
			warning = "Segment audience grew sharply: " + strconv.Itoa(prev) + " recipients on the largest previous broadcast, " + strconv.Itoa(seg.ContactCount) + " contacts match now."
		}
	}
	b, err := h.store.CreateBroadcast(c.Request.Context(), projectID, name, tpl.ID, from, segmentID, topicID, scheduledAt, warning)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend create broadcast", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the broadcast. Try again shortly.")
		return
	}
	if req.Send && scheduledAt == nil {
		if rerr := h.campaignGate(c.Request.Context(), projectID, b.ID, "start"); rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		started, _, err := h.store.TransitionBroadcast(c.Request.Context(), projectID, b.ID, "start", actorOf(c))
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "resend start broadcast", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not start the broadcast. Try again shortly.")
			return
		}
		b = started
	}
	c.JSON(http.StatusCreated, gin.H{"object": "broadcast", "id": b.ID})
}

func (h *handlers) resendListBroadcasts(c *gin.Context) {
	limit, ok := resendLimit(c)
	if !ok {
		return
	}
	items, _, err := h.store.ListBroadcasts(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list broadcasts. Try again shortly.")
		return
	}
	page, hasMore, rerr := resendPage(items, func(b store.Broadcast) string { return b.ID }, limit, c.Query("after"), c.Query("before"))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	data := []gin.H{}
	for _, b := range page {
		data = append(data, resendBroadcastListItem(b))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": hasMore, "data": data})
}

func (h *handlers) resendGetBroadcast(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	b, _, err := h.store.GetBroadcast(ctx, projectID, c.Param("broadcast_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the broadcast. Try again shortly.")
		return
	}
	tpl, err := h.store.GetTemplate(ctx, projectID, b.TemplateID)
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "The broadcast's template no longer exists.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the broadcast. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, resendBroadcastJSON(b, tpl))
}

type resendUpdateBroadcastRequest struct {
	SegmentID   *string         `json:"segment_id"`
	AudienceID  *string         `json:"audience_id"`
	TopicID     json.RawMessage `json:"topic_id"`
	From        *string         `json:"from"`
	Subject     *string         `json:"subject"`
	HTML        *string         `json:"html"`
	Text        *string         `json:"text"`
	Name        *string         `json:"name"`
	ReplyTo     json.RawMessage `json:"reply_to"`
	PreviewText *string         `json:"preview_text"`
	React       json.RawMessage `json:"react"`
}

func (h *handlers) resendUpdateBroadcast(c *gin.Context) {
	var req resendUpdateBroadcastRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid broadcast JSON.")
		return
	}
	if rerr := resendBroadcastUnsupported(req.ReplyTo, req.PreviewText, req.React); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	topicSet := len(bytes.TrimSpace(req.TopicID)) > 0
	hasContent := req.Subject != nil || req.HTML != nil || req.Text != nil
	hasTarget := req.SegmentID != nil || req.AudienceID != nil || topicSet
	hasNonName := hasContent || hasTarget || req.From != nil
	if req.Name == nil && !hasNonName {
		resendFail(c, http.StatusBadRequest, "invalid_request", "Send at least one broadcast field to update.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	b, _, err := h.store.GetBroadcast(ctx, projectID, c.Param("broadcast_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the broadcast. Try again shortly.")
		return
	}
	if hasNonName && b.Status != "draft" && b.Status != "scheduled" {
		resendFail(c, http.StatusConflict, "broadcast_not_editable", "Only a draft or scheduled broadcast can have its content, audience or sender changed.")
		return
	}
	patch := store.BroadcastPatch{}
	if req.Name != nil {
		name, msg := validTopicName(*req.Name)
		if msg != "" {
			resendFail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		patch.Name = &name
	}
	if req.From != nil {
		from, rerr := h.resendBroadcastFrom(c, projectID, *req.From)
		if rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		patch.From = &from
	}
	if hasTarget {
		newSeg, newTopic := b.SegmentID, b.TopicID
		var refSeg, refAud *string
		if req.SegmentID != nil || req.AudienceID != nil {
			refSeg, refAud = req.SegmentID, req.AudienceID
		}
		if refSeg != nil || refAud != nil {
			resolvedSeg, resolvedTopic, ok := h.resendBroadcastTarget(c, projectID, refSeg, refAud, nil)
			if !ok {
				return
			}
			if resolvedSeg != nil {
				newSeg = resolvedSeg
				if b.SegmentID == nil && !topicSet {
					// Replacing a topic-only target: clear the old topic.
					newTopic = nil
				}
			} else {
				newSeg = nil
				newTopic = resolvedTopic
			}
		}
		if topicSet {
			raw := bytes.TrimSpace(req.TopicID)
			if bytes.Equal(raw, []byte("null")) {
				newTopic = nil
			} else {
				var tid string
				if err := json.Unmarshal(raw, &tid); err != nil {
					resendFail(c, http.StatusBadRequest, "invalid_request", "topic_id must be a string or null.")
					return
				}
				tid = strings.TrimSpace(tid)
				if tid == "" {
					newTopic = nil
				} else {
					topic, err := h.store.GetTopic(ctx, projectID, tid)
					if errors.Is(err, store.ErrNotFound) {
						resendFail(c, http.StatusBadRequest, "invalid_request", "topic_id does not exist in this project.")
						return
					}
					if err != nil {
						resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the topic. Try again shortly.")
						return
					}
					newTopic = &topic.ID
				}
			}
		}
		if newSeg == nil && newTopic == nil {
			resendFail(c, http.StatusBadRequest, "invalid_request", "A broadcast needs a segment_id/audience_id or topic_id.")
			return
		}
		patch.SetSegment, patch.SegmentID = true, newSeg
		patch.SetTopic, patch.TopicID = true, newTopic
	}
	if hasContent {
		var subjectPtr *string
		if req.Subject != nil {
			subject := strings.TrimSpace(*req.Subject)
			if !validTemplateSubject(subject) {
				resendFail(c, http.StatusBadRequest, "invalid_request", "subject must be one line, at most 998 characters, and not empty.")
				return
			}
			subjectPtr = &subject
		}
		if templatePartTooLarge(req.HTML, req.Text) {
			resendFail(c, http.StatusBadRequest, "invalid_request", "html and text may each be at most 1 MiB.")
			return
		}
		if err := render.Validate(subjectPtr, req.HTML, req.Text); err != nil {
			resendFail(c, http.StatusBadRequest, "invalid_template", "The subject or a body contains a malformed {{placeholder}}.")
			return
		}
		blocks := store.BlocksPatch{}
		if req.HTML != nil || req.Text != nil {
			blocks = store.BlocksPatch{Set: true}
		}
		if _, err := h.store.UpdateTemplateNamed(ctx, projectID, b.TemplateID, nil, subjectPtr, req.HTML, req.Text, blocks); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				resendFail(c, http.StatusNotFound, "not_found", "The broadcast's template no longer exists.")
				return
			}
			if errors.Is(err, store.ErrInvalidTemplate) {
				resendFail(c, http.StatusBadRequest, "invalid_template", "Send html or text; the template cannot be left without a body.")
				return
			}
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the broadcast. Try again shortly.")
			return
		}
	}
	updated, _, err := h.store.UpdateBroadcast(ctx, projectID, b.ID, patch)
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the broadcast. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "broadcast", "id": updated.ID})
}

func (h *handlers) resendDeleteBroadcast(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	id := c.Param("broadcast_id")
	b, _, err := h.store.GetBroadcast(ctx, projectID, id)
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the broadcast. Try again shortly.")
		return
	}
	if b.Status != "draft" && b.Status != "scheduled" {
		resendFail(c, http.StatusConflict, "broadcast_not_deletable", "Only a draft or scheduled broadcast can be deleted.")
		return
	}
	if err := h.store.DeleteBroadcast(ctx, projectID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
			return
		}
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the broadcast. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "broadcast", "id": id, "deleted": true})
}

type resendSendBroadcastRequest struct {
	ScheduledAt *string `json:"scheduled_at"`
}

func (h *handlers) resendSendBroadcast(c *gin.Context) {
	var req resendSendBroadcastRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid broadcast send JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	id := c.Param("broadcast_id")
	if req.ScheduledAt != nil && strings.TrimSpace(*req.ScheduledAt) != "" {
		at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*req.ScheduledAt))
		if err != nil || !at.After(time.Now()) {
			resendFail(c, http.StatusBadRequest, "invalid_request", "scheduled_at must be a future RFC 3339 timestamp.")
			return
		}
		b, _, err := h.store.ScheduleBroadcast(ctx, projectID, id, at)
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
			return
		}
		if errors.Is(err, store.ErrBroadcastState) {
			resendFail(c, http.StatusConflict, "broadcast_state_conflict", "Only a draft or scheduled broadcast can be scheduled.")
			return
		}
		if err != nil {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not schedule the broadcast. Try again shortly.")
			return
		}
		c.JSON(http.StatusOK, gin.H{"id": b.ID})
		return
	}
	if rerr := h.campaignGate(ctx, projectID, id, "start"); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	b, _, err := h.store.TransitionBroadcast(ctx, projectID, id, "start", actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrBroadcastState) {
		resendFail(c, http.StatusConflict, "broadcast_state_conflict", "That broadcast cannot be sent from its current status.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not send the broadcast. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": b.ID})
}

func (h *handlers) registerResendBroadcastRoutes(g *gin.RouterGroup) {
	g.GET("/broadcasts", needWith(apikey.BroadcastsRead, resendFail), h.resendListBroadcasts)
	g.POST("/broadcasts", needLiveKeyWith(resendFail), needWith(apikey.BroadcastsWrite, resendFail), h.resendCreateBroadcast)
	g.GET("/broadcasts/:broadcast_id", needWith(apikey.BroadcastsRead, resendFail), h.resendGetBroadcast)
	g.PATCH("/broadcasts/:broadcast_id", needLiveKeyWith(resendFail), needWith(apikey.BroadcastsWrite, resendFail), h.resendUpdateBroadcast)
	g.DELETE("/broadcasts/:broadcast_id", needLiveKeyWith(resendFail), needWith(apikey.BroadcastsWrite, resendFail), h.resendDeleteBroadcast)
	g.POST("/broadcasts/:broadcast_id/send", needLiveKeyWith(resendFail), needWith(apikey.BroadcastsWrite, resendFail), h.resendSendBroadcast)
}
