package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

const maxPushTitleRunes = 200
const maxPushBodyRunes = 2000
const maxPushMetadataBytes = 8192

func (h *handlers) pushConfigured() bool {
	_, err := pushprovider.NewWebPushSender(h.vapid, nil)
	return err == nil
}

func pushSubscriptionJSON(s store.PushSubscription) gin.H {
	out := gin.H{
		"id": s.ID, "endpoint": s.Endpoint, "status": s.Status,
		"sender_id":  nullablePtr(s.SenderID),
		"created_at": s.CreatedAt, "updated_at": s.UpdatedAt,
	}
	if s.UserAgent != nil {
		out["user_agent"] = *s.UserAgent
	}
	if s.LastUsedAt != nil {
		out["last_used_at"] = s.LastUsedAt
	}
	if s.ExpiresAt != nil {
		out["expires_at"] = s.ExpiresAt
	}
	return out
}

func pushMessageJSON(m store.PushMessage) gin.H {
	out := gin.H{
		"id": m.ID, "subscription_id": nullablePtr(m.SubscriptionID), "sender_id": nullablePtr(m.SenderID),
		"title": m.Title, "body": m.Body, "status": m.Status, "attempts": m.Attempts,
		"next_attempt_at": m.NextAttemptAt, "created_at": m.CreatedAt, "updated_at": m.UpdatedAt,
	}
	if m.URL != nil {
		out["url"] = *m.URL
	}
	if m.ProviderMessageID != nil {
		out["provider_message_id"] = *m.ProviderMessageID
	}
	if m.LastError != nil {
		out["last_error"] = *m.LastError
	}
	if m.SentAt != nil {
		out["sent_at"] = m.SentAt
	}
	if len(m.Metadata) > 0 {
		var meta any
		if json.Unmarshal(m.Metadata, &meta) == nil {
			out["metadata"] = meta
		}
	}
	return out
}

type createPushSubscriptionRequest struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256DH string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
	SenderID  *string `json:"sender_id"`
	UserAgent *string `json:"user_agent"`
}

// validDeviceToken accepts an opaque FCM/APNs device token: bounded
// length, no whitespace or control characters (tokens are single
// opaque strings; URLs fall in the WebPush shape instead).
func validDeviceToken(s string) bool {
	if s == "" || len(s) > 2048 {
		return false
	}
	for _, r := range s {
		if r <= 32 || r == 127 {
			return false
		}
	}
	return true
}

