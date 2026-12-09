package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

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
	items, err := h.store.ListSuppressions(c.Request.Context(), keyOf(c).ProjectID, c.Query("type"))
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
	if req.Type != "manual" && req.Type != "bounce" && req.Type != "complaint" {
		fail(c, http.StatusBadRequest, "invalid_request", "type must be bounce, complaint or manual.")
		return
	}
	if (req.Address == nil) == (req.Domain == nil) || strings.TrimSpace(req.Reason) == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "Give exactly one of address or domain, plus a reason.")
		return
	}
	if req.Address != nil {
		v := strings.ToLower(strings.TrimSpace(*req.Address))
		if _, err := parseAddressList([]string{v}); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "address must be a valid email address.")
			return
		}
		req.Address = &v
	}
	if req.Domain != nil {
		v := strings.ToLower(strings.TrimSpace(*req.Domain))
		if v == "" || strings.ContainsAny(v, "@/ ") {
			fail(c, http.StatusBadRequest, "invalid_request", "domain must be a domain name, not an address or URL.")
			return
		}
		req.Domain = &v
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
