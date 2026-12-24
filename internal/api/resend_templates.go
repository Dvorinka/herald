package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/store"
)

// resendTemplateFields is the shared Resend template input shape for create
// and update. Fields herald cannot store are decoded only so they can be
// rejected explicitly instead of silently dropped.
type resendTemplateFields struct {
	Name      *string         `json:"name"`
	HTML      *string         `json:"html"`
	Text      *string         `json:"text"`
	Subject   *string         `json:"subject"`
	Alias     *string         `json:"alias"`
	From      *string         `json:"from"`
	ReplyTo   json.RawMessage `json:"reply_to"`
	Variables json.RawMessage `json:"variables"`
	React     json.RawMessage `json:"react"`
}

func resendJSONSet(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return false
	}
	switch string(t) {
	case `""`, "[]", "{}":
		return false
	}
	return true
}

func (r resendTemplateFields) unsupported() *requestError {
	nonEmpty := func(s *string) bool { return s != nil && strings.TrimSpace(*s) != "" }
	if nonEmpty(r.Alias) {
		return unsupportedOption("alias is not supported; herald templates are referenced by id.")
	}
	if nonEmpty(r.From) {
		return unsupportedOption("from is not supported on templates; pass from on each send.")
	}
	if resendJSONSet(r.ReplyTo) {
		return unsupportedOption("reply_to is not supported on templates; pass reply_to on each send.")
	}
	if resendJSONSet(r.Variables) {
		return unsupportedOption("variables definitions are not supported; herald infers variables from placeholders without types or fallbacks.")
	}
	if resendJSONSet(r.React) {
		return unsupportedOption("react templates are not supported; create the template from html or text.")
	}
	return nil
}

func resendTemplateName(raw string) (string, *requestError) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > 120 {
		return "", badRequest("invalid_request", "name must be 1 to 120 characters.")
	}
	return name, nil
}

// resendTemplateSubject normalizes an optional subject; empty clears or omits
// the default so callers may still supply one on send.
func resendTemplateSubject(raw string) (string, *requestError) {
	subject := strings.TrimSpace(raw)
	if subject != "" && !validTemplateSubject(subject) {
		return "", badRequest("invalid_request", "subject must be one line of at most 998 characters.")
	}
	return subject, nil
}

func resendTemplateVariables(names []string) []gin.H {
	out := make([]gin.H, 0, len(names))
	for _, name := range names {
		out = append(out, gin.H{"key": name, "type": "string"})
	}
	return out
}

func resendTemplateJSON(t store.Template) gin.H {
	var subject any
	if strings.TrimSpace(t.Subject) != "" {
		subject = t.Subject
	}
	return gin.H{
		"object": "template", "id": t.ID,
		"current_version_id": t.ID + ":v" + strconv.Itoa(t.Version),
		"alias":              nil,
		"name":               t.Name,
		"created_at":         t.CreatedAt, "updated_at": t.UpdatedAt,
		"status": "published", "published_at": t.UpdatedAt,
		"from": nil, "subject": subject, "reply_to": nil,
		"html": t.HTML, "text": t.Text,
		"variables": resendTemplateVariables(t.Variables), "has_unpublished_versions": false,
	}
}

func resendTemplateListItem(t store.Template) gin.H {
	return gin.H{
		"id": t.ID, "name": t.Name, "status": "published",
		"published_at": t.UpdatedAt, "created_at": t.CreatedAt,
		"updated_at": t.UpdatedAt, "alias": nil,
	}
}

func (h *handlers) resendCreateTemplate(c *gin.Context) {
	var req resendTemplateFields
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid template JSON.")
		return
	}
	if rerr := req.unsupported(); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	if req.Name == nil {
		resendFail(c, http.StatusBadRequest, "invalid_request", "name is required.")
		return
	}
	name, rerr := resendTemplateName(*req.Name)
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	if req.HTML == nil || *req.HTML == "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", "html is required.")
		return
	}
	subject := ""
	if req.Subject != nil {
		var rerr *requestError
		subject, rerr = resendTemplateSubject(*req.Subject)
		if rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
	}
	if templatePartTooLarge(req.HTML, req.Text) {
		resendFail(c, http.StatusBadRequest, "invalid_request", "html and text may each be at most 1 MiB.")
		return
	}
	if err := render.Validate(&subject, req.HTML, req.Text); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_template", "The subject or a body contains a malformed {{placeholder}}.")
		return
	}
	t, err := h.store.CreateTemplate(c.Request.Context(), keyOf(c).ProjectID, name, subject, req.HTML, req.Text, nil)
	if errors.Is(err, store.ErrExists) {
		resendFail(c, http.StatusConflict, "template_exists", "A template with that name already exists in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend create template", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the template. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"object": "template", "id": t.ID})
}

func (h *handlers) resendListTemplates(c *gin.Context) {
	templates, err := h.store.ListTemplates(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend list templates", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list templates. Try again shortly.")
		return
	}
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			resendFail(c, http.StatusBadRequest, "invalid_request", "limit must be an integer between 1 and 100.")
			return
		}
		limit = n
	}
	after, before := c.Query("after"), c.Query("before")
	if after != "" && before != "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", "Pass either after or before, not both.")
		return
	}
	idxOf := func(id string) int {
		for i, t := range templates {
			if t.ID == id {
				return i
			}
		}
		return -1
	}
	start, end := 0, len(templates)
	if after != "" {
		i := idxOf(after)
		if i < 0 {
			resendFail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
			return
		}
		start = i + 1
	}
	if before != "" {
		i := idxOf(before)
		if i < 0 {
			resendFail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
			return
		}
		end = i
	}
	if start > end {
		start = end
	}
	page := templates[start:end]
	hasMore := len(page) > limit
	if hasMore {
		page = page[:limit]
	}
	data := []gin.H{}
	for _, t := range page {
		data = append(data, resendTemplateListItem(t))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": hasMore, "data": data})
}