func looksLikePushURL(s string) bool {
	if len(s) == 0 || len(s) > 2048 {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http")
}

func validPushEndpoint(raw string) bool {
	if len(raw) == 0 || len(raw) > 2048 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	// Plain HTTP only for loopback push services (local dev/tests); real
	// browser endpoints are https. The worker additionally rides the
	// operator SSRF guard when one is configured.
	host := u.Hostname()
	return host == "localhost" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
}

func (h *handlers) createPushSubscription(c *gin.Context) {
	var req createPushSubscriptionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid push subscription JSON.")
		return
	}
	endpoint := strings.TrimSpace(req.Endpoint)
	senderID := ""
	if req.SenderID != nil {
		senderID = strings.TrimSpace(*req.SenderID)
	}
	var sealed []byte
	var senderPtr *string
	if looksLikePushURL(endpoint) {
		// WebPush shape: https endpoint + sealed browser keys, no sender.
		if senderID != "" {
			fail(c, http.StatusBadRequest, "invalid_request", "sender_id must be absent for WebPush subscriptions (an https endpoint); send it only with an FCM registration token or APNs device token as endpoint.")
			return
		}
		if !validPushEndpoint(endpoint) {
			fail(c, http.StatusBadRequest, "invalid_request", "endpoint must be an https URL (http is allowed only for a loopback push service).")
			return
		}
		keys, err := pushprovider.ValidateSubscriptionKeys(req.Keys.P256DH, req.Keys.Auth)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		// Seal the keys: endpoint+keys grant send capability, so treat them
		// as credentials like provider secrets, never store plaintext.
		plainKeys := store.PushKeys{
			P256DH: base64.RawURLEncoding.EncodeToString(keys.P256DH),
			Auth:   base64.RawURLEncoding.EncodeToString(keys.Auth),
		}
		plain, _ := plainKeys.Marshal()
		sealed, err = secret.SealWith(h.secretKeyring, h.secretKey, plain)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the subscription keys. Try again shortly.")
			return
		}
	} else {
		// Device shape: endpoint is the opaque FCM/APNs token and the
		// sender binding decides delivery; browser keys do not apply.
		if senderID == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "endpoint is not an https URL, so this must be an FCM/APNs device subscription: sender_id is required (name an enabled push sender in this project).")
			return
		}
		if !validDeviceToken(endpoint) {
			fail(c, http.StatusBadRequest, "invalid_request", "endpoint must be an FCM registration token or APNs device token (a single opaque string without whitespace).")
			return
		}
		snd, err := h.store.GetPushSender(c.Request.Context(), keyOf(c).ProjectID, senderID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "push_sender_not_found", "No such push sender in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the push sender. Try again shortly.")
			return
		}
		if !snd.Enabled {
			fail(c, http.StatusBadRequest, "invalid_request", "That push sender is disabled.")
			return
		}
		senderPtr = &snd.ID
		// keys_encrypted stays NOT NULL; device subscriptions carry no
		// browser keys, so seal an empty key object as the placeholder.
		plain, _ := store.PushKeys{}.Marshal()
		sealed, err = secret.SealWith(h.secretKeyring, h.secretKey, plain)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the subscription keys. Try again shortly.")
			return
		}
	}
	var ua *string
	if req.UserAgent != nil {
		v := strings.TrimSpace(*req.UserAgent)
		if utf8.RuneCountInString(v) > 512 {
			fail(c, http.StatusBadRequest, "invalid_request", "user_agent must be at most 512 characters.")
			return
		}
		if v != "" {
			ua = &v
		}
	}
	sub, created, err := h.store.UpsertPushSubscription(c.Request.Context(), store.PushSubscription{
		ProjectID: keyOf(c).ProjectID, Endpoint: endpoint, KeysEncrypted: sealed, UserAgent: ua, SenderID: senderPtr,
	}, actorOf(c))
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "upsert push subscription", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save the push subscription. Try again shortly.")
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, pushSubscriptionJSON(sub))
}

