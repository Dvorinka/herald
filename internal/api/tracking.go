package api

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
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
	v1.GET("/settings/tracking", need(apikey.Admin), h.getTracking)
	v1.PATCH("/settings/tracking", need(apikey.Admin), h.patchTracking)
}

type trackingSettings struct {
	TrackingEnabled bool `json:"tracking_enabled"`
}

func (h *handlers) getTracking(c *gin.Context) {
	enabled, err := h.store.TrackingEnabled(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, trackingSettings{TrackingEnabled: enabled})
}

func (h *handlers) patchTracking(c *gin.Context) {
	var req trackingSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "tracking_enabled (boolean) is required.")
		return
	}
	if err := h.store.SetTrackingEnabled(c.Request.Context(), keyOf(c).ProjectID, req.TrackingEnabled, actorOf(c)); err != nil {
		h.log.ErrorContext(c.Request.Context(), "set tracking", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update tracking settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, req)
}

// trackOpen serves the 1px pixel and records email.opened.
func (h *handlers) trackOpen(c *gin.Context) {
	token := strings.TrimSuffix(c.Param("token"), ".gif")
	claims, err := optintoken.Parse(h.tokenKey(), token)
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
	claims, err := optintoken.Parse(h.tokenKey(), c.Param("token"))
	if err != nil || claims.Purpose != optintoken.PurposeClick || claims.URL == "" {
		c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("This link is no longer valid."))
		return
	}
	data := map[string]any{"bot": isBotUA(c.GetHeader("User-Agent")), "url": claims.URL}
	if _, err := h.store.RecordEvent(c.Request.Context(), claims.ProjectID, "email.clicked", "email", claims.EmailID, data); err != nil {
		h.log.ErrorContext(c.Request.Context(), "record click", "error", err)
	}
	c.Redirect(http.StatusFound, claims.URL)
}
