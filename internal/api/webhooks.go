package api

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/webhook"
)

const (
	webhookDescriptionMaxChars = 1024
	webhookMaxCustomHeaders    = 20
	webhookMaxHeaderKeyLen     = 128
	webhookMaxHeaderValLen     = 2048
)

type createWebhookEndpointRequest struct {
	URL            string            `json:"url"`
	Events         []string          `json:"events"`
	Description    string            `json:"description"`
	InboundInclude []string          `json:"inbound_include"`
	PayloadFormat  string            `json:"payload_format"`
	CustomHeaders  map[string]string `json:"custom_headers"`
}

type updateWebhookEndpointRequest struct {
	URL            *string            `json:"url"`
	Events         *[]string          `json:"events"`
	Description    *string            `json:"description"`
	InboundInclude *[]string          `json:"inbound_include"`
	PayloadFormat  *string            `json:"payload_format"`
	CustomHeaders  *map[string]string `json:"custom_headers"`
}

func normalizePayloadFormat(raw string) (string, bool) {
	f := strings.ToLower(strings.TrimSpace(raw))
	if !webhook.ValidPayloadFormat(f) {
		return "", false
	}
	if f == "" {
		return "herald", true
	}
	return f, true
}

func (h *handlers) validateAndSealCustomHeaders(hdrs map[string]string) ([]byte, string, int) {
	if len(hdrs) == 0 {
		return nil, "", 0
	}
	if len(hdrs) > webhookMaxCustomHeaders {
		return nil, "custom_headers may contain at most 20 entries.", http.StatusBadRequest
	}
	clean := make(map[string]string, len(hdrs))
	for k, v := range hdrs {
		name := strings.TrimSpace(k)
		if name == "" || len(name) > webhookMaxHeaderKeyLen || strings.ContainsAny(name, "\r\n\t :") {
			return nil, "custom_headers contains an invalid header name.", http.StatusBadRequest
		}
		if webhook.ReservedCustomHeader(name) {
			return nil, name + " is a reserved header and cannot be set in custom_headers.", http.StatusBadRequest
		}
		if len(v) > webhookMaxHeaderValLen || strings.ContainsAny(v, "\r\n") {
			return nil, "custom_headers value for " + name + " is invalid or exceeds 2048 bytes.", http.StatusBadRequest
		}
		clean[name] = v
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return nil, "custom_headers could not be encoded.", http.StatusBadRequest
	}
	sealed, err := secret.SealWith(h.secretKeyring, h.secretKey, raw)
	if err != nil {
		return nil, "Webhook custom headers cannot be encrypted with this configuration.", http.StatusServiceUnavailable
	}
	return sealed, "", 0
}

func (h *handlers) endpointJSON(ep store.WebhookEndpoint) gin.H {
	var disableAt any
	if ep.FailingSince != nil {
		disableAt = ep.FailingSince.Add(store.WebhookDisableAfter)
	}
	var rotationExpires any
	if ep.PreviousSecretExpiresAt != nil && time.Now().Before(*ep.PreviousSecretExpiresAt) {
		rotationExpires = ep.PreviousSecretExpiresAt
	}
	include := ep.InboundInclude
	if include == nil {
		include = []string{}
	}
	payloadFormat := ep.PayloadFormat
	if payloadFormat == "" {
		payloadFormat = "herald"
	}
	customHeaderNames := []string{}
	if len(ep.CustomHeadersEncrypted) > 0 {
		if raw, err := secret.OpenWith(h.secretKeyring, h.secretKey, ep.CustomHeadersEncrypted); err == nil {
			var hdrs map[string]string
			if json.Unmarshal(raw, &hdrs) == nil {
				customHeaderNames = webhook.HeaderNames(hdrs)
			}
		}
	}
	return gin.H{"id": ep.ID, "url": ep.URL, "description": ep.Description, "events": ep.Events, "inbound_include": include,
		"payload_format": payloadFormat, "custom_header_names": customHeaderNames,
		"status": ep.Status, "failing_since": ep.FailingSince, "old_secret_expires_at": rotationExpires,
		"disable_at": disableAt, "waiting": ep.Waiting, "created_at": ep.CreatedAt}
}

func validInboundInclude(v string) bool {
	return v == "raw" || v == "parsed" || v == "attachments"
}

