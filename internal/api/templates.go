package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/mjml"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/store"
)

const maxTemplatePartBytes = 1 << 20 // 1 MiB per subject-adjacent body part

// Editor-block limits, shared with the OpenAPI descriptions: at most 200
// blocks and 256 KiB of blocks JSON per save.
const (
	maxTemplateBlocks      = 200
	maxTemplateBlocksBytes = 256 << 10
)

var templateBlockTypes = map[string]bool{
	"heading": true, "paragraph": true, "button": true, "image": true,
	"divider": true, "spacer": true, "columns": true,
}

type createTemplateRequest struct {
	Name    string          `json:"name"`
	Subject string          `json:"subject"`
	HTML    *string         `json:"html"`
	Text    *string         `json:"text"`
	Blocks  json.RawMessage `json:"blocks"`
	Format  string          `json:"format"`
}

type updateTemplateRequest struct {
	Subject *string         `json:"subject"`
	HTML    *string         `json:"html"`
	Text    *string         `json:"text"`
	Blocks  json.RawMessage `json:"blocks"`
	Format  *string         `json:"format"`
}

func normalizeTemplateFormat(raw string) (string, bool) {
	f := strings.ToLower(strings.TrimSpace(raw))
	if f == "" {
		return "html", true
	}
	return f, f == "html" || f == "mjml"
}

type previewTemplateRequest struct {
	Variables map[string]string `json:"variables"`
	Version   int               `json:"version"`
}

type testSendTemplateRequest struct {
	From      string            `json:"from"`
	To        []string          `json:"to"`
	CC        []string          `json:"cc"`
	BCC       []string          `json:"bcc"`
	ReplyTo   *string           `json:"reply_to"`
	Headers   map[string]string `json:"headers"`
	Tags      map[string]string `json:"tags"`
	Variables map[string]string `json:"variables"`
	Version   int               `json:"version"`
}

func templateVariablesJSON(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

func templateSummaryJSON(t store.Template) gin.H {
	format := t.Format
	if format == "" {
		format = "html"
	}
	return gin.H{
		"id": t.ID, "name": t.Name, "version": t.Version, "subject": t.Subject,
		"variables":  templateVariablesJSON(t.Variables),
		"format":     format,
		"created_at": t.CreatedAt, "updated_at": t.UpdatedAt,
	}
}

func templateJSON(t store.Template) gin.H {
	out := templateSummaryJSON(t)
	out["html"] = t.HTML
	out["text"] = t.Text
	out["blocks"] = t.Blocks
	return out
}

func templateVersionJSON(v store.TemplateVersion) gin.H {
	format := v.Format
	if format == "" {
		format = "html"
	}
	return gin.H{
		"version": v.Version, "subject": v.Subject, "html": v.HTML, "text": v.Text,
		"blocks": v.Blocks, "variables": templateVariablesJSON(v.Variables), "format": format, "created_at": v.CreatedAt,
	}
}

// validateVariables caps and shape-checks the client-supplied variable map.
// It returns the error message, or "" when the map is usable.
func validateVariables(vars map[string]string) string {
	if len(vars) > 100 {
		return "variables may have at most 100 entries."
	}
	for name := range vars {
		if !render.Name(name) {
			return "Variable names must match [A-Za-z_][A-Za-z0-9_]* and be at most 64 characters."
		}
	}
	return ""
}

func validTemplateSubject(subject string) bool {
	return strings.TrimSpace(subject) != "" && len(subject) <= 998 && !strings.ContainsAny(subject, "\r\n")
}

func templatePartTooLarge(parts ...*string) bool {
	for _, p := range parts {
		if p != nil && len(*p) > maxTemplatePartBytes {
			return true
		}
	}
	return false
}

// validateTemplateBlocks shape-checks a blocks payload minimally: an array of
// {type, props} with known v1 types and known, correctly typed props. Shape
// only — completeness (every button has a URL) is the editor's rule, not the
// server's. It returns the normalized JSON to store (nil for null/[]/absent,
// meaning "no blocks") and an error message, or "" when usable.
func validateTemplateBlocks(raw json.RawMessage) (json.RawMessage, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, ""
	}
	if len(raw) > maxTemplateBlocksBytes {
		return nil, "blocks may be at most 256 KiB of JSON."
	}
	var items []any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, "blocks must be an array of {type, props} objects."
	}
	if len(items) > maxTemplateBlocks {
		return nil, "blocks may have at most 200 entries."
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, "blocks must be an array of {type, props} objects."
		}
		for k := range obj {
			if k != "type" && k != "props" {
				return nil, "blocks entries carry only type and props."
			}
		}
		typ, ok := obj["type"].(string)
		if !ok || !templateBlockTypes[typ] {
			return nil, "block type must be one of heading, paragraph, button, image, divider, spacer, columns."
		}
		props := map[string]any{}
		if rawProps, present := obj["props"]; present && rawProps != nil {
			m, ok := rawProps.(map[string]any)
			if !ok {
				return nil, "block props must be an object."
			}
			props = m
		}
		for k, v := range props {
			switch k {
			case "text", "url", "alt", "left", "right":
				if _, ok := v.(string); !ok {
					return nil, "block " + k + " must be a string."
				}
			case "align":
				s, ok := v.(string)
				if !ok || (s != "left" && s != "center" && s != "right") {
					return nil, "block align must be left, center, or right."
				}
			case "level":
				f, ok := v.(float64)
				if !ok || f != math.Trunc(f) || (f != 1 && f != 2) {
					return nil, "block level must be 1 or 2."
				}
			case "height":
				f, ok := v.(float64)
				if !ok || f != math.Trunc(f) || f < 8 || f > 80 {
					return nil, "block height must be an integer from 8 to 80."
				}
			default:
				return nil, "unknown block property " + k + "."
			}
		}
		out = append(out, map[string]any{"type": typ, "props": props})
	}
	if len(out) == 0 {
		return nil, ""
	}
	normalized, err := json.Marshal(out)
	if err != nil {
		return nil, "blocks must be an array of {type, props} objects."
	}
	return normalized, ""
}

