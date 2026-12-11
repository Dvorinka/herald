package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

func eventJSON(e store.Event) gin.H {
	out := gin.H{"id": e.ID, "type": e.Type, "subject_id": e.SubjectID, "created_at": e.CreatedAt}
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

func (h *handlers) registerEventRoutes(v1 *gin.RouterGroup) {
	v1.GET("/events", need(apikey.Read), h.listEvents)
}