// normalizeInboundInclude validates nothing; it dedupes preserving order and
// always returns a non-nil slice (an empty one clears the selection).
func normalizeInboundInclude(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func invalidInboundInclude(in []string) string {
	for _, v := range in {
		if !validInboundInclude(v) {
			return v
		}
	}
	return ""
}

func deliveryJSON(d store.WebhookDelivery) gin.H {
	attempts := []gin.H{}
	for _, a := range d.Attempts {
		attempts = append(attempts, gin.H{"n": a.N, "at": a.At, "status_code": a.StatusCode,
			"duration_ms": a.DurationMS, "error": a.Error})
	}
	return gin.H{"id": d.ID, "endpoint_id": d.EndpointID, "event_id": d.EventID, "event_type": d.EventType,
		"status": d.Status, "attempts": attempts, "max_attempts": d.MaxAttempts,
		"next_attempt_at": d.NextAttemptAt, "created_at": d.CreatedAt, "updated_at": d.UpdatedAt, "request_body": d.RequestBody,
		"response_body": d.ResponseBody}
}

var webhookEventActions = map[string]map[string]bool{
	"email": {
		"scheduled": true, "queued": true, "attempted": true, "suppression_checked": true,
		"sent": true, "delayed": true, "delivered": true, "bounced": true, "complained": true,
		"failed": true, "suppressed": true, "canceled": true, "test": true,
		"opened": true, "clicked": true, "replied": true,
	},
	"inbound": {
		"received": true, "stored": true, "duplicate": true, "failed": true,
		"routed": true, "route_failed": true, "dropped": true,
	},
	"domain": {
		"created": true, "updated": true, "deleted": true, "provider_changed": true,
		"verified": true, "failed": true, "degraded": true,
	},
	"webhook": {
		"test": true, "endpoint_disabled": true,
	},
	"contact": {
		"created": true, "updated": true, "deleted": true, "erased": true,
		"subscribed": true, "unsubscribed": true, "topics_updated": true,
	},
	"sms": {
		"queued": true, "scheduled": true, "sent": true, "delivered": true,
		"failed": true, "suppressed": true, "canceled": true,
		"received": true, "opted_out": true, "opted_in": true, "test": true,
	},
	"push": {
		"queued": true, "sent": true, "delivered": true, "failed": true,
		"canceled": true, "subscription_gone": true, "test": true,
	},
	"voice": {
		"queued": true, "ringing": true, "in_progress": true, "completed": true,
		"busy": true, "no_answer": true, "failed": true, "canceled": true,
		"suppressed": true, "received": true, "test": true,
	},
	"broadcast": {
		"created": true, "started": true, "paused": true, "resumed": true,
		"completed": true, "canceled": true,
	},
	"verification": {
		"created": true, "verified": true, "failed": true, "expired": true, "canceled": true,
	},
}

func validEventFilter(v string) bool {
	if v == "*" {
		return true
	}
	prefix, action, ok := strings.Cut(v, ".")
	if !ok || strings.Contains(action, ".") {
		return false
	}
	actions, exists := webhookEventActions[prefix]
	if !exists {
		return false
	}
	return action == "*" || actions[action]
}

func newWebhookSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "whsec_" + base64.StdEncoding.EncodeToString(b)
}

func validWebhookURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func validWebhookDescription(description string) bool {
	return utf8.RuneCountInString(description) <= webhookDescriptionMaxChars
}

func invalidEventFilter(events []string) string {
	for _, filter := range events {
		if !validEventFilter(filter) {
			return filter
		}
	}
	return ""
}

