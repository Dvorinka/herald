package api

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

type createSenderRequest struct {
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	ReplyTo     string `json:"reply_to"`
	IsDefault   bool   `json:"is_default"`
}

type updateSenderRequest struct {
	DisplayName *string `json:"display_name"`
	ReplyTo     *string `json:"reply_to"`
	IsDefault   *bool   `json:"is_default"`
}

func formatSenderFrom(s store.SenderIdentity) string {
	if s.DisplayName == "" {
		return s.Email
	}
	return (&mail.Address{Name: s.DisplayName, Address: s.Email}).String()
}

func normalizeBareEmail(raw string) (string, string, bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" || utf8.RuneCountInString(v) > 320 || strings.ContainsAny(v, "<>\r\n") {
		return "", "", false
	}
	parsed, err := mail.ParseAddress(v)
	if err != nil || parsed.Name != "" || !strings.EqualFold(parsed.Address, v) {
		return "", "", false
	}
	_, domain, ok := strings.Cut(v, "@")
	if !ok || domain == "" {
		return "", "", false
	}
	return v, domain, true
}

func validDisplayName(name string) bool {
	return utf8.RuneCountInString(name) <= 120 && !strings.ContainsAny(name, "\r\n")
}

func senderJSON(s store.SenderIdentity, byDomain map[string]store.Domain) gin.H {
	_, domainName, _ := strings.Cut(s.Email, "@")
	var domainID any
	domainStatus := "unregistered"
	verified := false
	if d, ok := byDomain[domainName]; ok {
		domainID = d.ID
		domainStatus = d.Status
		verified = d.Sending && d.Status == "verified"
	}
	return gin.H{
		"id":            s.ID,
		"email":         s.Email,
		"display_name":  s.DisplayName,
		"reply_to":      s.ReplyTo,
		"is_default":    s.IsDefault,
		"from_header":   formatSenderFrom(s),
		"domain_id":     domainID,
		"domain_name":   domainName,
		"domain_status": domainStatus,
		"verified":      verified,
		"created_at":    s.CreatedAt,
		"updated_at":    s.UpdatedAt,
	}
}

func (h *handlers) domainMap(c *gin.Context, projectID string) (map[string]store.Domain, bool) {
	ds, err := h.store.ListDomains(c.Request.Context(), projectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read domains. Try again shortly.")
		return nil, false
	}
	out := make(map[string]store.Domain, len(ds))
	for _, d := range ds {
		out[strings.ToLower(d.Name)] = d
	}
	return out, true
}

func (h *handlers) listSenders(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	items, err := h.store.ListSenderIdentities(c.Request.Context(), projectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list sending addresses. Try again shortly.")
		return
	}
	domains, ok := h.domainMap(c, projectID)
	if !ok {
		return
	}
	data := make([]gin.H, 0, len(items))
	for _, item := range items {
		data = append(data, senderJSON(item, domains))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) createSender(c *gin.Context) {
	var req createSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid sender JSON.")
		return
	}
	email, _, ok := normalizeBareEmail(req.Email)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_sender", "email must be a bare valid email address such as billing@example.org.")
		return
	}
	name := strings.TrimSpace(req.DisplayName)
	if !validDisplayName(name) {
		fail(c, http.StatusBadRequest, "invalid_request", "display_name must be one line of at most 120 characters.")
		return
	}
	replyTo := strings.TrimSpace(req.ReplyTo)
	if replyTo != "" {
		norm, _, ok := normalizeBareEmail(replyTo)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_reply_to", "reply_to must be a valid bare email address or empty.")
			return
		}
		replyTo = norm
	}
	projectID := keyOf(c).ProjectID
	si, err := h.store.CreateSenderIdentity(c.Request.Context(), projectID, email, name, replyTo, req.IsDefault)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "sender_exists", "That sending address is already registered in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the sending address. Try again shortly.")
		return
	}
	domains, ok := h.domainMap(c, projectID)
	if !ok {
		return
	}
	c.JSON(http.StatusCreated, senderJSON(si, domains))
}

func (h *handlers) updateSender(c *gin.Context) {
	var req updateSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil || (req.DisplayName == nil && req.ReplyTo == nil && req.IsDefault == nil) {
		fail(c, http.StatusBadRequest, "invalid_request", "Send at least one of display_name, reply_to or is_default.")
		return
	}
	if req.DisplayName != nil {
		trimmed := strings.TrimSpace(*req.DisplayName)
		if !validDisplayName(trimmed) {
			fail(c, http.StatusBadRequest, "invalid_request", "display_name must be one line of at most 120 characters.")
			return
		}
		req.DisplayName = &trimmed
	}
	if req.ReplyTo != nil {
		trimmed := strings.TrimSpace(*req.ReplyTo)
		if trimmed != "" {
			norm, _, ok := normalizeBareEmail(trimmed)
			if !ok {
				fail(c, http.StatusBadRequest, "invalid_reply_to", "reply_to must be a valid bare email address or empty.")
				return
			}
			trimmed = norm
		}
		req.ReplyTo = &trimmed
	}
	projectID := keyOf(c).ProjectID
	si, err := h.store.UpdateSenderIdentity(c.Request.Context(), projectID, c.Param("id"), req.DisplayName, req.ReplyTo, req.IsDefault)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no sending address with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the sending address. Try again shortly.")
		return
	}
	domains, ok := h.domainMap(c, projectID)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, senderJSON(si, domains))
}

func (h *handlers) deleteSender(c *gin.Context) {
	if err := h.store.DeleteSenderIdentity(c.Request.Context(), keyOf(c).ProjectID, c.Param("id")); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no sending address with that id in this project.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the sending address. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerSenderRoutes(v1 *gin.RouterGroup) {
	v1.GET("/senders", need(apikey.DomainsRead), h.listSenders)
	v1.POST("/senders", need(apikey.DomainsWrite), h.createSender)
	v1.PATCH("/senders/:id", need(apikey.DomainsWrite), h.updateSender)
	v1.DELETE("/senders/:id", need(apikey.DomainsWrite), h.deleteSender)
}