func (h *handlers) createTemplate(c *gin.Context) {
	var req createTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid template JSON.")
		return
	}
	name := strings.TrimSpace(req.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 120 {
		fail(c, http.StatusBadRequest, "invalid_request", "name must be 1 to 120 characters.")
		return
	}
	subject := strings.TrimSpace(req.Subject)
	if !validTemplateSubject(subject) {
		fail(c, http.StatusBadRequest, "invalid_request", "subject is required, one line, at most 998 characters.")
		return
	}
	if (req.HTML == nil || *req.HTML == "") && (req.Text == nil || *req.Text == "") {
		fail(c, http.StatusBadRequest, "invalid_template", "Send html, text, or both.")
		return
	}
	if templatePartTooLarge(req.HTML, req.Text) {
		fail(c, http.StatusBadRequest, "invalid_request", "html and text may each be at most 1 MiB.")
		return
	}
	format, formatOK := normalizeTemplateFormat(req.Format)
	if !formatOK {
		fail(c, http.StatusBadRequest, "invalid_request", "format must be html or mjml.")
		return
	}
	if err := render.Validate(&subject, req.HTML, req.Text); err != nil {
		fail(c, http.StatusBadRequest, "invalid_template", "The subject or a body contains a malformed {{placeholder}}.")
		return
	}
	blocks, blocksErr := validateTemplateBlocks(req.Blocks)
	if blocksErr != "" {
		fail(c, http.StatusBadRequest, "invalid_blocks", blocksErr)
		return
	}
	if format == "mjml" {
		if req.HTML == nil || *req.HTML == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "html (MJML source) is required when format is mjml.")
			return
		}
		if len(blocks) > 0 {
			fail(c, http.StatusBadRequest, "invalid_request", "blocks are not supported with format mjml.")
			return
		}
		if _, err := mjml.Compile(*req.HTML); err != nil {
			fail(c, http.StatusBadRequest, "invalid_mjml", "The template HTML is not valid MJML.")
			return
		}
	}
	t, err := h.store.CreateTemplateFormat(c.Request.Context(), keyOf(c).ProjectID, name, subject, req.HTML, req.Text, blocks, format)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "template_exists", "A template with that name already exists in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "create template", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the template. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, templateJSON(t))
}

