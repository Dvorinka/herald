package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var eventTypes = map[string]bool{
	"email.scheduled": true, "email.queued": true, "email.attempted": true,
	"email.suppression_checked": true, "email.sent": true, "email.delayed": true,
	"email.delivered": true, "email.bounced": true, "email.complained": true,
	"email.failed": true, "email.suppressed": true, "email.test": true, "email.canceled": true,
	"email.opened": true, "email.clicked": true, "email.replied": true,
	"sms.clicked": true, "push.clicked": true,
	"inbound.received": true, "inbound.stored": true, "inbound.duplicate": true,
	"inbound.failed": true, "inbound.routed": true, "inbound.route_failed": true,
	"domain.verified": true, "domain.failed": true, "domain.degraded": true,
	"webhook.test": true, "webhook.endpoint_disabled": true,
	"sms.queued": true, "sms.scheduled": true, "sms.sent": true, "sms.delivered": true,
	"sms.read": true, "sms.delivery_unknown": true, "sms.failed": true, "sms.suppressed": true, "sms.canceled": true,
	"sms.opted_out": true, "sms.opted_in": true, "sms.received": true,
	"contact.created": true, "contact.updated": true, "contact.deleted": true, "contact.erased": true,
	"contact.subscribed": true, "contact.unsubscribed": true, "contact.consent_recorded": true,
	"broadcast.started": true, "broadcast.completed": true, "broadcast.paused": true,
	"member.invited": true, "member.invite_revoked": true, "member.joined": true,
	"member.role_changed": true, "member.removed": true,
	"apikey.created": true, "apikey.revoked": true,
	"project.created": true, "project.updated": true,
	"domain.created": true, "domain.updated": true, "domain.deleted": true, "domain.provider_changed": true,
	"inbound_source.created": true, "inbound_source.updated": true, "inbound_source.deleted": true, "inbound_source.token_rotated": true,
	"webhook_endpoint.created": true, "webhook_endpoint.updated": true, "webhook_endpoint.deleted": true, "webhook_endpoint.secret_rotated": true,
	"provider.created": true, "provider.updated": true, "provider.deleted": true,
	"settings.retention_changed": true, "settings.tracking_changed": true,
	"settings.rate_limits_changed": true, "settings.alert_thresholds_changed": true,
	"settings.campaigns_changed":    true,
	"settings.usage_limits_changed": true,
	"settings.security_changed":     true,
	"settings.instance_updated":     true,
	"settings.instance_unset":       true,
	"verification.created":          true, "verification.verified": true,
	"verification.failed": true, "verification.expired": true, "verification.canceled": true,
	"voice.queued": true, "voice.scheduled": true, "voice.dialing": true, "voice.ringing": true,
	"voice.in_progress": true, "voice.completed": true, "voice.busy": true, "voice.no_answer": true,
	"voice.failed": true, "voice.suppressed": true, "voice.canceled": true, "voice.inbound": true,
	"voice.test":           true,
	"voice_sender.created": true, "voice_sender.updated": true, "voice_sender.deleted": true,
}

// eventTypeNamespaces are the catalog-closed system prefixes: an exact type
// under one must be in eventTypes. Custom app event types (user.*, invoice.*)
// stay open, and a prefix.* filter passes for any namespace, matching the
// store's starts_with semantics; only an unknown exact system type is a 400.
var eventTypeNamespaces = map[string]bool{
	"email": true, "inbound": true, "domain": true, "webhook": true,
	"contact": true, "broadcast": true, "member": true,
	"apikey": true, "project": true, "inbound_source": true,
	"webhook_endpoint": true, "provider": true, "settings": true,
	"verification": true, "sms": true, "voice": true, "voice_sender": true,
}

func validEventTypeFilter(t string) bool {
	if t == "" {
		return true
	}
	if strings.HasSuffix(t, ".*") {
		return !strings.Contains(strings.TrimSuffix(t, ".*"), ".")
	}
	if eventTypes[t] {
		return true
	}
	ns, _, found := strings.Cut(t, ".")
	return found && !eventTypeNamespaces[ns]
}

func eventJSON(e store.Event) gin.H {
	out := gin.H{"id": e.ID, "type": e.Type, "subject_type": e.SubjectType, "subject_id": e.SubjectID, "created_at": e.CreatedAt}
	if v, ok := e.Data["detail"].(string); ok {
		out["detail"] = v
	} else {
		out["detail"] = nil
	}
	if v, ok := e.Data["response"].(string); ok {
		out["response"] = v
	} else {
		out["response"] = nil
	}
	out["actor_api_key_id"] = e.ActorAPIKeyID
	out["actor_api_key_name"] = e.ActorAPIKeyName
	out["actor_user_id"] = e.ActorUserID
	out["actor_user_name"] = e.ActorUserName
	out["actor_ip"] = e.ActorIP
	return out
}