func (h *handlers) resendGetTemplate(c *gin.Context) {
	t, err := h.store.GetTemplate(c.Request.Context(), keyOf(c).ProjectID, c.Param("template_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend get template", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the template. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, resendTemplateJSON(t))
}

func (h *handlers) resendUpdateTemplate(c *gin.Context) {
	var req resendTemplateFields
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid template JSON.")
		return
	}
	if rerr := req.unsupported(); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	if req.Name == nil && req.HTML == nil && req.Text == nil && req.Subject == nil {
		resendFail(c, http.StatusBadRequest, "invalid_request", "Send at least one of name, html, text or subject.")
		return
	}
	var namePtr, subjectPtr *string
	if req.Name != nil {
		name, rerr := resendTemplateName(*req.Name)
		if rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		namePtr = &name
	}
	if req.Subject != nil {
		subject, rerr := resendTemplateSubject(*req.Subject)
		if rerr != nil {
			resendFail(c, rerr.status, rerr.code, rerr.msg)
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
	ctx := c.Request.Context()
	projectID, id := keyOf(c).ProjectID, c.Param("template_id")
	contentChanged := req.HTML != nil || req.Text != nil
	var t store.Template
	var err error
	if contentChanged || subjectPtr != nil {
		blocks := store.BlocksPatch{}
		if contentChanged {
			// A code edit from the Resend surface clears native editor blocks
			// so a later dashboard edit does not reopen stale blocks.
			blocks = store.BlocksPatch{Set: true}
		}
		t, err = h.store.UpdateTemplateNamed(ctx, projectID, id, namePtr, subjectPtr, req.HTML, req.Text, blocks)
	} else {
		t, err = h.store.RenameTemplate(ctx, projectID, id, *namePtr)
	}
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		resendFail(c, http.StatusConflict, "template_exists", "A template with that name already exists in this project.")
		return
	}
	if errors.Is(err, store.ErrInvalidTemplate) {
		resendFail(c, http.StatusBadRequest, "invalid_template", "Send html or text; the template cannot be left without a body.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "resend update template", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the template. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "template", "id": t.ID})
}

func (h *handlers) resendDeleteTemplate(c *gin.Context) {
	id := c.Param("template_id")
	if err := h.store.DeleteTemplate(c.Request.Context(), keyOf(c).ProjectID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
			return
		}
		h.log.ErrorContext(c.Request.Context(), "resend delete template", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the template. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "template", "id": id, "deleted": true})
}

func (h *handlers) resendPublishTemplate(c *gin.Context) {
	t, err := h.store.GetTemplate(c.Request.Context(), keyOf(c).ProjectID, c.Param("template_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "resend publish template", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not publish the template. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "template", "id": t.ID})
}

func (h *handlers) resendDuplicateTemplate(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	src, err := h.store.GetTemplate(ctx, projectID, c.Param("template_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "resend duplicate template read", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not duplicate the template. Try again shortly.")
		return
	}
	base := []rune(src.Name)
	for i := 1; i <= 100; i++ {
		suffix := " (copy)"
		if i > 1 {
			suffix = " (copy " + strconv.Itoa(i) + ")"
		}
		keep := 120 - utf8.RuneCountInString(suffix)
		name := src.Name
		if len(base) > keep {
			name = string(base[:keep])
		}
		name += suffix
		created, err := h.store.CreateTemplate(ctx, projectID, name, src.Subject, src.HTML, src.Text, src.Blocks)
		if errors.Is(err, store.ErrExists) {
			continue
		}
		if err != nil {
			h.log.ErrorContext(ctx, "resend duplicate template create", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not duplicate the template. Try again shortly.")
			return
		}
		c.JSON(http.StatusCreated, gin.H{"object": "template", "id": created.ID})
		return
	}
	resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not find a free name for the duplicated template.")
}

func (h *handlers) registerResendTemplateRoutes(g *gin.RouterGroup) {
	g.GET("/templates", needWith(apikey.TemplatesRead, resendFail), h.resendListTemplates)
	g.POST("/templates", needWith(apikey.TemplatesWrite, resendFail), h.resendCreateTemplate)
	g.GET("/templates/:template_id", needWith(apikey.TemplatesRead, resendFail), h.resendGetTemplate)
	g.PATCH("/templates/:template_id", needWith(apikey.TemplatesWrite, resendFail), h.resendUpdateTemplate)
	g.DELETE("/templates/:template_id", needWith(apikey.TemplatesWrite, resendFail), h.resendDeleteTemplate)
	g.POST("/templates/:template_id/publish", needWith(apikey.TemplatesWrite, resendFail), h.resendPublishTemplate)
	g.POST("/templates/:template_id/duplicate", needWith(apikey.TemplatesWrite, resendFail), h.resendDuplicateTemplate)
}
