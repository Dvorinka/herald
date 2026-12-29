package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var projectSlugShape = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// brandColorShape is the only color ever interpolated into the hosted
// pages' stylesheet, so it stays a strict six-digit hex color.
var brandColorShape = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

type createProjectRequest struct {
	Slug   string   `json:"slug"`
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

// updateProjectRequest is decoded from a raw field probe (see updateProject):
// each field distinguishes omitted (leave unchanged), null where allowed,
// and a value.
type updateProjectRequest struct {
	Name              *string // nil when omitted
	DefaultSet        bool
	DefaultProviderID *string // nil when DefaultSet and explicit null (clear)
	BrandColorSet     bool
	BrandColor        *string // nil when BrandColorSet and explicit null (clear)
	BrandNameSet      bool
	BrandName         *string // nil when BrandNameSet and explicit null or empty (clear)
}

func projectJSON(p store.Project) gin.H {
	return gin.H{"id": p.ID, "slug": p.Slug, "name": p.Name,
		"default_provider_id": p.DefaultProviderID, "brand_color": p.BrandColor,
		"brand_name": p.BrandName, "created_at": p.CreatedAt}
}

func membershipsOf(c *gin.Context) []store.Membership {
	v, _ := c.Get(ctxMemberships)
	memberships, _ := v.([]store.Membership)
	return memberships
}

// callerCanAdministerProject applies tenancy after the projects:admin scope check:
// dashboard callers reach only projects they administer, and an API key
// reaches only the project it belongs to. Without this second layer any
// personal workspace owner could mint a key, then rename or delete somebody
// else's project; checking the target membership also stops an owner in one
// project from writing another project where they are only a viewer.
func callerCanAdministerProject(c *gin.Context, slug string) bool {
	if userOf(c).ID != "" {
		for _, m := range membershipsOf(c) {
			if m.ProjectSlug == slug {
				if m.Role != "owner" && m.Role != "admin" {
					fail(c, http.StatusForbidden, "forbidden", "Your membership in that project does not have the admin role.")
					return false
				}
				return true
			}
		}
	} else if keyOf(c).ProjectSlug == slug {
		return true
	}
	fail(c, http.StatusNotFound, "not_found", "There is no project with that slug.")
	return false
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
	allowed := map[string]bool{}
	if userOf(c).ID != "" {
		for _, m := range membershipsOf(c) {
			if m.Role == "owner" || m.Role == "admin" {
				allowed[m.ProjectID] = true
			}
		}
	} else {
		allowed[keyOf(c).ProjectID] = true
	}
	visible := projects[:0]
	for _, p := range projects {
		if allowed[p.ID] {
			visible = append(visible, p)
		}
	}
	projects = visible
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
	if userOf(c).ID == "" {
		if !apikey.CanGrant(keyOf(c).Scopes, scopes) {
			fail(c, http.StatusForbidden, "forbidden", "Your API key cannot grant scopes it does not hold.")
			return
		}
	}
	// A dashboard session creator becomes the new project's owner; an API
	// key creator (userOf empty) gets no membership, as before.
	p, k, plain, err := h.store.CreateProjectWithOwner(c.Request.Context(), req.Slug, strings.TrimSpace(req.Name), scopes, userOf(c).ID, actorOf(c))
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
	if !callerCanAdministerProject(c, c.Param("slug")) {
		return
	}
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

// decodeUpdateProject reads name and default_provider_id as raw fields so
// omitted (leave unchanged), explicit null (clear the default) and a value
// stay distinct, mirroring decodeUpdateDomain.
func decodeUpdateProject(c *gin.Context) (updateProjectRequest, bool) {
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, (1<<20)+1))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid project JSON.")
		return updateProjectRequest{}, false
	}
	if len(data) > 1<<20 {
		fail(c, http.StatusRequestEntityTooLarge, "request_too_large", "The request body exceeds the 1 MiB limit.")
		return updateProjectRequest{}, false
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid project JSON.")
		return updateProjectRequest{}, false
	}
	var req updateProjectRequest
	if field, present := probe["name"]; present {
		if string(field) == "null" {
			fail(c, http.StatusBadRequest, "invalid_request", "name must be a non-empty string.")
			return updateProjectRequest{}, false
		}
		var name string
		if err := json.Unmarshal(field, &name); err != nil || !validProjectName(name) {
			fail(c, http.StatusBadRequest, "invalid_request", "name must be a non-empty string of at most 120 characters.")
			return updateProjectRequest{}, false
		}
		trimmed := strings.TrimSpace(name)
		req.Name = &trimmed
	}
	if field, present := probe["default_provider_id"]; present {
		req.DefaultSet = true
		if string(field) != "null" {
			var id string
			if err := json.Unmarshal(field, &id); err != nil || strings.TrimSpace(id) == "" {
				fail(c, http.StatusBadRequest, "invalid_provider_id", "default_provider_id must be a provider id or null.")
				return updateProjectRequest{}, false
			}
			id = strings.TrimSpace(id)
			req.DefaultProviderID = &id
		}
	}
	if field, present := probe["brand_color"]; present {
		req.BrandColorSet = true
		if string(field) != "null" {
			var color string
			if err := json.Unmarshal(field, &color); err != nil || !brandColorShape.MatchString(color) {
				fail(c, http.StatusBadRequest, "invalid_request", "brand_color must be a #rrggbb hex color or null.")
				return updateProjectRequest{}, false
			}
			req.BrandColor = &color
		}
	}
	if field, present := probe["brand_name"]; present {
		req.BrandNameSet = true
		if string(field) != "null" {
			var name string
			if err := json.Unmarshal(field, &name); err != nil || utf8.RuneCountInString(name) > 120 {
				fail(c, http.StatusBadRequest, "invalid_request", "brand_name must be a string of at most 120 characters or null.")
				return updateProjectRequest{}, false
			}
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				req.BrandName = &trimmed
			}
		}
	}
	if req.Name == nil && !req.DefaultSet && !req.BrandColorSet && !req.BrandNameSet {
		fail(c, http.StatusBadRequest, "invalid_request", "Provide name and/or default_provider_id and/or brand_color and/or brand_name.")
		return updateProjectRequest{}, false
	}
	return req, true
}

