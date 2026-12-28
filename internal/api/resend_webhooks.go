package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// Resend webhook event names and their herald filter equivalents.
// Most names are identical; the divergences are translated here
// (and inverted when serializing endpoints back to Resend shape).
// Events with no herald equivalent at all (inbox.*) are rejected
// at the compat layer rather than stored as dead filters.
var resendToHeraldEvents = map[string]string{
	"email.sent":             "email.sent",
	"email.delivered":        "email.delivered",
	"email.bounced":          "email.bounced",
	"email.complained":       "email.complained",
	"email.opened":           "email.opened",
	"email.clicked":          "email.clicked",
	"email.failed":           "email.failed",
	"email.scheduled":        "email.scheduled",
	"email.suppressed":       "email.suppressed",
	"email.delivery_delayed": "email.delayed",
	"email.received":         "inbound.received",
	"domain.created":         "domain.created",
	"domain.updated":         "domain.updated",
	"domain.deleted":         "domain.deleted",
	"contact.created":        "contact.created",
	"contact.updated":        "contact.updated",
	"contact.deleted":        "contact.deleted",
	"contact.topics.updated": "contact.topics.updated",
	"suppression.added":      "suppression.added",
	"suppression.removed":    "suppression.removed",
	"topic.created":          "topic.created",
	"topic.updated":          "topic.updated",
	"topic.deleted":          "topic.deleted",
}

var heraldToResendEvents = func() map[string]string {
	out := make(map[string]string, len(resendToHeraldEvents))
	for r, h := range resendToHeraldEvents {
		out[h] = r
	}
	return out
}()

// translateResendEvents validates Resend event names and returns
// the herald filters to store.
func translateResendEvents(events []string) ([]string, string) {
	out := make([]string, 0, len(events))
	for _, e := range events {
		h, ok := resendToHeraldEvents[strings.TrimSpace(e)]
		if !ok {
			return nil, strings.TrimSpace(e)
		}
		out = append(out, h)
	}
	return out, ""
}

func resendEventNames(filters []string) []string {
	out := make([]string, 0, len(filters))
	for _, f := range filters {
		if r, ok := heraldToResendEvents[f]; ok {
			out = append(out, r)
		} else {
			out = append(out, f)
		}
	}
	return out
}

func resendWebhookJSON(ep store.WebhookEndpoint) gin.H {
	status := ep.Status
	if status != "enabled" {
		status = "disabled"
	}
	return gin.H{
		"object":     "webhook",
		"id":         ep.ID,
		"created_at": ep.CreatedAt,
		"status":     status,
		"endpoint":   ep.URL,
		"events":     resendEventNames(ep.Events),
	}
}

type resendCreateWebhookRequest struct {
	Endpoint string   `json:"endpoint"`
	Events   []string `json:"events"`
}

func (h *handlers) resendCreateWebhook(c *gin.Context) {
	var req resendCreateWebhookRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid webhook JSON.")
		return
	}
	endpoint := strings.TrimSpace(req.Endpoint)
	if !validWebhookURL(endpoint) || len(req.Events) == 0 {
		resendFail(c, http.StatusBadRequest, "invalid_request", "endpoint must be an http(s) URL and events must not be empty.")
		return
	}
	if err := h.webhookGuard.ValidateURL(c.Request.Context(), endpoint); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_webhook_url", "The webhook URL must resolve only to public IP addresses.")
		return
	}
	events, bad := translateResendEvents(req.Events)
	if bad != "" {
		resendFail(c, http.StatusUnprocessableEntity, "invalid_event", bad+" is not a supported Resend event type for this instance.")
		return
	}
	sec := newWebhookSecret()
	sealed, err := secret.SealWith(h.secretKeyring, h.secretKey, []byte(sec))
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Webhook secrets cannot be encrypted with this configuration.")
		return
	}
	ep, err := h.store.CreateWebhookEndpoint(c.Request.Context(), keyOf(c).ProjectID, endpoint, "", events, nil, sealed, actorOf(c))
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the webhook. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"object": "webhook", "id": ep.ID, "signing_secret": sec})
}

