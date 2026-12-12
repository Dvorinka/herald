package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var eventTypes = map[string]bool{
	"email.scheduled": true, "email.queued": true, "email.attempted": true,
	"email.suppression_checked": true, "email.sent": true, "email.delayed": true,
	"email.delivered": true, "email.bounced": true, "email.complained": true,
	"email.failed": true, "email.suppressed": true, "email.canceled": true,
	"inbound.received": true, "inbound.stored": true, "inbound.duplicate": true,
	"inbound.failed": true, "inbound.routed": true, "inbound.route_failed": true,
	"domain.verified": true, "domain.failed": true, "domain.degraded": true,
	"webhook.test": true, "webhook.endpoint_disabled": true,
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
	return out
}

func (h *handlers) listEvents(c *gin.Context) {
	if t := c.Query("type"); t != "" && !eventTypes[t] {
		fail(c, http.StatusBadRequest, "invalid_filter", "That event type is not in the catalog.")
		return
	}
	events, next, err := h.store.ListEvents(c.Request.Context(), keyOf(c).ProjectID, c.Query("subject_id"), c.Query("type"), c.Query("cursor"), pageLimit(c))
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

func (h *handlers) registerEventRoutes(v1 *gin.RouterGroup) {
	v1.GET("/events", need(apikey.Read), h.listEvents)
	v1.GET("/events/:id", need(apikey.Read), h.getEvent)
}