func (h *handlers) listPushSubscriptions(c *gin.Context) {
	subs, next, err := h.store.ListPushSubscriptions(c.Request.Context(), keyOf(c).ProjectID, c.Query("sender_id"), c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list push subscriptions. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, s := range subs {
		data = append(data, pushSubscriptionJSON(s))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getPushSubscription(c *gin.Context) {
	sub, err := h.store.GetPushSubscription(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_subscription_not_found", "No such push subscription in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the push subscription. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, pushSubscriptionJSON(sub))
}

func (h *handlers) deletePushSubscription(c *gin.Context) {
	err := h.store.DeletePushSubscription(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrPushInUse) {
		fail(c, http.StatusConflict, "push_subscription_in_use", "This subscription still has queued or sending messages; cancel or drain them first.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_subscription_not_found", "No such push subscription in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the push subscription. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) getPushVapidPublicKey(c *gin.Context) {
	pub, err := h.vapid.PublicKeyString()
	if err != nil {
		fail(c, http.StatusNotFound, "push_not_configured", "Push is not configured on this instance: set HERALD_VAPID_PUBLIC_KEY and HERALD_VAPID_PRIVATE_KEY (a stable keypair; herald never generates one).")
		return
	}
	c.JSON(http.StatusOK, gin.H{"public_key": pub})
}

type sendPushRequest struct {
	SubscriptionID string          `json:"subscription_id"`
	SenderID       *string         `json:"sender_id"`
	Title          string          `json:"title"`
	Body           string          `json:"body"`
	URL            *string         `json:"url"`
	IdempotencyKey string          `json:"idempotency_key"`
	Metadata       json.RawMessage `json:"metadata"`
}

func pushBodyHash(subID, senderID, title, body string, urlPtr *string, metadata json.RawMessage) []byte {
	var meta any
	_ = json.Unmarshal(metadata, &meta)
	u := ""
	if urlPtr != nil {
		u = *urlPtr
	}
	canonical, _ := json.Marshal(map[string]any{"subscription_id": subID, "sender_id": senderID, "title": title, "body": body, "url": u, "metadata": meta})
	h := sha256.Sum256(canonical)
	return h[:]
}

func validPushURL(s string) bool {
	if s == "" || len(s) > 2048 {
		return false
	}
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http")
}

func (h *handlers) sendPush(c *gin.Context) {
	var req sendPushRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid push JSON.")
		return
	}
	// VAPID is only required for WebPush subscriptions; FCM/APNs
	// subscriptions route through their bound sender. The check runs
	// against the loaded subscription below, not up front.
	subID := strings.TrimSpace(req.SubscriptionID)
	title := strings.TrimSpace(req.Title)
	if subID == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "subscription_id is required.")
		return
	}
	if n := utf8.RuneCountInString(title); n < 1 || n > maxPushTitleRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "title must be 1–200 characters.")
		return
	}
	if n := utf8.RuneCountInString(req.Body); n < 1 || n > maxPushBodyRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "body must be 1–2000 characters.")
		return
	}
	var urlPtr *string
	if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
		v := strings.TrimSpace(*req.URL)
		if !validPushURL(v) {
			fail(c, http.StatusBadRequest, "invalid_request", "url must be an http(s) URL or an absolute path like /inbox.")
			return
		}
		urlPtr = &v
	}
	metadata := req.Metadata
	if len(metadata) > 0 {
		if len(metadata) > maxPushMetadataBytes {
			fail(c, http.StatusBadRequest, "invalid_request", "metadata must be at most 8192 bytes.")
			return
		}
		var obj map[string]any
		if err := json.Unmarshal(metadata, &obj); err != nil || obj == nil {
			fail(c, http.StatusBadRequest, "invalid_request", "metadata must be a JSON object.")
			return
		}
	}
	idemKey := c.GetHeader("Idempotency-Key")
	if idemKey == "" {
		idemKey = req.IdempotencyKey
	}
	if utf8.RuneCountInString(idemKey) > 255 {
		fail(c, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.")
		return
	}
	requestedSender := ""
	if req.SenderID != nil {
		requestedSender = strings.TrimSpace(*req.SenderID)
	}
	hash := pushBodyHash(subID, requestedSender, title, req.Body, urlPtr, metadata)
	projectID := keyOf(c).ProjectID
	ctx := c.Request.Context()
	if idemKey != "" {
		if existing, found, err := h.store.FindIdempotentPush(ctx, projectID, idemKey, hash); err != nil {
			if errors.Is(err, store.ErrIdempotencyConflict) {
				fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
				return
			}
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the idempotency key. Try again shortly.")
			return
		} else if found {
			c.JSON(http.StatusOK, pushMessageJSON(existing))
			return
		}
	}
	// Route by the subscription's bound sender: WebPush needs the
	// instance VAPID keypair; a device sender must still exist and be
	// enabled, and a client-supplied sender_id must agree with it.
	sub, err := h.store.GetPushSubscription(ctx, projectID, subID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_subscription_not_found", "No such push subscription in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the push subscription. Try again shortly.")
		return
	}
	var senderPtr *string
	if sub.SenderID == nil {
		if requestedSender != "" {
			fail(c, http.StatusBadRequest, "invalid_request", "sender_id does not match this subscription: it is a WebPush subscription with no bound sender.")
			return
		}
		if !h.pushConfigured() {
			fail(c, http.StatusBadRequest, "push_not_configured", "Push is not configured on this instance: set HERALD_VAPID_PUBLIC_KEY and HERALD_VAPID_PRIVATE_KEY (a stable keypair; herald never generates one) before sending.")
			return
		}
	} else {
		if requestedSender != "" && requestedSender != *sub.SenderID {
			fail(c, http.StatusBadRequest, "invalid_request", "sender_id does not match the subscription's bound push sender.")
			return
		}
		snd, err := h.store.GetPushSender(ctx, projectID, *sub.SenderID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_request", "The subscription's push sender no longer exists.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the push sender. Try again shortly.")
			return
		}
		if !snd.Enabled {
			fail(c, http.StatusBadRequest, "invalid_request", "That push sender is disabled.")
			return
		}
		senderPtr = &snd.ID
	}
	created, duplicate, err := h.store.CreatePushMessage(ctx, store.CreatePushInput{
		ProjectID: projectID, SubscriptionID: subID, SenderID: senderPtr, Title: title, Body: req.Body, URL: urlPtr,
		IdempotencyKey: idemKey, IdempotencyHash: hash, Metadata: metadata, Actor: actorOf(c),
	})
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_subscription_not_found", "No such push subscription in this project.")
		return
	}
	if errors.Is(err, store.ErrPushGone) {
		fail(c, http.StatusConflict, "push_subscription_gone", "That push subscription is gone (the push service answered 404/410); the browser must re-subscribe.")
		return
	}
	if errors.Is(err, store.ErrIdempotencyConflict) {
		fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
		return
	}
	if errors.Is(err, store.ErrPushSenderMismatch) {
		fail(c, http.StatusBadRequest, "invalid_request", "sender_id does not match the subscription's bound push sender.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "create push message", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the push. Try again shortly.")
		return
	}
	status := http.StatusCreated
	if duplicate {
		status = http.StatusOK
	}
	c.JSON(status, pushMessageJSON(created))
}

