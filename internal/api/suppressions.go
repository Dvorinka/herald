package api

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var suppressionDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

func validSuppressionType(typ string) bool {
	return typ == "manual" || typ == "bounce" || typ == "complaint"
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
	typ := c.Query("type")
	if typ != "" && !validSuppressionType(typ) {
		fail(c, http.StatusBadRequest, "invalid_request", "type must be bounce, complaint or manual.")
		return
	}
	items, err := h.store.ListSuppressions(c.Request.Context(), keyOf(c).ProjectID, typ, c.Query("q"))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list suppressions. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, suppressionJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) createSuppression(c *gin.Context) {
	var req createSuppressionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid suppression JSON.")
		return
	}
	if req.Type == "" {
		req.Type = "manual"
	}
	if !validSuppressionType(req.Type) {
		fail(c, http.StatusBadRequest, "invalid_request", "type must be bounce, complaint or manual.")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if (req.Address == nil) == (req.Domain == nil) || reason == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "Give exactly one of address or domain, plus a reason.")
		return
	}
	if req.Address != nil {
		v := strings.TrimSpace(*req.Address)
		if len(v) > 320 {
			fail(c, http.StatusBadRequest, "invalid_request", "address must be at most 320 characters.")
			return
		}
		v = strings.ToLower(v)
		parsed, err := parseAddressList([]string{v})
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "address must be a valid email address.")
			return
		}
		v = parsed[0]
		req.Address = &v
	}
	if req.Domain != nil {
		v := strings.ToLower(strings.TrimSpace(*req.Domain))
		if len(v) > 253 || !suppressionDomain.MatchString(v) {
			fail(c, http.StatusBadRequest, "invalid_request", "domain must be a domain name, not an address or URL.")
			return
		}
		req.Domain = &v
	}
	sup, err := h.store.CreateSuppression(c.Request.Context(), keyOf(c).ProjectID, req.Type, req.Address, req.Domain, reason, req.Notes)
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
	v1.GET("/suppressions", need(apikey.Read), h.listSuppressions)
	v1.POST("/suppressions", need(apikey.Admin), h.createSuppression)
	v1.DELETE("/suppressions/:id", need(apikey.Admin), h.deleteSuppression)
}
