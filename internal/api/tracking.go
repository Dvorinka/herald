package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/dnscheck"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/store"
)

// trackingPixel is a 1x1 transparent GIF.
var trackingPixel = func() []byte {
	b, _ := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7")
	return b
}()

var botUAMarkers = []string{
	"bot", "crawler", "spider", "preview", "scanner", "headless",
	"monitor", "pingdom", "uptimerobot", "googleimageproxy", "yandex",
}

// isBotUA flags obvious automation (mail scanners, link previewers,
// monitoring). It is a heuristic, documented as such: sophisticated
// prefetch (notably Apple MPP's proxy) often looks like a real client and
// will be counted as human; obvious bots are flagged, never silently dropped.
func isBotUA(ua string) bool {
	if strings.TrimSpace(ua) == "" {
		return true
	}
	lower := strings.ToLower(ua)
	for _, m := range botUAMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func (h *handlers) registerTrackingRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/tracking", need(apikey.SettingsAdmin), h.getTracking)
	v1.PATCH("/settings/tracking", need(apikey.SettingsAdmin), h.patchTracking)
	v1.POST("/settings/tracking/verify", need(apikey.SettingsAdmin), h.verifyTrackingDomain)
}

type trackingSettings struct {
	TrackingEnabled         bool       `json:"tracking_enabled"`
	TrackingDomain          *string    `json:"tracking_domain"`
	TrackingDomainStatus    string     `json:"tracking_domain_status"`
	TrackingDomainCheckedAt *time.Time `json:"tracking_domain_checked_at"`
	TrackingTargetHost      *string    `json:"tracking_target_host"`
}

func lookupCNAMEs(ctx context.Context, host string) (string, error) {
	return dnscheck.LookupCNAME(ctx, host)
}

