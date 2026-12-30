package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

type contactConsentJSON struct {
	ID         string          `json:"id"`
	Purpose    string          `json:"purpose"`
	Status     string          `json:"status"`
	Source     string          `json:"source"`
	Evidence   json.RawMessage `json:"evidence"`
	RecordedAt time.Time       `json:"recorded_at"`
}

func contactConsentToJSON(c store.ContactConsent) contactConsentJSON {
	return contactConsentJSON{ID: c.ID, Purpose: c.Purpose, Status: c.Status, Source: c.Source, Evidence: c.Evidence, RecordedAt: c.RecordedAt}
}

func (h *handlers) registerConsentRoutes(v1 *gin.RouterGroup) {
	v1.GET("/contacts/:id/consents", need(apikey.ContactsRead), h.listContactConsents)
	v1.PUT("/contacts/:id/consents", need(apikey.ContactsWrite), h.putContactConsents)
}

func (h *handlers) listContactConsents(c *gin.Context) {
	ctx := c.Request.Context()
	items, err := h.store.ListContactConsents(ctx, keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "list contact consents", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read consents. Try again shortly.")
		return
	}
	out := make([]contactConsentJSON, 0, len(items))
	for _, item := range items {
		out = append(out, contactConsentToJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

type putConsentItem struct {
	Purpose  string          `json:"purpose"`
	Status   string          `json:"status"`
	Source   string          `json:"source"`
	Evidence json.RawMessage `json:"evidence"`
}

type putConsentsRequest struct {
	Consents []putConsentItem `json:"consents"`
}

// putContactConsents appends one consent decision per entry (the latest row
// per purpose wins) and returns the contact's current consent list.
func (h *handlers) putContactConsents(c *gin.Context) {
	ctx := c.Request.Context()
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid consent JSON.")
		return
	}
	var req putConsentsRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid consent JSON.")
		return
	}
	if len(req.Consents) == 0 || len(req.Consents) > 50 {
		fail(c, http.StatusBadRequest, "invalid_request", "consents must contain between 1 and 50 entries.")
		return
	}
	for _, item := range req.Consents {
		if !store.ValidConsentPurpose(item.Purpose) {
			fail(c, http.StatusBadRequest, "invalid_request", "Unknown consent purpose: "+item.Purpose)
			return
		}
		if !store.ValidConsentStatus(item.Status) {
			fail(c, http.StatusBadRequest, "invalid_request", "status must be granted, refused or withdrawn.")
			return
		}
		if len(item.Source) > 200 {
			fail(c, http.StatusBadRequest, "invalid_request", "source must be at most 200 characters.")
			return
		}
	}
	projectID := keyOf(c).ProjectID
	contactID := c.Param("id")
	for _, item := range req.Consents {
		if _, err := h.store.RecordContactConsent(ctx, projectID, contactID, item.Purpose, item.Status, strings.TrimSpace(item.Source), item.Evidence, actorOf(c)); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
				return
			}
			h.log.ErrorContext(ctx, "record contact consent", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the consent. Try again shortly.")
			return
		}
	}
	items, err := h.store.ListContactConsents(ctx, projectID, contactID)
	if err != nil {
		h.log.ErrorContext(ctx, "list contact consents", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read consents. Try again shortly.")
		return
	}
	out := make([]contactConsentJSON, 0, len(items))
	for _, item := range items {
		out = append(out, contactConsentToJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}
