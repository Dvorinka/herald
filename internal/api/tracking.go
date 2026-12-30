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

// machineKind classifies obvious automation (mail scanners, link previewers,
// monitoring, privacy proxies) from the User-Agent, using Mailgun-style
// vocabulary: "apple" (Mail Privacy Protection, UA exactly Mozilla/5.0),
// "gmail" (GoogleImageProxy), "generic" (other bots or a missing UA), or ""
// for a presumed human. It is a heuristic, documented as such: sophisticated
// prefetch that looks like a real client is counted as human; obvious bots
// are flagged, never silently dropped.
func machineKind(ua string) string {
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" {
		return "generic"
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "googleimageproxy") || strings.Contains(lower, "ggpht.com") {
		return "gmail"
	}
	if strings.EqualFold(trimmed, "Mozilla/5.0") {
		return "apple"
	}
	for _, m := range botUAMarkers {
		if strings.Contains(lower, m) {
			return "generic"
		}
	}
	return ""
}

func isBotUA(ua string) bool { return machineKind(ua) != "" }

// trackingEventData builds the event data for a pixel/click hit. Metadata
// collection is opt-in: with tracking_metadata off, no user-agent-derived
// flag is stored at all.
func trackingEventData(ts store.TrackingSettings, ua string) map[string]any {
	data := map[string]any{}
	if !ts.Metadata {
		return data
	}
	kind := machineKind(ua)
	data["bot"] = kind != ""
	if kind != "" {
		data["machine_kind"] = kind
	}
	return data
}

// trackingActive reports whether a hit should be recorded: the project must
// still have the collection point enabled when the request arrives (a
// recipient can open a message after the operator turned tracking off).
func (h *handlers) trackingActive(ctx context.Context, claims optintoken.Claims, channel string) (store.TrackingSettings, bool) {
	ts, err := h.store.TrackingSettings(ctx, claims.ProjectID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			h.log.ErrorContext(ctx, "read tracking settings for hit", "error", err)
		}
		return store.TrackingSettings{}, false
	}
	enabled := ts.Click
	purpose := "tracking.click"
	if channel == "open" {
		enabled = ts.Open
		purpose = "tracking.open"
	}
	if !enabled {
		return ts, false
	}
	// When the project requires consent, a single-recipient token carries the
	// contact id: consent withdrawn after send stops new hits immediately.
	if ts.RequireConsent && claims.ContactID != "" {
		ok, err := h.store.ContactConsentGranted(ctx, claims.ProjectID, claims.ContactID, purpose)
		if err != nil {
			h.log.ErrorContext(ctx, "read consent for hit", "error", err)
			return ts, false
		}
		if !ok {
			return ts, false
		}
	}
	return ts, true
}

func (h *handlers) registerTrackingRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/tracking", need(apikey.SettingsAdmin), h.getTracking)
	v1.PATCH("/settings/tracking", need(apikey.SettingsAdmin), h.patchTracking)
	v1.POST("/settings/tracking/verify", need(apikey.SettingsAdmin), h.verifyTrackingDomain)
	v1.GET("/tracking/links", need(apikey.StatsRead), h.listTrackingLinks)
}

type trackingSettings struct {
	TrackingEnabled         bool       `json:"tracking_enabled"`
	TrackingOpen            bool       `json:"tracking_open"`
	TrackingClick           bool       `json:"tracking_click"`
	TrackingPlaintext       bool       `json:"tracking_plaintext"`
	TrackingMetadata        bool       `json:"tracking_metadata"`
	TrackingRequireConsent  bool       `json:"tracking_require_consent"`
	TrackingDomain          *string    `json:"tracking_domain"`
	TrackingDomainStatus    string     `json:"tracking_domain_status"`
	TrackingDomainCheckedAt *time.Time `json:"tracking_domain_checked_at"`
	TrackingTargetHost      *string    `json:"tracking_target_host"`
	TrackingDomainCAA       []string   `json:"tracking_domain_caa,omitempty"`
}

