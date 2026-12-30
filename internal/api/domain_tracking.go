package api

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

type domainTrackingSettings struct {
	DomainID                string     `json:"domain_id"`
	TrackingOpen            *bool      `json:"tracking_open"`
	TrackingClick           *bool      `json:"tracking_click"`
	TrackingPlaintext       *bool      `json:"tracking_plaintext"`
	TrackingMetadata        *bool      `json:"tracking_metadata"`
	TrackingRequireConsent  *bool      `json:"tracking_require_consent"`
	TrackingDomain          *string    `json:"tracking_domain"`
	TrackingDomainStatus    string     `json:"tracking_domain_status"`
	TrackingDomainCheckedAt *time.Time `json:"tracking_domain_checked_at"`
	TrackingTargetHost      *string    `json:"tracking_target_host"`
	TrackingDomainCAA       []string   `json:"tracking_domain_caa,omitempty"`
}

func (h *handlers) domainTrackingJSON(d store.Domain) domainTrackingSettings {
	status := d.TrackingDomainStatus
	if status == "" {
		status = "unset"
	}
	var target *string
	if host := trackingTargetHost(h.publicURL); host != "" {
		target = &host
	}
	return domainTrackingSettings{
		DomainID: d.ID, TrackingOpen: d.TrackingOpen, TrackingClick: d.TrackingClick,
		TrackingPlaintext: d.TrackingPlaintext, TrackingMetadata: d.TrackingMetadata,
		TrackingRequireConsent: d.TrackingRequireConsent, TrackingDomain: d.TrackingDomain,
		TrackingDomainStatus: status, TrackingDomainCheckedAt: d.TrackingDomainChecked,
		TrackingTargetHost: target,
	}
}

func (h *handlers) registerDomainTrackingRoutes(v1 *gin.RouterGroup) {
	v1.GET("/domains/:id/tracking", need(apikey.DomainsRead), h.getDomainTracking)
	v1.PATCH("/domains/:id/tracking", need(apikey.DomainsWrite), h.patchDomainTracking)
	v1.POST("/domains/:id/tracking/verify", need(apikey.DomainsWrite), h.verifyDomainTracking)
}

func (h *handlers) getDomainTracking(c *gin.Context) {
	ctx := c.Request.Context()
	d, err := h.store.GetDomain(ctx, keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read domain tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read domain tracking settings. Try again shortly.")
		return
	}
	out := h.domainTrackingJSON(d)
	if d.TrackingDomain != nil {
		out.TrackingDomainCAA = h.caaFor(ctx, *d.TrackingDomain)
	}
	c.JSON(http.StatusOK, out)
}

// patchDomainTracking applies a partial override: omitted fields keep their
// current overrides, null clears an override back to the project setting.
func (h *handlers) patchDomainTracking(c *gin.Context) {
	ctx := c.Request.Context()
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid tracking JSON.")
		return
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid tracking JSON.")
		return
	}
	projectID := keyOf(c).ProjectID
	d, err := h.store.GetDomain(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read domain tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read domain tracking settings. Try again shortly.")
		return
	}
	vals := store.DomainTrackingValues{
		Open: d.TrackingOpen, Click: d.TrackingClick, Plaintext: d.TrackingPlaintext,
		Metadata: d.TrackingMetadata, RequireConsent: d.TrackingRequireConsent, Domain: d.TrackingDomain,
	}
	changed := false
	boolFields := []struct {
		name string
		dst  **bool
	}{
		{"tracking_open", &vals.Open}, {"tracking_click", &vals.Click},
		{"tracking_plaintext", &vals.Plaintext}, {"tracking_metadata", &vals.Metadata},
		{"tracking_require_consent", &vals.RequireConsent},
	}
	for _, f := range boolFields {
		raw, present := probe[f.name]
		if !present {
			continue
		}
		changed = true
		if string(raw) == "null" {
			*f.dst = nil
			continue
		}
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", f.name+" must be a boolean or null.")
			return
		}
		*f.dst = &v
	}
	if raw, present := probe["tracking_domain"]; present {
		changed = true
		if string(raw) == "null" {
			vals.Domain = nil
		} else {
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				fail(c, http.StatusBadRequest, "invalid_tracking_domain", "tracking_domain must be a hostname or null.")
				return
			}
			s = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(s, ".")))
			if !domainName.MatchString(s) {
				fail(c, http.StatusBadRequest, "invalid_tracking_domain", "tracking_domain must be a lowercase DNS domain such as track.example.com.")
				return
			}
			vals.Domain = &s
		}
	}
	if !changed {
		fail(c, http.StatusBadRequest, "invalid_request", "Send a tracking flag and/or tracking_domain.")
		return
	}
	d, err = h.store.SetDomainTracking(ctx, projectID, d.ID, vals, actorOf(c))
	if err != nil {
		h.log.ErrorContext(ctx, "set domain tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update domain tracking settings. Try again shortly.")
		return
	}
	out := h.domainTrackingJSON(d)
	if d.TrackingDomain != nil {
		out.TrackingDomainCAA = h.caaFor(ctx, *d.TrackingDomain)
	}
	c.JSON(http.StatusOK, out)
}

func (h *handlers) verifyDomainTracking(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	d, err := h.store.GetDomain(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read domain tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read domain tracking settings. Try again shortly.")
		return
	}
	if d.TrackingDomain == nil || *d.TrackingDomain == "" {
		fail(c, http.StatusUnprocessableEntity, "tracking_domain_not_set", "Set tracking_domain before verifying it.")
		return
	}
	target := trackingTargetHost(h.publicURL)
	if target == "" {
		fail(c, http.StatusUnprocessableEntity, "public_url_not_configured", "HERALD_PUBLIC_URL is not set, so there is no tracking host to point a CNAME at.")
		return
	}
	cname, err := h.lookupCNAME(ctx, *d.TrackingDomain)
	status := "failed"
	if err != nil {
		var dnsErr *net.DNSError
		if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
			out := h.domainTrackingJSON(d)
			out.TrackingDomainCAA = h.caaFor(ctx, *d.TrackingDomain)
			c.JSON(http.StatusOK, out)
			return
		}
	} else if strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cname)), ".") == target {
		status = "verified"
	}
	d, err = h.store.MarkDomainTrackingChecked(ctx, projectID, d.ID, status)
	if err != nil {
		h.log.ErrorContext(ctx, "mark domain tracking checked", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save the DNS check. Try again shortly.")
		return
	}
	out := h.domainTrackingJSON(d)
	out.TrackingDomainCAA = h.caaFor(ctx, *d.TrackingDomain)
	c.JSON(http.StatusOK, out)
}
