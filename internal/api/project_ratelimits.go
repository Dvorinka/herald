package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

// Per-project rate-limit overrides over the instance env sizes. Both fields
// are full-replace: absent or null clears the override back to the instance
// default, 0 disables that bucket for the project.

type projectRateLimitsRequest struct {
	KeyPerMinute     *int `json:"key_per_minute"`
	ProjectPerMinute *int `json:"project_per_minute"`
}

func projectRateLimitsJSON(l store.ProjectRateLimits) gin.H {
	return gin.H{
		"slug":               l.Slug,
		"key_per_minute":     l.KeyPerMinute,
		"project_per_minute": l.ProjectPerMinute,
	}
}

func (h *handlers) getProjectRateLimits(c *gin.Context) {
	if !callerCanAdministerProject(c, c.Param("slug")) {
		return
	}
	limits, err := h.store.GetProjectRateLimits(c.Request.Context(), c.Param("slug"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no project with that slug.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the project rate limits. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, projectRateLimitsJSON(limits))
}

func (h *handlers) setProjectRateLimits(c *gin.Context) {
	if !callerCanAdministerProject(c, c.Param("slug")) {
		return
	}
	var req projectRateLimitsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid rate-limit JSON.")
		return
	}
	if (req.KeyPerMinute != nil && *req.KeyPerMinute < 0) || (req.ProjectPerMinute != nil && *req.ProjectPerMinute < 0) {
		fail(c, http.StatusBadRequest, "invalid_request", "key_per_minute and project_per_minute must be null or greater than or equal to 0.")
		return
	}
	limits, err := h.store.SetProjectRateLimits(c.Request.Context(), c.Param("slug"), req.KeyPerMinute, req.ProjectPerMinute, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no project with that slug.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not set the project rate limits. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, projectRateLimitsJSON(limits))
}

func (h *handlers) registerProjectRateLimitRoutes(v1 *gin.RouterGroup) {
	v1.GET("/projects/:slug/rate-limits", need(apikey.ProjectsAdmin), h.getProjectRateLimits)
	v1.PUT("/projects/:slug/rate-limits", needLiveKey(), need(apikey.ProjectsAdmin), h.setProjectRateLimits)
}