func (h *handlers) createWebhookEndpoint(c *gin.Context) {
	var req createWebhookEndpointRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid webhook endpoint JSON.")
		return
	}
	if !validWebhookURL(req.URL) || len(req.Events) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "url must be http or https and events must not be empty.")
		return
	}
	if !validWebhookDescription(req.Description) {
		fail(c, http.StatusBadRequest, "invalid_request", "description must be at most 1024 characters.")
		return
	}
	if bad := invalidInboundInclude(req.InboundInclude); bad != "" {
		fail(c, http.StatusBadRequest, "invalid_request", bad+" is not a valid inbound_include value (raw, parsed, attachments).")
		return
	}
	payloadFormat, ok := normalizePayloadFormat(req.PayloadFormat)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "payload_format must be one of herald, slack, discord, teams, pagerduty.")
		return
	}
	if err := h.webhookGuard.ValidateURL(c.Request.Context(), req.URL); err != nil {
		fail(c, http.StatusBadRequest, "invalid_webhook_url", "The webhook URL must resolve only to public IP addresses. Private, loopback, link-local and metadata-service addresses are blocked unless the operator explicitly allowlists them.")
		return
	}
	if filter := invalidEventFilter(req.Events); filter != "" {
		fail(c, http.StatusBadRequest, "invalid_event_filter", filter+" is not a valid event filter.")
		return
	}
	sealedHeaders, hdrErr, hdrStatus := h.validateAndSealCustomHeaders(req.CustomHeaders)
	if hdrStatus != 0 {
		code := "invalid_request"
		if hdrStatus == http.StatusServiceUnavailable {
			code = "unavailable"
		}
		fail(c, hdrStatus, code, hdrErr)
		return
	}
	sec := newWebhookSecret()
	sealed, err := secret.SealWith(h.secretKeyring, h.secretKey, []byte(sec))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Webhook secrets cannot be encrypted with this configuration.")
		return
	}
	ep, err := h.store.CreateWebhookEndpointWithOptions(c.Request.Context(), keyOf(c).ProjectID, req.URL, req.Description, req.Events, normalizeInboundInclude(req.InboundInclude), sealed, store.WebhookEndpointOptions{
		PayloadFormat:          payloadFormat,
		CustomHeadersEncrypted: sealedHeaders,
	}, actorOf(c))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the webhook endpoint. Try again shortly.")
		return
	}
	out := h.endpointJSON(ep)
	out["secret"] = sec
	c.JSON(http.StatusCreated, out)
}

func (h *handlers) listWebhookEndpoints(c *gin.Context) {
	eps, err := h.store.ListWebhookEndpoints(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list webhook endpoints. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, ep := range eps {
		data = append(data, h.endpointJSON(ep))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getWebhookEndpoint(c *gin.Context) {
	ep, err := h.store.GetWebhookEndpoint(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook endpoint with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the webhook endpoint. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.endpointJSON(ep))
}

func (h *handlers) updateWebhookEndpoint(c *gin.Context) {
	var req updateWebhookEndpointRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid webhook endpoint JSON.")
		return
	}
	if req.URL == nil && req.Events == nil && req.Description == nil && req.InboundInclude == nil && req.PayloadFormat == nil && req.CustomHeaders == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "At least one of url, events, description, inbound_include, payload_format or custom_headers is required.")
		return
	}
	var opts store.UpdateWebhookEndpointOptions
	if req.PayloadFormat != nil {
		pf, ok := normalizePayloadFormat(*req.PayloadFormat)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "payload_format must be one of herald, slack, discord, teams, pagerduty.")
			return
		}
		opts.PayloadFormat = &pf
	}
	if req.CustomHeaders != nil {
		opts.SetCustomHeaders = true
		if len(*req.CustomHeaders) > 0 {
			sealedHeaders, hdrErr, hdrStatus := h.validateAndSealCustomHeaders(*req.CustomHeaders)
			if hdrStatus != 0 {
				code := "invalid_request"
				if hdrStatus == http.StatusServiceUnavailable {
					code = "unavailable"
				}
				fail(c, hdrStatus, code, hdrErr)
				return
			}
			opts.CustomHeadersEncrypted = sealedHeaders
		}
	}
	var inboundInclude *[]string
	if req.InboundInclude != nil {
		if bad := invalidInboundInclude(*req.InboundInclude); bad != "" {
			fail(c, http.StatusBadRequest, "invalid_request", bad+" is not a valid inbound_include value (raw, parsed, attachments).")
			return
		}
		normalized := normalizeInboundInclude(*req.InboundInclude)
		inboundInclude = &normalized
	}
	if req.Description != nil && !validWebhookDescription(*req.Description) {
		fail(c, http.StatusBadRequest, "invalid_request", "description must be at most 1024 characters.")
		return
	}
	if req.URL != nil {
		if !validWebhookURL(*req.URL) {
			fail(c, http.StatusBadRequest, "invalid_request", "url must be http or https.")
			return
		}
		if err := h.webhookGuard.ValidateURL(c.Request.Context(), *req.URL); err != nil {
			fail(c, http.StatusBadRequest, "invalid_webhook_url", "The webhook URL must resolve only to public IP addresses. Private, loopback, link-local and metadata-service addresses are blocked unless the operator explicitly allowlists them.")
			return
		}
	}
	var events []string
	if req.Events != nil {
		if len(*req.Events) == 0 {
			fail(c, http.StatusBadRequest, "invalid_request", "events must not be empty.")
			return
		}
		if filter := invalidEventFilter(*req.Events); filter != "" {
			fail(c, http.StatusBadRequest, "invalid_event_filter", filter+" is not a valid event filter.")
			return
		}
		events = *req.Events
	}
	ep, err := h.store.UpdateWebhookEndpointWithOptions(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), req.URL, req.Description, events, inboundInclude, opts, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook endpoint with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the webhook endpoint. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.endpointJSON(ep))
}