func (h *handlers) listPushMessages(c *gin.Context) {
	f := store.PushFilter{Status: c.Query("status"), SubscriptionID: c.Query("subscription_id"), SenderID: c.Query("sender_id")}
	msgs, next, err := h.store.ListPushMessages(c.Request.Context(), keyOf(c).ProjectID, f, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list push messages. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, m := range msgs {
		data = append(data, pushMessageJSON(m))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getPushMessage(c *gin.Context) {
	m, err := h.store.GetPushMessage(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_not_found", "No such push message in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the push message. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, pushMessageJSON(m))
}

func (h *handlers) cancelPushMessage(c *gin.Context) {
	m, err := h.store.CancelPushMessage(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_not_found", "No such push message in this project.")
		return
	}
	if errors.Is(err, store.ErrPushNotCancellable) {
		fail(c, http.StatusConflict, "push_not_cancellable", "Only a queued push message can be canceled.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not cancel the push message. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, pushMessageJSON(m))
}

func (h *handlers) registerPushRoutes(v1 *gin.RouterGroup) {
	v1.POST("/push/subscriptions", need(apikey.PushWrite), h.createPushSubscription)
	v1.GET("/push/subscriptions", need(apikey.PushRead), h.listPushSubscriptions)
	v1.GET("/push/subscriptions/:id", need(apikey.PushRead), h.getPushSubscription)
	v1.DELETE("/push/subscriptions/:id", need(apikey.PushWrite), h.deletePushSubscription)
	v1.GET("/push/vapid-public-key", need(apikey.PushRead), h.getPushVapidPublicKey)
	v1.POST("/push/messages", need(apikey.PushSend), needLiveKey(), h.sendPush)
	v1.GET("/push/messages", need(apikey.PushRead), h.listPushMessages)
	v1.GET("/push/messages/:id", need(apikey.PushRead), h.getPushMessage)
	v1.POST("/push/messages/:id/cancel", need(apikey.PushSend), h.cancelPushMessage)
	h.registerPushSenderRoutes(v1)
}
