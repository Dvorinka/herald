package api

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var projectSlugShape = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type createProjectRequest struct {
	Slug   string   `json:"slug"`
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

type updateProjectRequest struct {
	Name string `json:"name"`
}

func projectJSON(p store.Project) gin.H {
	return gin.H{"id": p.ID, "slug": p.Slug, "name": p.Name, "created_at": p.CreatedAt}
}

func validProjectName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 120
}

func (h *handlers) listProjects(c *gin.Context) {
	projects, err := h.store.ListProjects(c.Request.Context())
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list projects. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, p := range projects {
		data = append(data, projectJSON(p))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) createProject(c *gin.Context) {
	var req createProjectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid project JSON.")
		return
	}
	scopes := []apikey.Scope{apikey.Admin}
	if len(req.Scopes) > 0 {
		var ok bool
		scopes, ok = validScopes(req.Scopes)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "scopes must contain at least one valid scope.")
			return
		}
	}
	if !projectSlugShape.MatchString(req.Slug) || !validProjectName(req.Name) {
		fail(c, http.StatusBadRequest, "invalid_request", "slug must be lowercase letters, digits and hyphens, and name is required.")
		return
	}
	p, k, plain, err := h.store.CreateProject(c.Request.Context(), req.Slug, strings.TrimSpace(req.Name), scopes)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "already_exists", "A project with that slug already exists.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the project. Try again shortly.")
		return
	}
	key := apiKeyJSON(k)
	key["key"] = plain
	c.JSON(http.StatusCreated, gin.H{"project": projectJSON(p), "api_key": key})
}

func (h *handlers) getProject(c *gin.Context) {
	p, err := h.store.GetProject(c.Request.Context(), c.Param("slug"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no project with that slug.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the project. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, projectJSON(p))
}

func (h *handlers) updateProject(c *gin.Context) {
	var req updateProjectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid project JSON.")
		return
	}
	if !validProjectName(req.Name) {
		fail(c, http.StatusBadRequest, "invalid_request", "name is required.")
		return
	}
	p, err := h.store.RenameProject(c.Request.Context(), c.Param("slug"), strings.TrimSpace(req.Name))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no project with that slug.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not rename the project. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, projectJSON(p))
}

func (h *handlers) deleteProject(c *gin.Context) {
	slug := c.Param("slug")
	if slug == keyOf(c).ProjectSlug {
		fail(c, http.StatusBadRequest, "cannot_delete_current_project", "Use a key from another project to delete this one.")
		return
	}
	n, err := h.store.CountProjects(c.Request.Context())
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load projects. Try again shortly.")
		return
	}
	if n <= 1 {
		fail(c, http.StatusBadRequest, "cannot_delete_last_project", "The instance's last project cannot be deleted.")
		return
	}
	if err := h.store.DeleteProject(c.Request.Context(), slug); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no project with that slug.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the project. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerProjectRoutes(v1 *gin.RouterGroup) {
	v1.GET("/projects", need(apikey.Admin), h.listProjects)
	v1.POST("/projects", need(apikey.Admin), h.createProject)
	v1.GET("/projects/:slug", need(apikey.Admin), h.getProject)
	v1.PATCH("/projects/:slug", need(apikey.Admin), h.updateProject)
	v1.DELETE("/projects/:slug", need(apikey.Admin), h.deleteProject)
}
