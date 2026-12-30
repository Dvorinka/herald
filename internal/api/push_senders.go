package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// --- request/response shapes (mirror the SMS sender CRUD) ---

type pushCredentialsRequest struct {
	ServiceAccountEmail *string `json:"service_account_email"`
	ClientEmail         *string `json:"client_email"`
	PrivateKey          *string `json:"private_key"`
	TokenURI            *string `json:"token_uri"`
	Token               *string `json:"token"`
	Username            *string `json:"username"`
	Password            *string `json:"password"`
}

type createPushSenderRequest struct {
	Name        string                  `json:"name"`
	Kind        string                  `json:"kind"`
	Enabled     *bool                   `json:"enabled"`
	Credentials *pushCredentialsRequest `json:"credentials"`
	Config      map[string]any          `json:"config"`
}

type updatePushSenderRequest struct {
	Name        *string                 `json:"name"`
	Enabled     *bool                   `json:"enabled"`
	Credentials *pushCredentialsRequest `json:"credentials"`
	Config      map[string]any          `json:"config"`
}

func pushSenderJSON(snd store.PushSender, credsSet bool) gin.H {
	var cfg any = map[string]any{}
	if len(snd.ConfigJSON) > 0 {
		var decoded any
		if json.Unmarshal(snd.ConfigJSON, &decoded) == nil {
			cfg = decoded
		}
	}
	return gin.H{
		"id": snd.ID, "kind": snd.Kind, "name": snd.Name, "enabled": snd.Enabled,
		"config": cfg, "credentials_set": credsSet,
		"created_at": snd.CreatedAt, "updated_at": snd.UpdatedAt,
	}
}

func (h *handlers) pushCredsSet(snd store.PushSender) bool {
	if len(snd.CredentialsEncrypted) == 0 {
		return false
	}
	plain, err := secret.OpenWith(h.secretKeyring, h.secretKey, snd.CredentialsEncrypted)
	if err != nil {
		return false
	}
	c, err := store.UnmarshalPushCredentials(plain)
	return err == nil && (c.Email() != "" || c.PrivateKey != "")
}

func (h *handlers) sealPushCreds(c store.PushCredentials) ([]byte, error) {
	if c == (store.PushCredentials{}) {
		return nil, nil
	}
	plain, err := c.Marshal()
	if err != nil {
		return nil, err
	}
	return secret.SealWith(h.secretKeyring, h.secretKey, plain)
}

func (h *handlers) openPushCreds(snd store.PushSender) (store.PushCredentials, error) {
	if len(snd.CredentialsEncrypted) == 0 {
		return store.PushCredentials{}, nil
	}
	plain, err := secret.OpenWith(h.secretKeyring, h.secretKey, snd.CredentialsEncrypted)
	if err != nil {
		return store.PushCredentials{}, err
	}
	return store.UnmarshalPushCredentials(plain)
}

func pushCredsFromRequest(r *pushCredentialsRequest) store.PushCredentials {
	if r == nil {
		return store.PushCredentials{}
	}
	get := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	return store.PushCredentials{
		ServiceAccountEmail: get(r.ServiceAccountEmail), ClientEmail: get(r.ClientEmail),
		PrivateKey: get(r.PrivateKey), TokenURI: get(r.TokenURI),
		Token: get(r.Token), Username: get(r.Username), Password: get(r.Password),
	}
}

func pushCredsMerge(current store.PushCredentials, r *pushCredentialsRequest) store.PushCredentials {
	if r == nil {
		return current
	}
	if r.ServiceAccountEmail != nil {
		current.ServiceAccountEmail = *r.ServiceAccountEmail
	}
	if r.ClientEmail != nil {
		current.ClientEmail = *r.ClientEmail
	}
	if r.PrivateKey != nil {
		current.PrivateKey = *r.PrivateKey
	}
	if r.TokenURI != nil {
		current.TokenURI = *r.TokenURI
	}
	if r.Token != nil {
		current.Token = *r.Token
	}
	if r.Username != nil {
		current.Username = *r.Username
	}
	if r.Password != nil {
		current.Password = *r.Password
	}
	return current
}