// trackingTargetHost is the hostname custom tracking domains CNAME to:
// the host of the instance public URL, lowercased without a trailing dot.
func trackingTargetHost(publicURL string) string {
	if strings.TrimSpace(publicURL) == "" {
		return ""
	}
	u, err := url.Parse(publicURL)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func (h *handlers) trackingJSON(ts store.TrackingSettings) trackingSettings {
	var domain, target *string
	if ts.Domain != nil {
		domain = ts.Domain
	}
	if host := trackingTargetHost(h.publicURL); host != "" {
		target = &host
	}
	status := ts.Status
	if status == "" {
		status = "unset"
	}
	return trackingSettings{
		TrackingEnabled:         ts.Enabled,
		TrackingDomain:          domain,
		TrackingDomainStatus:    status,
		TrackingDomainCheckedAt: ts.CheckedAt,
		TrackingTargetHost:      target,
	}
}

func (h *handlers) getTracking(c *gin.Context) {
	ts, err := h.store.TrackingSettings(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.trackingJSON(ts))
}

// patchTracking applies a partial update: tracking_enabled and
// tracking_domain are independent, omitted fields keep their values, and
// an explicit null tracking_domain clears the custom domain.
func (h *handlers) patchTracking(c *gin.Context) {
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, (1<<20)+1))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid tracking JSON.")
		return
	}
	if len(data) > 1<<20 {
		fail(c, http.StatusRequestEntityTooLarge, "request_too_large", "The request body exceeds the 1 MiB limit.")
		return
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid tracking JSON.")
		return
	}
	var enabled *bool
	if field, present := probe["tracking_enabled"]; present {
		var v bool
		if err := json.Unmarshal(field, &v); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "tracking_enabled must be a boolean.")
			return
		}
		enabled = &v
	}
	hasDomain := false
	var domain *string
	if field, present := probe["tracking_domain"]; present {
		hasDomain = true
		if string(field) != "null" {
			var s string
			if err := json.Unmarshal(field, &s); err != nil {
				fail(c, http.StatusBadRequest, "invalid_tracking_domain", "tracking_domain must be a hostname or null.")
				return
			}
			s = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(s, ".")))
			if !domainName.MatchString(s) {
				fail(c, http.StatusBadRequest, "invalid_tracking_domain", "tracking_domain must be a lowercase DNS domain such as track.example.com.")
				return
			}
			domain = &s
		}
	}
	if enabled == nil && !hasDomain {
		fail(c, http.StatusBadRequest, "invalid_request", "Send tracking_enabled and/or tracking_domain.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	if enabled != nil {
		if err := h.store.SetTrackingEnabled(ctx, projectID, *enabled, actorOf(c)); err != nil {
			h.log.ErrorContext(ctx, "set tracking", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update tracking settings. Try again shortly.")
			return
		}
	}
	if hasDomain {
		if err := h.store.SetTrackingDomain(ctx, projectID, domain, actorOf(c)); err != nil {
			h.log.ErrorContext(ctx, "set tracking domain", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update tracking settings. Try again shortly.")
			return
		}
	}
	ts, err := h.store.TrackingSettings(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "get tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.trackingJSON(ts))
}

// verifyTrackingDomain runs the live CNAME check and persists the outcome
// like domain verification: a match verifies, a definite mismatch fails,
// and a resolver failure (anything but not-found) changes nothing.
func (h *handlers) verifyTrackingDomain(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	ts, err := h.store.TrackingSettings(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "get tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
		return
	}
	if ts.Domain == nil || *ts.Domain == "" {
		fail(c, http.StatusUnprocessableEntity, "tracking_domain_not_set", "Set tracking_domain before verifying it.")
		return
	}
	target := trackingTargetHost(h.publicURL)
	if target == "" {
		fail(c, http.StatusUnprocessableEntity, "public_url_not_configured", "HERALD_PUBLIC_URL is not set, so there is no tracking host to point a CNAME at.")
		return
	}
	cname, err := h.lookupCNAME(ctx, *ts.Domain)
	status := "failed"
	if err != nil {
		var dnsErr *net.DNSError
		if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
			c.JSON(http.StatusOK, h.trackingJSON(ts))
			return
		}
	} else if strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cname)), ".") == target {
		status = "verified"
	}
	if err := h.store.MarkTrackingDomainChecked(ctx, projectID, status); err != nil {
		h.log.ErrorContext(ctx, "mark tracking domain checked", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save the DNS check. Try again shortly.")
		return
	}
	ts, err = h.store.TrackingSettings(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "get tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.trackingJSON(ts))
}

func safeRedirectURL(raw string) bool {
	if raw == "" {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// trackOpen serves the 1px pixel and records email.opened.
func (h *handlers) trackOpen(c *gin.Context) {
	c.Header("Cache-Control", "no-store, private")
	c.Header("Referrer-Policy", "no-referrer")
	token := strings.TrimSuffix(c.Param("token"), ".gif")
	claims, err := h.parseToken(token)
	if err != nil || claims.Purpose != optintoken.PurposeOpen {
		c.Data(http.StatusNotFound, "image/gif", trackingPixel)
		return
	}
	data := map[string]any{"bot": isBotUA(c.GetHeader("User-Agent"))}
	if _, err := h.store.RecordEvent(c.Request.Context(), claims.ProjectID, "email.opened", "email", claims.EmailID, data); err != nil {
		h.log.ErrorContext(c.Request.Context(), "record open", "error", err)
	}
	c.Data(http.StatusOK, "image/gif", trackingPixel)
}

// trackClick records email.clicked and redirects to the signed target URL.
func (h *handlers) trackClick(c *gin.Context) {
	c.Header("Cache-Control", "no-store, private")
	c.Header("Referrer-Policy", "no-referrer")
	claims, err := h.parseToken(c.Param("token"))
	if err != nil || claims.Purpose != optintoken.PurposeClick || !safeRedirectURL(claims.URL) {
		c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("This link is no longer valid."))
		return
	}
	data := map[string]any{"bot": isBotUA(c.GetHeader("User-Agent")), "url": claims.URL}
	if _, err := h.store.RecordEvent(c.Request.Context(), claims.ProjectID, "email.clicked", "email", claims.EmailID, data); err != nil {
		h.log.ErrorContext(c.Request.Context(), "record click", "error", err)
	}
	c.Redirect(http.StatusFound, claims.URL)
}