func (h *handlers) deleteWebhookEndpoint(c *gin.Context) {
	err := h.store.DeleteWebhookEndpoint(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook endpoint with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the webhook endpoint. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) rotateWebhookEndpointSecret(c *gin.Context) {
	sec := newWebhookSecret()
	sealed, err := secret.SealWith(h.secretKeyring, h.secretKey, []byte(sec))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Webhook secrets cannot be encrypted with this configuration.")
		return
	}
	expiresAt := time.Now().UTC().Add(store.WebhookSecretRotationGrace)
	ep, err := h.store.RotateWebhookEndpointSecret(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), sealed, expiresAt, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook endpoint with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not rotate the webhook secret. Try again shortly.")
		return
	}
	out := h.endpointJSON(ep)
	out["secret"] = sec
	c.JSON(http.StatusOK, out)
}

func (h *handlers) testWebhookEndpoint(c *gin.Context) {
	projectID, endpointID := keyOf(c).ProjectID, c.Param("id")
	ep, err := h.store.GetWebhookEndpoint(c.Request.Context(), projectID, endpointID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook endpoint with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the webhook endpoint. Try again shortly.")
		return
	}
	ev, err := h.store.RecordEvent(c.Request.Context(), projectID, "webhook.test", "webhook_endpoint", ep.ID, map[string]any{
		"detail": "A test event requested through the API", "endpoint_id": ep.ID,
	})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the test event. Try again shortly.")
		return
	}
	d, err := h.store.DeliveryForEvent(c.Request.Context(), projectID, ep.ID, ev.ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "The test delivery could not be read. Try again shortly.")
		return
	}
	c.JSON(http.StatusAccepted, deliveryJSON(d))
}

func (h *handlers) listWebhookDeliveries(c *gin.Context) {
	projectID, endpointID := keyOf(c).ProjectID, c.Param("id")
	if _, err := h.store.GetWebhookEndpoint(c.Request.Context(), projectID, endpointID); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook endpoint with that id in this project.")
		return
	}
	ds, next, err := h.store.ListWebhookDeliveries(c.Request.Context(), projectID, endpointID, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list webhook deliveries. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, d := range ds {
		data = append(data, deliveryJSON(d))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getWebhookDelivery(c *gin.Context) {
	d, err := h.store.GetWebhookDelivery(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook delivery with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the webhook delivery. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, deliveryJSON(d))
}

const maxBulkWebhookReplay = 100

var webhookDeliveryStatuses = map[string]bool{"delivered": true, "retrying": true, "failed": true, "pending": true}

type bulkWebhookReplayRequest struct {
	After  *string `json:"after"`
	Before *string `json:"before"`
	Status *string `json:"status"`
	DryRun bool    `json:"dry_run"`
}

// replayWebhookEndpointDeliveries resets matching deliveries to pending,
// oldest first, at most maxBulkWebhookReplay per call. A dry run previews
// the match count without replaying, for the dashboard's count dialog.
func (h *handlers) replayWebhookEndpointDeliveries(c *gin.Context) {
	projectID, endpointID := keyOf(c).ProjectID, c.Param("id")
	if _, err := h.store.GetWebhookEndpoint(c.Request.Context(), projectID, endpointID); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook endpoint with that id in this project.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the webhook endpoint. Try again shortly.")
		return
	}
	var req bulkWebhookReplayRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	filter := store.BulkReplayFilter{}
	if req.Status != nil {
		if !webhookDeliveryStatuses[*req.Status] {
			fail(c, http.StatusBadRequest, "invalid_filter", "status must be one of delivered, retrying, failed, pending.")
			return
		}
		filter.Status = *req.Status
	}
	parse := func(raw *string) (*time.Time, bool) {
		if raw == nil {
			return nil, true
		}
		t, err := time.Parse(time.RFC3339, *raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", "after and before must be RFC 3339 timestamps.")
			return nil, false
		}
		return &t, true
	}
	after, ok := parse(req.After)
	if !ok {
		return
	}
	before, ok := parse(req.Before)
	if !ok {
		return
	}
	if after != nil && before != nil && !after.Before(*before) {
		fail(c, http.StatusBadRequest, "invalid_filter", "after must be before before.")
		return
	}
	filter.After, filter.Before = after, before
	matched, replayed, err := h.store.ReplayWebhookDeliveries(c.Request.Context(), projectID, endpointID, filter, maxBulkWebhookReplay, req.DryRun)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not replay the webhook deliveries. Try again shortly.")
		return
	}
	code := http.StatusAccepted
	if req.DryRun {
		code = http.StatusOK
	}
	c.JSON(code, gin.H{"matched": matched, "replayed": replayed, "truncated": matched > maxBulkWebhookReplay})
}