// validatePushSender checks the kind-shaped config + credentials the
// adapters will read, returning a user-facing rejection or "".
func validatePushSender(kind string, cfg store.PushSenderConfig, creds store.PushCredentials) string {
	switch kind {
	case "fcm":
		if strings.TrimSpace(cfg.ProjectID) == "" || strings.ContainsAny(cfg.ProjectID, " /") {
			return "An fcm push sender needs config.project_id."
		}
		if strings.TrimSpace(creds.Email()) == "" {
			return "An fcm push sender needs credentials.service_account_email (or client_email)."
		}
		if _, err := pushprovider.ParseRSAPrivateKey(creds.PrivateKey); err != nil {
			return "An fcm push sender needs credentials.private_key as a PEM RSA service-account key."
		}
	case "apns":
		if strings.TrimSpace(cfg.TeamID) == "" || strings.TrimSpace(cfg.KeyID) == "" || strings.TrimSpace(cfg.BundleID) == "" || strings.ContainsAny(cfg.BundleID, " ") {
			return "An apns push sender needs config.team_id, config.key_id and config.bundle_id."
		}
		if _, err := pushprovider.ParseAPNSKey(creds.PrivateKey); err != nil {
			return "An apns push sender needs credentials.private_key as a PEM EC (.p8) key."
		}
	case "ntfy":
		if strings.TrimSpace(cfg.ServerURL) == "" || strings.ContainsAny(cfg.ServerURL, " ") {
			return "A ntfy push sender needs config.server_url."
		}
		if (strings.TrimSpace(creds.Username) == "") != (creds.Password == "") {
			return "A ntfy push sender needs credentials.username and credentials.password sent together, or a credentials.token, or no auth."
		}
	case "gotify":
		if strings.TrimSpace(cfg.ServerURL) == "" || strings.ContainsAny(cfg.ServerURL, " ") {
			return "A gotify push sender needs config.server_url."
		}
		if strings.TrimSpace(creds.Token) == "" {
			return "A gotify push sender needs credentials.token (the Gotify application token)."
		}
	default:
		return "name and a kind of fcm, apns, ntfy or gotify are required."
	}
	return ""
}

func (h *handlers) validatePushURLs(ctx context.Context, kind string, cfg store.PushSenderConfig, creds store.PushCredentials) string {
	guard := h.webhookGuard
	if guard == nil {
		guard = netguard.NewDefault()
	}
	check := func(raw, field string) string {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return ""
		}
		if err := guard.ValidateURL(ctx, raw); err != nil {
			return field + " rejected by egress policy: " + err.Error()
		}
		return ""
	}
	switch kind {
	case "ntfy", "gotify":
		return check(cfg.ServerURL, "config.server_url")
	case "fcm":
		return check(creds.TokenURI, "credentials.token_uri")
	}
	return ""
}

func (h *handlers) pushClient() *http.Client {
	if h.pushHTTPClient != nil {
		return h.pushHTTPClient
	}
	guard := h.webhookGuard
	if guard == nil {
		guard = netguard.NewDefault()
	}
	return guard.HTTPClient(15 * time.Second)
}

func (h *handlers) createPushSender(c *gin.Context) {
	var req createPushSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid push sender JSON.")
		return
	}
	name := strings.TrimSpace(req.Name)
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if name == "" || utf8.RuneCountInString(name) > 120 || (kind != "fcm" && kind != "apns" && kind != "ntfy" && kind != "gotify") {
		fail(c, http.StatusBadRequest, "invalid_request", "name and a kind of fcm, apns, ntfy or gotify are required.")
		return
	}
	cfgRaw, ok := smsConfigRaw(req.Config)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "config must be a JSON object.")
		return
	}
	creds := pushCredsFromRequest(req.Credentials)
	if msg := validatePushSender(kind, store.ParsePushSenderConfig(cfgRaw), creds); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if msg := h.validatePushURLs(c.Request.Context(), kind, store.ParsePushSenderConfig(cfgRaw), creds); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	sealed, err := h.sealPushCreds(creds)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the sender credentials. Try again shortly.")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	created, err := h.store.CreatePushSender(c.Request.Context(), store.PushSender{
		ProjectID: keyOf(c).ProjectID, Kind: kind, Name: name, Enabled: enabled,
		CredentialsEncrypted: sealed, ConfigJSON: cfgRaw,
	}, actorOf(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "push_sender_exists", "That push sender already exists.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "create push sender", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the push sender. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, pushSenderJSON(created, creds != store.PushCredentials{}))
}