func (h *handlers) listTemplates(c *gin.Context) {
	items, err := h.store.ListTemplates(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list templates", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list templates. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, t := range items {
		data = append(data, templateSummaryJSON(t))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getTemplate(c *gin.Context) {
	t, err := h.store.GetTemplate(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get template", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the template. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, templateJSON(t))
}

func (h *handlers) updateTemplate(c *gin.Context) {
	var req updateTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid template JSON.")
		return
	}
	if req.Subject == nil && req.HTML == nil && req.Text == nil && len(req.Blocks) == 0 && req.Format == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Send at least one of subject, html, text, blocks or format.")
		return
	}
	var formatPtr *string
	if req.Format != nil {
		format, ok := normalizeTemplateFormat(*req.Format)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "format must be html or mjml.")
			return
		}
		formatPtr = &format
	}
	if req.Subject != nil {
		trimmed := strings.TrimSpace(*req.Subject)
		if !validTemplateSubject(trimmed) {
			fail(c, http.StatusBadRequest, "invalid_request", "subject must be one line, at most 998 characters, and not empty.")
			return
		}
		req.Subject = &trimmed
	}
	if templatePartTooLarge(req.HTML, req.Text) {
		fail(c, http.StatusBadRequest, "invalid_request", "html and text may each be at most 1 MiB.")
		return
	}
	if err := render.Validate(req.Subject, req.HTML, req.Text); err != nil {
		fail(c, http.StatusBadRequest, "invalid_template", "The subject or a body contains a malformed {{placeholder}}.")
		return
	}
	// Blocks tri-state: omitted keeps the current blocks, explicit null (or
	// an empty array) clears them, an array replaces them.
	patch := store.BlocksPatch{}
	if len(req.Blocks) > 0 {
		blocks, blocksErr := validateTemplateBlocks(req.Blocks)
		if blocksErr != "" {
			fail(c, http.StatusBadRequest, "invalid_blocks", blocksErr)
			return
		}
		patch = store.BlocksPatch{Set: true, Raw: blocks}
	}
	ctx := c.Request.Context()
	projectID, id := keyOf(c).ProjectID, c.Param("id")
	cur, err := h.store.GetTemplate(ctx, projectID, id)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the template. Try again shortly.")
		return
	}
	effectiveFormat := cur.Format
	if effectiveFormat == "" {
		effectiveFormat = "html"
	}
	if formatPtr != nil {
		effectiveFormat = *formatPtr
	}
	if effectiveFormat == "mjml" {
		if len(bytes.TrimSpace(req.Blocks)) > 0 {
			if b := bytes.TrimSpace(req.Blocks); !bytes.Equal(b, []byte("null")) && !bytes.Equal(b, []byte("[]")) {
				fail(c, http.StatusBadRequest, "invalid_request", "blocks are not supported with format mjml.")
				return
			}
		}
		effectiveHTML := cur.HTML
		if req.HTML != nil {
			if *req.HTML == "" {
				effectiveHTML = nil
			} else {
				effectiveHTML = req.HTML
			}
		}
		if effectiveHTML == nil || *effectiveHTML == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "html (MJML source) is required when format is mjml.")
			return
		}
		if _, err := mjml.Compile(*effectiveHTML); err != nil {
			fail(c, http.StatusBadRequest, "invalid_mjml", "The template HTML is not valid MJML.")
			return
		}
	}
	t, err := h.store.UpdateTemplateNamedFormat(ctx, projectID, id, nil, req.Subject, req.HTML, req.Text, patch, formatPtr)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrInvalidTemplate) {
		fail(c, http.StatusBadRequest, "invalid_template", "The update would leave the template without a subject or any body. Send html, text, or both.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "update template", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the template. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, templateJSON(t))
}

func (h *handlers) deleteTemplate(c *gin.Context) {
	err := h.store.DeleteTemplate(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "delete template", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the template. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) listTemplateVersions(c *gin.Context) {
	versions, next, err := h.store.ListTemplateVersions(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another template.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no template with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list template versions", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list template versions. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, v := range versions {
		data = append(data, templateVersionJSON(v))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

type templateSource struct {
	Subject string
	HTML    *string
	Text    *string
	Format  string
	Version int
}

// templateSource resolves the current version (version 0) or a pinned one,
// writing the failure response itself. ok=false means stop.
func (h *handlers) templateSource(c *gin.Context, projectID, templateID string, version int) (templateSource, bool) {
	src, rerr := h.templateSourceCtx(c.Request.Context(), projectID, templateID, version)
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return templateSource{}, false
	}
	return src, true
}

// templateSourceCtx is templateSource without an HTTP response: the shared
// send path (emails.go queueEmail) serves both /v1 and /resend/*, so it
// maps the returned requestError onto its own caller's error envelope.
func (h *handlers) templateSourceCtx(ctx context.Context, projectID, templateID string, version int) (templateSource, *requestError) {
	if version > 0 {
		v, err := h.store.GetTemplateVersion(ctx, projectID, templateID, version)
		if errors.Is(err, store.ErrNotFound) {
			return templateSource{}, &requestError{status: http.StatusNotFound, code: "not_found", msg: "There is no such version of that template in this project."}
		}
		if err != nil {
			h.log.ErrorContext(ctx, "get template version", "error", err)
			return templateSource{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read the template. Try again shortly."}
		}
		return templateSource{Subject: v.Subject, HTML: v.HTML, Text: v.Text, Format: v.Format, Version: v.Version}, nil
	}
	t, err := h.store.GetTemplate(ctx, projectID, templateID)
	if errors.Is(err, store.ErrNotFound) {
		return templateSource{}, &requestError{status: http.StatusNotFound, code: "not_found", msg: "There is no template with that id in this project."}
	}
	if err != nil {
		h.log.ErrorContext(ctx, "get template", "error", err)
		return templateSource{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read the template. Try again shortly."}
	}
	return templateSource{Subject: t.Subject, HTML: t.HTML, Text: t.Text, Format: t.Format, Version: t.Version}, nil
}

// renderRequestError maps a render error onto the caller's error envelope.
// Nil means the render succeeded.
func (h *handlers) renderRequestError(ctx context.Context, err error) *requestError {
	if err == nil {
		return nil
	}
	var missing *render.MissingError
	if errors.As(err, &missing) {
		return badRequest("missing_variables", "Send values for: "+strings.Join(missing.Names, ", ")+".")
	}
	if errors.Is(err, render.ErrMalformed) {
		return badRequest("invalid_template", "The template contains a malformed {{placeholder}}.")
	}
	if errors.Is(err, mjml.ErrInvalid) {
		return badRequest("invalid_mjml", "The template does not compile as valid MJML.")
	}
	h.log.ErrorContext(ctx, "render template", "error", err)
	return &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not render the template. Try again shortly."}
}

// failRender maps a render error to its client response. It reports whether
// the caller should stop.
func (h *handlers) failRender(c *gin.Context, err error) bool {
	if rerr := h.renderRequestError(c.Request.Context(), err); rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return true
	}
	return false
}

func (h *handlers) previewTemplate(c *gin.Context) {
	var req previewTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid preview JSON.")
		return
	}
	if req.Version < 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "version must be a positive version number.")
		return
	}
	if msg := validateVariables(req.Variables); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_variables", msg)
		return
	}
	src, ok := h.templateSource(c, keyOf(c).ProjectID, c.Param("id"), req.Version)
	if !ok {
		return
	}
	rendered, err := render.Render(render.Input{Subject: src.Subject, HTML: src.HTML, Text: src.Text, Format: src.Format}, req.Variables)
	if h.failRender(c, err) {
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"subject": rendered.Subject, "html": rendered.HTML, "text": rendered.Text,
		"variables": templateVariablesJSON(rendered.Variables),
	})
}

