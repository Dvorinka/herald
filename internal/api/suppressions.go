package api

import (
	"bytes"
	"encoding/csv"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var suppressionDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

func validSuppressionType(typ string) bool {
	return typ == "manual" || typ == "bounce" || typ == "complaint" || typ == "sms" || typ == "voice"
}

type createSuppressionRequest struct {
	Type    string  `json:"type"`
	Address *string `json:"address"`
	Domain  *string `json:"domain"`
	Reason  string  `json:"reason"`
	Notes   *string `json:"notes"`
}

func suppressionJSON(s store.Suppression) gin.H {
	return gin.H{"id": s.ID, "type": s.Type, "address": s.Address, "domain": s.Domain,
		"reason": s.Reason, "notes": s.Notes, "created_at": s.CreatedAt}
}

func (h *handlers) listSuppressions(c *gin.Context) {
	format := c.Query("format")
	if format != "" && format != "csv" {
		fail(c, http.StatusBadRequest, "invalid_request", "format must be csv when given.")
		return
	}
	typ := c.Query("type")
	if typ != "" && !validSuppressionType(typ) {
		fail(c, http.StatusBadRequest, "invalid_request", "type must be bounce, complaint, manual, sms or voice.")
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	if len([]rune(q)) > 200 {
		fail(c, http.StatusBadRequest, "invalid_filter", "q must be at most 200 characters.")
		return
	}
	if format == "csv" {
		// CSV export is the full filtered list: cursor/limit do not apply.
		items, err := h.store.ListAllSuppressions(c.Request.Context(), keyOf(c).ProjectID, typ, q)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export suppressions. Try again shortly.")
			return
		}
		writeSuppressionsCSV(c, items)
		return
	}
	items, next, err := h.store.ListSuppressions(c.Request.Context(), keyOf(c).ProjectID, typ, q, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list suppressions. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, suppressionJSON(item))
	}
	counts, err := h.store.SuppressionTypeCounts(c.Request.Context(), keyOf(c).ProjectID, q)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list suppressions. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next), "type_counts": counts})
}

// writeSuppressionsCSV renders the list in the column order the dashboard's
// CSV import reads back, quoting fields that contain commas, quotes or
// newlines (stdlib csv rules).
func writeSuppressionsCSV(c *gin.Context, items []store.Suppression) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"address", "domain", "type", "reason", "notes", "created_at"})
	for _, item := range items {
		address, domain, notes := "", "", ""
		if item.Address != nil {
			address = *item.Address
		}
		if item.Domain != nil {
			domain = *item.Domain
		}
		if item.Notes != nil {
			notes = *item.Notes
		}
		_ = w.Write([]string{address, domain, item.Type, item.Reason, notes,
			item.CreatedAt.UTC().Format(time.RFC3339)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export suppressions. Try again shortly.")
		return
	}
	c.Header("Content-Disposition", `attachment; filename="suppressions.csv"`)
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

// normalizeSuppressionRequest validates one suppression entry in place and
// returns "" or the rejection message.
func normalizeSuppressionRequest(req *createSuppressionRequest) string {
	if req.Type == "" {
		req.Type = "manual"
	}
	if !validSuppressionType(req.Type) {
		return "type must be bounce, complaint, manual, sms or voice."
	}
	reason := strings.TrimSpace(req.Reason)
	if (req.Address == nil) == (req.Domain == nil) || reason == "" {
		return "Give exactly one of address or domain, plus a reason."
	}
	req.Reason = reason
	if req.Address != nil {
		v := strings.TrimSpace(*req.Address)
		if len(v) > 320 {
			return "address must be at most 320 characters."
		}
		if req.Type == "sms" || req.Type == "voice" {
			// SMS and voice suppressions key on canonical E.164 numbers so
			// formatted numbers still match exact lookups before dispatch.
			norm, ok := normalizeE164(v)
			if !ok {
				return "address must be a valid E.164 phone number for sms or voice suppressions."
			}
			req.Address = &norm
		} else {
			v = strings.ToLower(v)
			parsed, err := parseAddressList([]string{v})
			if err != nil {
				return "address must be a valid email address."
			}
			v = parsed[0]
			req.Address = &v
		}
	}
	if req.Domain != nil {
		if req.Type == "sms" || req.Type == "voice" {
			return "sms and voice suppressions require a phone address, not a domain."
		}
		v := strings.ToLower(strings.TrimSpace(*req.Domain))
		if len(v) > 253 || !suppressionDomain.MatchString(v) {
			return "domain must be a domain name, not an address or URL."
		}
		req.Domain = &v
	}
	return ""
}

func (h *handlers) createSuppression(c *gin.Context) {
	var req createSuppressionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid suppression JSON.")
		return
	}
	if msg := normalizeSuppressionRequest(&req); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	sup, err := h.store.CreateSuppression(c.Request.Context(), keyOf(c).ProjectID, req.Type, req.Address, req.Domain, req.Reason, req.Notes)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "suppression_exists", "That address or domain is already suppressed.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the suppression. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, suppressionJSON(sup))
}

type importSuppressionsRequest struct {
	Entries []createSuppressionRequest `json:"entries"`
}

func (h *handlers) importSuppressions(c *gin.Context) {
	var req importSuppressionsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid suppression import JSON.")
		return
	}
	if len(req.Entries) == 0 || len(req.Entries) > 1000 {
		fail(c, http.StatusBadRequest, "invalid_request", "entries must contain between 1 and 1000 suppressions.")
		return
	}
	invalid := []gin.H{}
	entries := make([]store.Suppression, 0, len(req.Entries))
	seen := map[string]bool{}
	duplicates := 0
	for i := range req.Entries {
		entry := req.Entries[i]
		if msg := normalizeSuppressionRequest(&entry); msg != "" {
			invalid = append(invalid, gin.H{"index": i, "code": "invalid_request", "message": msg})
			continue
		}
		channel := "email"
		if entry.Type == "sms" || entry.Type == "voice" {
			channel = entry.Type
		}
		target := ""
		if entry.Address != nil {
			target = "a:" + channel + ":" + *entry.Address
		} else {
			target = "d:" + channel + ":" + *entry.Domain
		}
		if seen[target] {
			duplicates++
			continue
		}
		seen[target] = true
		entries = append(entries, store.Suppression{
			Type: entry.Type, Address: entry.Address, Domain: entry.Domain,
			Reason: entry.Reason, Notes: entry.Notes,
		})
	}
	created, existing, err := h.store.ImportSuppressions(c.Request.Context(), keyOf(c).ProjectID, entries)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not import suppressions. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"created": created, "existing": existing + duplicates, "invalid": invalid})
}

func (h *handlers) getSuppression(c *gin.Context) {
	sup, err := h.store.GetSuppression(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no suppression with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the suppression. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, suppressionJSON(sup))
}

func (h *handlers) deleteSuppression(c *gin.Context) {
	err := h.store.DeleteSuppression(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no suppression with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the suppression. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerSuppressionRoutes(v1 *gin.RouterGroup) {
	v1.GET("/suppressions", need(apikey.SuppressionsRead), h.listSuppressions)
	v1.POST("/suppressions", need(apikey.SuppressionsWrite), h.createSuppression)
	v1.POST("/suppressions/import", need(apikey.SuppressionsWrite), h.importSuppressions)
	v1.GET("/suppressions/:id", need(apikey.SuppressionsRead), h.getSuppression)
	v1.DELETE("/suppressions/:id", need(apikey.SuppressionsWrite), h.deleteSuppression)
}
