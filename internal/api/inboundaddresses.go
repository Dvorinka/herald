package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"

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

const (
	// agentInboxDefaultTTL is the expiry generated agent inbox addresses get
	// when the caller sends neither expires_in nor expires_at.
	agentInboxDefaultTTL = time.Hour
	// agentInboxMaxTTLSeconds bounds explicit expiries at 30 days.
	agentInboxMaxTTLSeconds = 30 * 24 * 60 * 60
)

type createInboundAddressRequest struct {
	Address   string  `json:"address"`
	Domain    string  `json:"domain"`
	ExpiresIn *int    `json:"expires_in"`
	ExpiresAt *string `json:"expires_at"`
}

// inboundAddressExpiry turns expires_in (seconds from now) or expires_at
// (RFC3339 in the future) into one instant. Neither means no expiry.
func inboundAddressExpiry(expiresIn *int, expiresAt *string, now time.Time) (*time.Time, string) {
	rawAt := ""
	if expiresAt != nil {
		rawAt = strings.TrimSpace(*expiresAt)
	}
	if expiresIn != nil && rawAt != "" {
		return nil, "Use expires_in or expires_at, not both."
	}
	if expiresIn != nil {
		if *expiresIn < 1 || *expiresIn > agentInboxMaxTTLSeconds {
			return nil, "expires_in must be a whole number of seconds from 1 to 2592000."
		}
		t := now.Add(time.Duration(*expiresIn) * time.Second)
		return &t, ""
	}
	if rawAt != "" {
		t, err := time.Parse(time.RFC3339, rawAt)
		if err != nil || !t.After(now) {
			return nil, "expires_at must be an RFC3339 timestamp in the future."
		}
		utc := t.UTC()
		return &utc, ""
	}
	return nil, ""
}

func generateAgentInboxAddress(domain string) (string, error) {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "agent-" + hex.EncodeToString(b[:]) + "@" + domain, nil
}

func inboundAddressJSON(a store.InboundAddress) gin.H {
	expired := a.ExpiresAt != nil && !a.ExpiresAt.After(time.Now().UTC())
	return gin.H{"id": a.ID, "address": a.Address, "created_at": a.CreatedAt, "expires_at": a.ExpiresAt, "expired": expired}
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
	projectID := keyOf(c).ProjectID
	rawAddress := strings.TrimSpace(req.Address)
	rawDomain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.Domain), "."))
	if rawAddress != "" && rawDomain != "" {
		fail(c, http.StatusBadRequest, "invalid_request", "Provide either address or domain, not both.")
		return
	}
	if rawAddress == "" && rawDomain == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "address or domain is required.")
		return
	}
	now := time.Now().UTC()
	expiresAt, expiryMsg := inboundAddressExpiry(req.ExpiresIn, req.ExpiresAt, now)
	if expiryMsg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", expiryMsg)
		return
	}
	if rawAddress == "" {
		if len(rawDomain) > 253 || strings.ContainsAny(rawDomain, " @/\\<>") || !wildcardDomainRE.MatchString("@"+rawDomain) {
			fail(c, http.StatusBadRequest, "invalid_request", "domain must be a plain domain name like mail.example.com.")
			return
		}
		if expiresAt == nil {
			t := now.Add(agentInboxDefaultTTL)
			expiresAt = &t
		}
		if !h.requireReceivingDomain(c, projectID, rawDomain) {
			return
		}
		for attempt := 0; attempt < 3; attempt++ {
			address, err := generateAgentInboxAddress(rawDomain)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the inbound address. Try again shortly.")
				return
			}
			a, err := h.store.CreateInboundAddressWithExpiry(c.Request.Context(), projectID, address, expiresAt)
			if errors.Is(err, store.ErrExists) {
				continue
			}
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the inbound address. Try again shortly.")
				return
			}
			c.JSON(http.StatusCreated, inboundAddressJSON(a))
			return
		}
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create a unique inbound address. Try again shortly.")
		return
	}

	address, domain, msg := normalizeInboundAddress(rawAddress)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if !h.requireReceivingDomain(c, projectID, domain) {
		return
	}
	a, err := h.store.CreateInboundAddressWithExpiry(c.Request.Context(), projectID, address, expiresAt)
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

// requireReceivingDomain verifies domain is a receiving domain in the
// project, writing the 400/503 error itself when it is not.
func (h *handlers) requireReceivingDomain(c *gin.Context, projectID, domain string) bool {
	dom, err := h.store.DomainByName(c.Request.Context(), projectID, domain)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !dom.Receiving) {
		fail(c, http.StatusBadRequest, "invalid_request", "The address domain must be a receiving domain in this project.")
		return false
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the inbound address. Try again shortly.")
		return false
	}
	return true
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