func (h *handlers) listPushSenders(c *gin.Context) {
	senders, err := h.store.ListPushSenders(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list push senders. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, snd := range senders {
		data = append(data, pushSenderJSON(snd, h.pushCredsSet(snd)))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getPushSender(c *gin.Context) {
	snd, err := h.store.GetPushSender(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_sender_not_found", "No such push sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the push sender. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, pushSenderJSON(snd, h.pushCredsSet(snd)))
}

func (h *handlers) updatePushSender(c *gin.Context) {
	var req updatePushSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid push sender JSON.")
		return
	}
	projectID := keyOf(c).ProjectID
	current, err := h.store.GetPushSender(c.Request.Context(), projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_sender_not_found", "No such push sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the push sender. Try again shortly.")
		return
	}
	next := current
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		if v == "" || utf8.RuneCountInString(v) > 120 {
			fail(c, http.StatusBadRequest, "invalid_request", "name must be 1–120 characters.")
			return
		}
		next.Name = v
	}
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if req.Config != nil {
		merged, ok := mergeSMSConfig(current.ConfigJSON, req.Config)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "config must be a JSON object.")
			return
		}
		next.ConfigJSON = merged
	}
	creds := store.PushCredentials{}
	if req.Credentials != nil {
		stored, err := h.openPushCreds(current)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
			return
		}
		creds = pushCredsMerge(stored, req.Credentials)
	} else {
		stored, err := h.openPushCreds(current)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
			return
		}
		creds = stored
	}
	if msg := validatePushSender(next.Kind, store.ParsePushSenderConfig(next.ConfigJSON), creds); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if msg := h.validatePushURLs(c.Request.Context(), next.Kind, store.ParsePushSenderConfig(next.ConfigJSON), creds); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if req.Credentials != nil {
		sealed, err := h.sealPushCreds(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the sender credentials. Try again shortly.")
			return
		}
		next.CredentialsEncrypted = sealed
	}
	updated, err := h.store.UpdatePushSender(c.Request.Context(), projectID, next, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_sender_not_found", "No such push sender in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "update push sender", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the push sender. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, pushSenderJSON(updated, h.pushCredsSet(updated)))
}

func (h *handlers) deletePushSender(c *gin.Context) {
	err := h.store.DeletePushSender(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrPushSenderInUse) {
		fail(c, http.StatusConflict, "push_sender_in_use", "This push sender still has queued or sending messages, or bound subscriptions; cancel/drain them and delete its subscriptions first.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_sender_not_found", "No such push sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the push sender. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

// pushProbe builds the kind's adapter for a credentials probe.
func (h *handlers) pushProbe(ctx context.Context, snd store.PushSender, creds store.PushCredentials) error {
	cfg := store.ParsePushSenderConfig(snd.ConfigJSON)
	client := h.pushClient()
	switch snd.Kind {
	case "fcm":
		s, err := pushprovider.NewFCMSender(pushprovider.FCMConfig{
			ProjectID: cfg.ProjectID, Email: creds.Email(),
			PrivateKeyPEM: creds.PrivateKey, TokenURI: creds.TokenURI,
		}, client)
		if err != nil {
			return err
		}
		return s.TestConnection(ctx)
	case "ntfy":
		s, err := pushprovider.NewNtfySender(pushprovider.NtfyConfig{
			ServerURL: cfg.ServerURL, Topic: cfg.Topic,
			Token: creds.Token, Username: creds.Username, Password: creds.Password,
			HTTPClient: client,
		})
		if err != nil {
			return err
		}
		return s.TestConnection(ctx)
	case "gotify":
		s, err := pushprovider.NewGotifySender(pushprovider.GotifyConfig{
			ServerURL: cfg.ServerURL, Token: creds.Token, HTTPClient: client,
		})
		if err != nil {
			return err
		}
		return s.TestConnection(ctx)
	case "apns":
		s, err := pushprovider.NewAPNSSender(pushprovider.APNSConfig{
			TeamID: cfg.TeamID, KeyID: cfg.KeyID, BundleID: cfg.BundleID,
			Production: cfg.Production, PrivateKeyPEM: creds.PrivateKey,
		}, client)
		if err != nil {
			return err
		}
		return s.TestConnection(ctx)
	}
	return errors.New("unknown push sender kind")
}

func (h *handlers) testPushSender(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	snd, err := h.store.GetPushSender(c.Request.Context(), projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "push_sender_not_found", "No such push sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the push sender. Try again shortly.")
		return
	}
	creds, err := h.openPushCreds(snd)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	if err := h.pushProbe(ctx, snd, creds); err != nil {
		status := http.StatusServiceUnavailable
		code := "push_probe_failed"
		if pushprovider.IsPermanent(err) {
			status, code = http.StatusBadGateway, "push_probe_rejected"
		}
		fail(c, status, code, "The provider probe failed: "+err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": snd.ID, "kind": snd.Kind, "ok": true})
}

func (h *handlers) registerPushSenderRoutes(v1 *gin.RouterGroup) {
	v1.POST("/push/senders", need(apikey.PushWrite), h.createPushSender)
	v1.GET("/push/senders", need(apikey.PushRead), h.listPushSenders)
	v1.GET("/push/senders/:id", need(apikey.PushRead), h.getPushSender)
	v1.PATCH("/push/senders/:id", need(apikey.PushWrite), h.updatePushSender)
	v1.DELETE("/push/senders/:id", need(apikey.PushWrite), h.deletePushSender)
	v1.POST("/push/senders/:id/test", need(apikey.PushWrite), needLiveKey(), h.testPushSender)
}