func (h *handlers) listEvents(c *gin.Context) {
	if !validEventTypeFilter(c.Query("type")) {
		fail(c, http.StatusBadRequest, "invalid_filter", "That event type is not in the catalog.")
		return
	}
	mode := c.Query("mode")
	if mode != "" && mode != string(apikey.Live) && mode != string(apikey.Test) {
		fail(c, http.StatusBadRequest, "invalid_filter", "mode must be live or test.")
		return
	}
	events, next, err := h.store.ListEventsMode(c.Request.Context(), keyOf(c).ProjectID, c.Query("subject_id"), c.Query("type"), mode, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list events. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, e := range events {
		data = append(data, eventJSON(e))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getEvent(c *gin.Context) {
	e, err := h.store.GetEvent(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no event with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the event. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, eventJSON(e))
}

// streamEvents tails the project event log over Server-Sent Events. Each
// frame is `id:` + the event type as the SSE event name + one `data:` line
// holding the same JSON row listEvents returns, so a client filters frames
// by type exactly like the paged list. No `after` means live-only: the
// handler snapshots the newest id first, so connecting never replays
// history. A client that drops reconnects with `after` set to its last
// frame id and the missed events replay oldest first. Polling the log
// every 500 ms keeps the stream correct across replicas with no broker
// (ROADMAP §4.9); a heartbeat comment every 15 s idle keeps proxies and
// the dashboard's Live indicator honest.
func (h *handlers) streamEvents(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	subjectID, typ := c.Query("subject_id"), c.Query("type")
	if !validEventTypeFilter(typ) {
		fail(c, http.StatusBadRequest, "invalid_filter", "That event type is not in the catalog.")
		return
	}
	after := c.Query("after")
	if after != "" {
		// Validate before any header is sent, so a bogus resume cursor is
		// the usual 400, not a stream that dies immediately.
		if _, err := h.store.ListEventsAfter(ctx, projectID, subjectID, typ, after, 1); err != nil {
			if errors.Is(err, store.ErrInvalidCursor) {
				fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
				return
			}
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not stream events. Try again shortly.")
			return
		}
	} else {
		latest, err := h.store.LatestEventID(ctx, projectID)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not stream events. Try again shortly.")
			return
		}
		after = latest
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		fail(c, http.StatusServiceUnavailable, "unavailable", "This connection cannot stream. Try again shortly.")
		return
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	write := func(frame string) bool {
		if _, err := fmt.Fprint(c.Writer, frame); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	if !write(": connected\n\n") {
		return
	}
	lastWrite := time.Now()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for {
			batch, err := h.store.ListEventsAfter(ctx, projectID, subjectID, typ, after, 100)
			if err != nil {
				// The client reconnects with its last id; log and end.
				h.log.WarnContext(ctx, "event stream poll failed", "error", err)
				return
			}
			if len(batch) == 0 {
				break
			}
			for _, e := range batch {
				raw, err := json.Marshal(eventJSON(e))
				if err != nil {
					h.log.WarnContext(ctx, "event stream marshal failed", "error", err)
					return
				}
				if !write(fmt.Sprintf("id: %s\nevent: %s\ndata: %s\n\n", e.ID, e.Type, raw)) {
					return
				}
				after = e.ID
			}
			lastWrite = time.Now()
			if len(batch) < 100 {
				break
			}
		}
		if time.Since(lastWrite) >= 15*time.Second && !write(": heartbeat\n\n") {
			return
		}
	}
}

func (h *handlers) listEventDeliveries(c *gin.Context) {
	ds, next, err := h.store.ListWebhookDeliveriesByEvent(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no event with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list webhook deliveries. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, d := range ds {
		data = append(data, deliveryJSON(d))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) registerEventRoutes(v1 *gin.RouterGroup) {
	v1.GET("/events", need(apikey.EventsRead), h.listEvents)
	v1.GET("/events/stream", need(apikey.EventsRead), h.streamEvents)
	v1.GET("/events/:id", need(apikey.EventsRead), h.getEvent)
	v1.GET("/events/:id/deliveries", need(apikey.EventsRead), h.listEventDeliveries)
}
