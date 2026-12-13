package api

import (
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var wildcardDomainRE = regexp.MustCompile(`^@([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// normalizeInboundAddress validates one registered form and returns it
// lowercased with its domain. Accepted: a full address, a plus-addressing
// base (the same full-address syntax), or a wildcard (*@domain). Display
// names and bare domains are rejected.
func normalizeInboundAddress(raw string) (string, string, string) {
	v := strings.ToLower(strings.TrimSpace(raw))
	const msg = "address must be a full email address, a plus-addressing base, or a wildcard (*@domain) of at most 320 characters."
	if v == "" || len([]rune(v)) > 320 {
		return "", "", msg
	}
	if strings.HasPrefix(v, "*@") {
		if !wildcardDomainRE.MatchString(v[1:]) {
			return "", "", msg
		}
		return v, v[2:], ""
	}
	parsed, err := mail.ParseAddress(v)
	if err != nil || parsed.Name != "" || parsed.Address != v || !strings.Contains(v, "@") {
		return "", "", msg
	}
	return v, v[strings.LastIndex(v, "@")+1:], ""
}

type createInboundAddressRequest struct {
	Address string `json:"address"`
}

func inboundAddressJSON(a store.InboundAddress) gin.H {
	return gin.H{"id": a.ID, "address": a.Address, "created_at": a.CreatedAt}
}

func (h *handlers) listInboundAddresses(c *gin.Context) {
	items, err := h.store.ListInboundAddresses(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list inbound addresses. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, inboundAddressJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) createInboundAddress(c *gin.Context) {
	var req createInboundAddressRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid inbound address JSON.")
		return
	}
	address, domain, msg := normalizeInboundAddress(req.Address)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	dom, err := h.store.DomainByName(c.Request.Context(), keyOf(c).ProjectID, domain)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !dom.Receiving) {
		fail(c, http.StatusBadRequest, "invalid_request", "The address domain must be a receiving domain in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the inbound address. Try again shortly.")
		return
	}
	a, err := h.store.CreateInboundAddress(c.Request.Context(), keyOf(c).ProjectID, address)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "inbound_address_exists", "That address is already registered in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the inbound address. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, inboundAddressJSON(a))
}

func (h *handlers) getInboundAddress(c *gin.Context) {
	a, err := h.store.GetInboundAddress(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound address with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound address. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, inboundAddressJSON(a))
}

func (h *handlers) deleteInboundAddress(c *gin.Context) {
	err := h.store.DeleteInboundAddress(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound address with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the inbound address. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerInboundAddressRoutes(v1 *gin.RouterGroup) {
	v1.GET("/inbound-addresses", need(apikey.InboundRead), h.listInboundAddresses)
	v1.POST("/inbound-addresses", need(apikey.InboundAdmin), h.createInboundAddress)
	v1.GET("/inbound-addresses/:id", need(apikey.InboundRead), h.getInboundAddress)
	v1.DELETE("/inbound-addresses/:id", need(apikey.InboundAdmin), h.deleteInboundAddress)
}