func (h *handlers) resendListWebhooks(c *gin.Context) {
	eps, err := h.store.ListWebhookEndpoints(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list webhooks. Try again shortly.")
		return
	}
	// eps is newest-first (created_at DESC, id DESC), matching
	// Resend's ordering; slice the after/before window from it.
	limit := 20
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			resendFail(c, http.StatusBadRequest, "invalid_request", "limit must be a number between 1 and 100.")
			return
		}
		limit = n
	}
	if limit > 100 {
		limit = 100
	}
	after := c.Query("after")
	before := c.Query("before")
	if after != "" && before != "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", "after and before cannot be used together.")
		return
	}
	idxOf := func(id string) int {
		for i, ep := range eps {
			if ep.ID == id {
				return i
			}
		}
		return -1
	}
	start := 0
	if after != "" {
		i := idxOf(after)
		if i < 0 {
			resendFail(c, http.StatusBadRequest, "invalid_request", "after webhook id not found.")
			return
		}
		start = i + 1
	}
	end := len(eps)
	if before != "" {
		i := idxOf(before)
		if i < 0 {
			resendFail(c, http.StatusBadRequest, "invalid_request", "before webhook id not found.")
			return
		}
		end = i
	}
	if start > end {
		start = end
	}
	page := eps[start:end]
	hasMore := len(page) > limit
	if hasMore {
		page = page[:limit]
	}
	data := []gin.H{}
	for _, ep := range page {
		data = append(data, resendWebhookJSON(ep))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": hasMore, "data": data})
}

func (h *handlers) resendGetWebhook(c *gin.Context) {
	ep, err := h.store.GetWebhookEndpoint(c.Request.Context(), keyOf(c).ProjectID, c.Param("webhook_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "The webhook does not exist.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the webhook. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, resendWebhookJSON(ep))
}

type resendUpdateWebhookRequest struct {
	Endpoint *string   `json:"endpoint"`
	Events   *[]string `json:"events"`
	Status   *string   `json:"status"`
}

func (h *handlers) resendUpdateWebhook(c *gin.Context) {
	var req resendUpdateWebhookRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid webhook JSON.")
		return
	}
	if req.Endpoint == nil && req.Events == nil && req.Status == nil {
		resendFail(c, http.StatusBadRequest, "invalid_request", "At least one of endpoint, events or status is required.")
		return
	}
	var events []string
	if req.Endpoint != nil {
		endpoint := strings.TrimSpace(*req.Endpoint)
		if !validWebhookURL(endpoint) {
			resendFail(c, http.StatusBadRequest, "invalid_request", "endpoint must be an http(s) URL.")
			return
		}
		if err := h.webhookGuard.ValidateURL(c.Request.Context(), endpoint); err != nil {
			resendFail(c, http.StatusBadRequest, "invalid_webhook_url", "The webhook URL must resolve only to public IP addresses.")
			return
		}
		req.Endpoint = &endpoint
	}
	if req.Events != nil {
		if len(*req.Events) == 0 {
			resendFail(c, http.StatusBadRequest, "invalid_request", "events must not be empty.")
			return
		}
		translated, bad := translateResendEvents(*req.Events)
		if bad != "" {
			resendFail(c, http.StatusUnprocessableEntity, "invalid_event", bad+" is not a supported Resend event type for this instance.")
			return
		}
		events = translated
	}
	if req.Status != nil && *req.Status != "enabled" && *req.Status != "disabled" {
		resendFail(c, http.StatusBadRequest, "invalid_request", "status must be enabled or disabled.")
		return
	}
	ep, err := h.store.UpdateWebhookEndpoint(c.Request.Context(), keyOf(c).ProjectID, c.Param("webhook_id"), req.Endpoint, nil, events, nil, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "The webhook does not exist.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the webhook. Try again shortly.")
		return
	}
	if req.Status != nil {
		ep, err = h.store.SetWebhookEndpointStatus(c.Request.Context(), keyOf(c).ProjectID, ep.ID, *req.Status, actorOf(c))
		if err != nil {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the webhook status. Try again shortly.")
			return
		}
	}
	_ = ep
	c.JSON(http.StatusOK, gin.H{"object": "webhook", "id": c.Param("webhook_id")})
}

func (h *handlers) resendDeleteWebhook(c *gin.Context) {
	if err := h.store.DeleteWebhookEndpoint(c.Request.Context(), keyOf(c).ProjectID, c.Param("webhook_id"), actorOf(c)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "The webhook does not exist.")
			return
		}
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the webhook. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "webhook", "id": c.Param("webhook_id")})
}