func (h *handlers) caaFor(ctx context.Context, host string) []string {
	if h.lookupCAA == nil || host == "" {
		return nil
	}
	recs, err := h.lookupCAA(ctx, host)
	if err != nil {
		return nil
	}
	return recs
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
		TrackingOpen:            ts.Open,
		TrackingClick:           ts.Click,
		TrackingPlaintext:       ts.Plaintext,
		TrackingMetadata:        ts.Metadata,
		TrackingRequireConsent:  ts.RequireConsent,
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

// patchTracking applies a partial update: every omitted field keeps its
// value, and an explicit null tracking_domain clears the custom domain.
// tracking_enabled is the legacy all-or-nothing switch: true on its own
// turns open, click and metadata collection on; false turns everything off.
// The per-kind flags can be combined with it (or used alone).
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
	// Parse booleans explicitly so a wrong type is a clear 400.
	boolNames := []string{"tracking_enabled", "tracking_open", "tracking_click", "tracking_plaintext", "tracking_metadata", "tracking_require_consent"}
	vals := make(map[string]*bool, len(boolNames))
	for _, name := range boolNames {
		field, present := probe[name]
		if !present {
			continue
		}
		var v bool
		if err := json.Unmarshal(field, &v); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", name+" must be a boolean.")
			return
		}
		vals[name] = &v
	}
	kindPresent := vals["tracking_open"] != nil || vals["tracking_click"] != nil || vals["tracking_plaintext"] != nil || vals["tracking_metadata"] != nil
	requirePresent := vals["tracking_require_consent"] != nil
	flagPresent := kindPresent || requirePresent
	hasEnabled := vals["tracking_enabled"] != nil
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
	if !hasEnabled && !flagPresent && !hasDomain {
		fail(c, http.StatusBadRequest, "invalid_request", "Send a tracking flag and/or tracking_domain.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	if hasEnabled && !*vals["tracking_enabled"] {
		for _, name := range []string{"tracking_open", "tracking_click", "tracking_plaintext", "tracking_metadata"} {
			if vals[name] != nil && *vals[name] {
				fail(c, http.StatusBadRequest, "invalid_request", "tracking_enabled cannot be false while a tracking option is true.")
				return
			}
		}
	}
	if hasEnabled || flagPresent {
		cur, err := h.store.TrackingSettings(ctx, projectID)
		if err != nil {
			h.log.ErrorContext(ctx, "get tracking", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking settings. Try again shortly.")
			return
		}
		flags := store.TrackingFlags{Open: cur.Open, Click: cur.Click, Plaintext: cur.Plaintext, Metadata: cur.Metadata, RequireConsent: cur.RequireConsent}
		if hasEnabled {
			if !*vals["tracking_enabled"] {
				flags.Open, flags.Click, flags.Plaintext, flags.Metadata = false, false, false, false
			} else if !kindPresent {
				// Legacy switch: opening, clicking and metadata as before.
				flags.Open, flags.Click, flags.Metadata = true, true, true
				flags.Plaintext = false
			}
		}
		if v := vals["tracking_open"]; v != nil {
			flags.Open = *v
		}
		if v := vals["tracking_click"]; v != nil {
			flags.Click = *v
		}
		if v := vals["tracking_plaintext"]; v != nil {
			flags.Plaintext = *v
		}
		if v := vals["tracking_metadata"]; v != nil {
			flags.Metadata = *v
		}
		if v := vals["tracking_require_consent"]; v != nil {
			flags.RequireConsent = *v
		}
		if err := h.store.SetTrackingFlags(ctx, projectID, flags, actorOf(c)); err != nil {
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
	out := h.trackingJSON(ts)
	if ts.Domain != nil {
		out.TrackingDomainCAA = h.caaFor(ctx, *ts.Domain)
	}
	c.JSON(http.StatusOK, out)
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
	if ts, active := h.trackingActive(c.Request.Context(), claims, "open"); active {
		data := trackingEventData(ts, c.GetHeader("User-Agent"))
		if _, err := h.store.RecordEvent(c.Request.Context(), claims.ProjectID, "email.opened", "email", claims.EmailID, data); err != nil {
			h.log.ErrorContext(c.Request.Context(), "record open", "error", err)
		}
	}
	c.Data(http.StatusOK, "image/gif", trackingPixel)
}

// clickTarget resolves a click token's destination and event identity. New
// tokens carry a server-side tracking_links id; old tokens fall back to the
// signed URL claim. The link row is authoritative when present.
func (h *handlers) clickTarget(ctx context.Context, claims optintoken.Claims) (target, label, eventType, subjectType, subjectID, channel string) {
	target, label, channel = claims.URL, claims.Label, claims.Channel
	if channel == "" {
		channel = "email"
	}
	eventType, subjectType, subjectID = "email.clicked", "email", claims.EmailID
	if channel == "sms" {
		eventType, subjectType, subjectID = "sms.clicked", "sms_message", claims.MessageID
	} else if channel == "push" {
		eventType, subjectType, subjectID = "push.clicked", "push_message", claims.MessageID
	}
	if claims.LinkID != "" {
		link, err := h.store.GetTrackingLink(ctx, claims.ProjectID, claims.LinkID)
		if err == nil {
			target = link.TargetURL
			if link.Label != "" {
				label = link.Label
			}
			eventType, subjectType, subjectID = "email.clicked", "email", link.SubjectID
			switch link.Channel {
			case "sms":
				eventType, subjectType = "sms.clicked", "sms_message"
			case "push":
				eventType, subjectType = "push.clicked", "push_message"
			}
			channel = link.Channel
		} else if !errors.Is(err, store.ErrNotFound) {
			h.log.ErrorContext(ctx, "read tracking link", "error", err)
		}
	}
	return target, label, eventType, subjectType, subjectID, channel
}

// trackClick records the click event and redirects to the signed target URL.
func (h *handlers) trackClick(c *gin.Context) {
	c.Header("Cache-Control", "no-store, private")
	c.Header("Referrer-Policy", "no-referrer")
	ctx := c.Request.Context()
	claims, err := h.parseToken(c.Param("token"))
	if err != nil || claims.Purpose != optintoken.PurposeClick {
		c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("This link is no longer valid."))
		return
	}
	target, label, eventType, subjectType, subjectID, channel := h.clickTarget(ctx, claims)
	if !safeRedirectURL(target) {
		c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("This link is no longer valid."))
		return
	}
	if ts, active := h.trackingActive(ctx, claims, "click"); active {
		data := trackingEventData(ts, c.GetHeader("User-Agent"))
		data["url"] = target
		data["channel"] = channel
		if label != "" {
			data["label"] = label
		}
		if claims.LinkID != "" {
			data["link_id"] = claims.LinkID
		}
		if _, err := h.store.RecordEvent(ctx, claims.ProjectID, eventType, subjectType, subjectID, data); err != nil {
			h.log.ErrorContext(ctx, "record click", "error", err)
		}
	}
	c.Redirect(http.StatusFound, target)
}

type trackingLinkStatJSON struct {
	ID             string     `json:"id"`
	TargetURL      string     `json:"target_url"`
	Label          string     `json:"label"`
	Channel        string     `json:"channel"`
	SubjectType    string     `json:"subject_type"`
	SubjectID      string     `json:"subject_id"`
	Clicks         int        `json:"clicks"`
	HumanClicks    int        `json:"human_clicks"`
	UniqueClicks   int        `json:"unique_clicks"`
	FirstClickedAt *time.Time `json:"first_clicked_at"`
	LastClickedAt  *time.Time `json:"last_clicked_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

// listTrackingLinks returns per-link click stats, filtered by message_id
// (the email/SMS/push subject id) and/or channel.
func (h *handlers) listTrackingLinks(c *gin.Context) {
	ctx := c.Request.Context()
	stats, err := h.store.TrackingLinkStats(ctx, keyOf(c).ProjectID, strings.TrimSpace(c.Query("message_id")), strings.TrimSpace(c.Query("channel")))
	if err != nil {
		h.log.ErrorContext(ctx, "list tracking links", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read tracking links. Try again shortly.")
		return
	}
	out := make([]trackingLinkStatJSON, 0, len(stats))
	for _, s := range stats {
		out = append(out, trackingLinkStatJSON{
			ID: s.ID, TargetURL: s.TargetURL, Label: s.Label, Channel: s.Channel,
			SubjectType: s.SubjectType, SubjectID: s.SubjectID, Clicks: s.Clicks,
			HumanClicks: s.HumanClicks, UniqueClicks: s.UniqueClicks,
			FirstClickedAt: s.FirstClickedAt, LastClickedAt: s.LastClickedAt, CreatedAt: s.CreatedAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}