func (h *handlers) replayWebhookDelivery(c *gin.Context) {
	d, err := h.store.ReplayWebhookDelivery(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no webhook delivery with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not replay the webhook delivery. Try again shortly.")
		return
	}
	c.JSON(http.StatusAccepted, deliveryJSON(d))
}

func (h *handlers) webhookPublicKeysBody() gin.H {
	keys := make([]gin.H, 0, len(h.webhookPQKeys))
	for i, kp := range h.webhookPQKeys {
		status := "previous"
		if i == 0 {
			status = "active"
		}
		keys = append(keys, gin.H{
			"key_id":     kp.KeyID,
			"algorithm":  pqc.MLDSA65Algorithm,
			"public_key": kp.PublicB64,
			"status":     status,
		})
	}
	return gin.H{
		"algorithm": pqc.MLDSA65Algorithm,
		"context":   pqc.WebhookSignatureCtx,
		"keys":      keys,
	}
}

func (h *handlers) listWebhookPublicKeys(c *gin.Context) {
	c.JSON(http.StatusOK, h.webhookPublicKeysBody())
}

func (h *handlers) getWellKnownWebhookKeys(c *gin.Context) {
	c.Header("Cache-Control", "public, max-age=300")
	c.JSON(http.StatusOK, h.webhookPublicKeysBody())
}

func (h *handlers) registerWellKnownWebhookKeysRoute(r *gin.Engine) {
	r.GET("/.well-known/herald-webhook-keys.json", h.getWellKnownWebhookKeys)
}

func (h *handlers) registerWebhookRoutes(v1 *gin.RouterGroup) {
	v1.GET("/webhook-endpoints/public-keys", need(apikey.WebhooksRead), h.listWebhookPublicKeys)
	v1.POST("/webhook-endpoints", need(apikey.WebhooksWrite), h.createWebhookEndpoint)
	v1.GET("/webhook-endpoints", need(apikey.WebhooksRead), h.listWebhookEndpoints)
	v1.GET("/webhook-endpoints/:id", need(apikey.WebhooksRead), h.getWebhookEndpoint)
	v1.PATCH("/webhook-endpoints/:id", need(apikey.WebhooksWrite), h.updateWebhookEndpoint)
	v1.DELETE("/webhook-endpoints/:id", need(apikey.WebhooksWrite), h.deleteWebhookEndpoint)
	v1.POST("/webhook-endpoints/:id/rotate-secret", need(apikey.WebhooksWrite), h.rotateWebhookEndpointSecret)
	v1.POST("/webhook-endpoints/:id/test", need(apikey.WebhooksWrite), h.testWebhookEndpoint)
	v1.GET("/webhook-endpoints/:id/deliveries", need(apikey.WebhooksRead), h.listWebhookDeliveries)
	v1.POST("/webhook-endpoints/:id/replay", need(apikey.WebhooksWrite), h.replayWebhookEndpointDeliveries)
	v1.GET("/webhook-deliveries/:id", need(apikey.WebhooksRead), h.getWebhookDelivery)
	v1.POST("/webhook-deliveries/:id/replay", need(apikey.WebhooksWrite), h.replayWebhookDelivery)
}