func (h *handlers) testSendTemplate(c *gin.Context) {
	var body testSendTemplateRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid test-send JSON.")
		return
	}
	req := sendEmailRequest{
		From: body.From, To: body.To, CC: body.CC, BCC: body.BCC,
		ReplyTo: body.ReplyTo, Headers: body.Headers, Tags: body.Tags,
		TemplateID: c.Param("id"), TemplateVersion: body.Version, Variables: body.Variables,
	}
	h.queueAndRespond(c, req, "")
}

func (h *handlers) registerTemplateRoutes(v1 *gin.RouterGroup) {
	v1.POST("/templates", need(apikey.TemplatesWrite), h.createTemplate)
	v1.GET("/templates", need(apikey.TemplatesRead), h.listTemplates)
	v1.GET("/templates/:id", need(apikey.TemplatesRead), h.getTemplate)
	v1.PATCH("/templates/:id", need(apikey.TemplatesWrite), h.updateTemplate)
	v1.DELETE("/templates/:id", need(apikey.TemplatesWrite), h.deleteTemplate)
	v1.GET("/templates/:id/versions", need(apikey.TemplatesRead), h.listTemplateVersions)
	v1.POST("/templates/:id/preview", need(apikey.TemplatesRead), h.previewTemplate)
	v1.POST("/templates/:id/test-send", need(apikey.TemplatesSend), h.testSendTemplate)
}
