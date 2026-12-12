package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/store"
)

// preferencesRequest carries the partial update: a nil field keeps its
// current value, so PUT merges instead of replacing the whole object.
type preferencesRequest struct {
	Theme    *string `json:"theme"`
	Density  *string `json:"density"`
	Timezone *string `json:"timezone"`
}

func preferencesJSON(p store.UserPreferences) gin.H {
	return gin.H{"theme": p.Theme, "density": p.Density, "timezone": p.Timezone}
}

func (h *handlers) getPreferences(c *gin.Context) {
	prefs, err := h.store.GetUserPreferences(c.Request.Context(), userOf(c).ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your preferences. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, preferencesJSON(prefs))
}

func (h *handlers) updatePreferences(c *gin.Context) {
	var req preferencesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	current, err := h.store.GetUserPreferences(c.Request.Context(), userOf(c).ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your preferences. Try again shortly.")
		return
	}
	if req.Theme != nil {
		switch *req.Theme {
		case "system", "light", "dark":
			current.Theme = *req.Theme
		default:
			fail(c, http.StatusBadRequest, "invalid_request", "theme must be system, light or dark.")
			return
		}
	}
	if req.Density != nil {
		switch *req.Density {
		case "comfortable", "compact":
			current.Density = *req.Density
		default:
			fail(c, http.StatusBadRequest, "invalid_request", "density must be comfortable or compact.")
			return
		}
	}
	if req.Timezone != nil {
		tz := *req.Timezone
		if tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				fail(c, http.StatusBadRequest, "invalid_request", "timezone must be an IANA name such as Europe/Prague, or empty.")
				return
			}
		}
		current.Timezone = tz
	}
	if err := h.store.SetUserPreferences(c.Request.Context(), userOf(c).ID, current); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save your preferences. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, preferencesJSON(current))
}
