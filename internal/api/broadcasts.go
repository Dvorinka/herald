package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/campaign"
	"github.com/Dvorinka/herald/internal/store"
)

func broadcastJSON(b store.Broadcast, st store.BroadcastStats) gin.H {
	out := gin.H{
		"id": b.ID, "name": b.Name, "template_id": b.TemplateID, "from": b.From,
		"segment_id": nullablePtr(b.SegmentID), "topic_id": nullablePtr(b.TopicID),
		"status": b.Status, "warning": nullablePtr(b.Warning), "scheduled_at": nullableTime(b.ScheduledAt),
		"recipient_count": st.Recipients, "suppressed_count": st.Suppressed,
		"failed_count": st.Failed, "pending_count": st.Pending, "sent_count": st.Sent,
		"delivered_count": st.Delivered, "bounced_count": st.Bounced,
		"complained_count": st.Complained, "unsubscribed_count": st.Unsubscribed,
		"opened_count": st.Opened, "clicked_count": st.Clicked,
		"unique_opened_count": st.UniqueOpened, "unique_clicked_count": st.UniqueClicked,
		"utm": b.UTM, "throttle_per_hour": b.ThrottlePerHour, "pause_reason": nullablePtr(b.PauseReason),
		"created_at": b.CreatedAt, "updated_at": b.UpdatedAt,
	}
	return out
}

func nullablePtr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}

type createBroadcastRequest struct {
	Name        string     `json:"name"`
	TemplateID  string     `json:"template_id"`
	From        string     `json:"from"`
	SegmentID   *string    `json:"segment_id"`
	TopicID     *string    `json:"topic_id"`
	ScheduledAt *time.Time `json:"scheduled_at"`

	UTM             *campaign.UTM `json:"utm"`
	ThrottlePerHour *int          `json:"throttle_per_hour"`
}

func (h *handlers) createBroadcast(c *gin.Context) {
	var req createBroadcastRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid broadcast JSON.")
		return
	}
	name, msg := validTopicName(req.Name)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if req.SegmentID == nil && req.TopicID == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Give a segment_id and/or topic_id audience.")
		return
	}
	if msg := validCampaignExtras(req.UTM, req.ThrottlePerHour); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	// The template must exist in this project.
	if _, err := h.store.GetTemplate(ctx, projectID, req.TemplateID); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusBadRequest, "invalid_request", "template_id does not exist in this project.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the broadcast. Try again shortly.")
		return
	}
	var segment *store.Segment
	if req.SegmentID != nil {
		seg, err := h.store.GetSegment(ctx, projectID, *req.SegmentID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_request", "segment_id does not exist in this project.")
			return
		} else if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the broadcast. Try again shortly.")
			return
		}
		segment = &seg
	}
	if req.TopicID != nil {
		if _, err := h.store.GetTopic(ctx, projectID, *req.TopicID); errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_request", "topic_id does not exist in this project.")
			return
		} else if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the broadcast. Try again shortly.")
			return
		}
	}
	from, ok := h.broadcastFrom(c, req.From)
	if !ok {
		return
	}
	// Spike guardrail: warn when this segment suddenly matches far more
	// contacts than the largest previous broadcast to it reached.
	warning := ""
	if segment != nil {
		prev, err := h.store.MaxBroadcastRecipientsForSegment(ctx, projectID, segment.ID)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the broadcast. Try again shortly.")
			return
		}
		if prev > 0 && segment.ContactCount > 2*prev {
			warning = "Segment audience grew sharply: " + strconv.Itoa(prev) + " recipients on the largest previous broadcast, " + strconv.Itoa(segment.ContactCount) + " contacts match now."
		}
	}
	b, err := h.store.CreateBroadcast(ctx, projectID, name, req.TemplateID, from, req.SegmentID, req.TopicID, req.ScheduledAt, warning,
		store.BroadcastOptions{UTM: req.UTM, ThrottlePerHour: req.ThrottlePerHour})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the broadcast. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, broadcastJSON(b, store.BroadcastStats{}))
}

// broadcastFrom normalizes the sender and requires its domain to be verified
// for sending. It writes the error response itself.
func (h *handlers) broadcastFrom(c *gin.Context, raw string) (string, bool) {
	from, msg := normalizeContactEmail(raw)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", "from must be a valid email address.")
		return "", false
	}
	dom, err := h.store.DomainByName(c.Request.Context(), keyOf(c).ProjectID, from[strings.LastIndex(from, "@")+1:])
	if errors.Is(err, store.ErrNotFound) || (err == nil && (dom.Status != "verified" || !dom.Sending)) {
		fail(c, http.StatusUnprocessableEntity, "domain_not_verified", "The from domain must be a verified, sending-enabled domain in this project.")
		return "", false
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the sender domain. Try again shortly.")
		return "", false
	}
	return from, true
}

func (h *handlers) listBroadcasts(c *gin.Context) {
	items, stats, err := h.store.ListBroadcasts(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list broadcasts. Try again shortly.")
		return
	}
	data := []gin.H{}
	for i := range items {
		data = append(data, broadcastJSON(items[i], stats[i]))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getBroadcast(c *gin.Context) {
	b, st, err := h.store.GetBroadcast(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the broadcast. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, broadcastJSON(b, st))
}

func (h *handlers) broadcastAction(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if action == "start" || action == "resume" {
			if rerr := h.campaignGate(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), action); rerr != nil {
				fail(c, rerr.status, rerr.code, rerr.msg)
				return
			}
		}
		b, st, err := h.store.TransitionBroadcast(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), action, actorOf(c))
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
			return
		}
		if errors.Is(err, store.ErrBroadcastState) {
			fail(c, http.StatusConflict, "broadcast_state_conflict", "That action does not fit the broadcast's current status.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the broadcast. Try again shortly.")
			return
		}
		c.JSON(http.StatusOK, broadcastJSON(b, st))
	}
}

func (h *handlers) registerBroadcastRoutes(v1 *gin.RouterGroup) {
	v1.GET("/broadcasts", need(apikey.BroadcastsRead), h.listBroadcasts)
	v1.POST("/broadcasts", needLiveKey(), need(apikey.BroadcastsWrite), h.createBroadcast)
	v1.GET("/broadcasts/:id", need(apikey.BroadcastsRead), h.getBroadcast)
	v1.PATCH("/broadcasts/:id", needLiveKey(), need(apikey.BroadcastsWrite), h.updateBroadcast)
	// The report renders the message with a real contact's data.
	v1.GET("/broadcasts/:id/preflight", need(apikey.BroadcastsRead), need(apikey.ContactsRead), h.preflightBroadcast)
	v1.GET("/broadcasts/:id/insights", need(apikey.BroadcastsRead), h.getBroadcastInsights)
	v1.POST("/broadcasts/:id/test", needLiveKey(), need(apikey.BroadcastsWrite), h.testBroadcast)
	v1.POST("/broadcasts/:id/start", needLiveKey(), need(apikey.BroadcastsWrite), h.broadcastAction("start"))
	v1.POST("/broadcasts/:id/pause", needLiveKey(), need(apikey.BroadcastsWrite), h.broadcastAction("pause"))
	v1.POST("/broadcasts/:id/resume", needLiveKey(), need(apikey.BroadcastsWrite), h.broadcastAction("resume"))
	v1.POST("/broadcasts/:id/cancel", needLiveKey(), need(apikey.BroadcastsWrite), h.broadcastAction("cancel"))
}