func (h *handlers) updateProject(c *gin.Context) {
	if !callerCanAdministerProject(c, c.Param("slug")) {
		return
	}
	req, ok := decodeUpdateProject(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	current, err := h.store.GetProject(ctx, c.Param("slug"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no project with that slug.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the project. Try again shortly.")
		return
	}
	name := current.Name
	if req.Name != nil {
		name = *req.Name
	}
	defaultProviderID := current.DefaultProviderID
	if req.DefaultSet {
		defaultProviderID = req.DefaultProviderID
		if defaultProviderID != nil {
			p, err := h.store.GetProvider(ctx, current.ID, *defaultProviderID)
			if errors.Is(err, store.ErrNotFound) {
				fail(c, http.StatusBadRequest, "invalid_provider_id", "default_provider_id does not name a provider in this project.")
				return
			}
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
				return
			}
			defaultProviderID = &p.ID
		}
	}
	brandColor := current.BrandColor
	if req.BrandColorSet {
		brandColor = req.BrandColor
	}
	brandName := current.BrandName
	if req.BrandNameSet {
		brandName = req.BrandName
	}
	p, err := h.store.UpdateProject(ctx, c.Param("slug"), name, defaultProviderID, brandColor, brandName, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no project with that slug.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the project. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, projectJSON(p))
}

func (h *handlers) deleteProject(c *gin.Context) {
	if !callerCanAdministerProject(c, c.Param("slug")) {
		return
	}
	slug := c.Param("slug")
	// The current-project guard is a dashboard footgun rail. A project-scoped
	// API key cannot use a different project's credential, so it is allowed
	// to delete its own project explicitly; the cascade revokes that key as
	// part of the same transaction.
	if userOf(c).ID != "" && slug == keyOf(c).ProjectSlug {
		fail(c, http.StatusBadRequest, "cannot_delete_current_project", "Switch to another project before deleting this one.")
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
	v1.GET("/projects", need(apikey.ProjectsAdmin), h.listProjects)
	v1.POST("/projects", need(apikey.ProjectsAdmin), needLiveKey(), h.createProject)
	v1.GET("/projects/:slug", need(apikey.ProjectsAdmin), h.getProject)
	v1.PATCH("/projects/:slug", need(apikey.ProjectsAdmin), needLiveKey(), h.updateProject)
	v1.DELETE("/projects/:slug", need(apikey.ProjectsAdmin), needLiveKey(), h.deleteProject)
}
