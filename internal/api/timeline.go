package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/store"
)

func timelineItemJSON(item store.TimelineItem) gin.H {
	out := gin.H{"kind": item.Kind, "id": item.ID, "occurred_at": item.OccurredAt}
	switch item.Kind {
	case "event":
		data := item.Data
		if data == nil {
			data = map[string]any{}
		}
		out["type"] = item.Type
		out["data"] = data
	case "email":
		out["sender"] = item.Sender
		out["subject"] = item.Subject
		out["status"] = item.Status
	}
	return out
}

func (h *handlers) getContactTimeline(c *gin.Context) {
	items, next, err := h.store.ListContactTimeline(c.Request.Context(), keyOf(c).ProjectID,
		c.Param("id"), c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is not a timeline cursor for this list.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the timeline. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, timelineItemJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}
