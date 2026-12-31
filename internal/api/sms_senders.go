package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/smsprovider"
	"github.com/Dvorinka/herald/internal/store"
)

type smsCredentialsRequest struct {
	AccountSID      *string `json:"account_sid"`
	AuthToken       *string `json:"auth_token"`
	APIKey          *string `json:"api_key"`
	APISecret       *string `json:"api_secret"`
	Username        *string `json:"username"`
	Password        *string `json:"password"`
	AccessKeyID     *string `json:"access_key_id"`
	SecretAccessKey *string `json:"secret_access_key"`
	SessionToken    *string `json:"session_token"`
	CallbackSecret  *string `json:"callback_secret"`
}

type createSMSSenderRequest struct {
	Name        string                 `json:"name"`
	Kind        string                 `json:"kind"`
	Enabled     *bool                  `json:"enabled"`
	FromNumber  *string                `json:"from_number"`
	Credentials *smsCredentialsRequest `json:"credentials"`
	Config      map[string]any         `json:"config"`
}

type updateSMSSenderRequest struct {
	Name        *string                `json:"name"`
	Enabled     *bool                  `json:"enabled"`
	FromNumber  *string                `json:"from_number"`
	Credentials *smsCredentialsRequest `json:"credentials"`
	Config      map[string]any         `json:"config"`
}

func smsSenderJSON(snd store.SMSSender, credsSet bool) gin.H {
	var cfg any = map[string]any{}
	if len(snd.ConfigJSON) > 0 {
		var decoded any
		if json.Unmarshal(snd.ConfigJSON, &decoded) == nil {
			// callback_secret is a credential, not displayable config:
			// it authenticates Vonage delivery callbacks, so it is
			// never returned (the row still carries it for the handler).
			if obj, ok := decoded.(map[string]any); ok {
				delete(obj, "callback_secret")
			}
			cfg = decoded
		}
	}
	out := gin.H{
		"id": snd.ID, "kind": snd.Kind, "name": snd.Name, "enabled": snd.Enabled,
		"from_number": nullablePtr(snd.FromNumber), "config": cfg,
		"credentials_set": credsSet, "created_at": snd.CreatedAt, "updated_at": snd.UpdatedAt,
	}
	if snd.TokenPrefix != nil {
		out["token_prefix"] = *snd.TokenPrefix
	}
	if snd.LastSeenAt != nil {
		out["last_seen_at"] = snd.LastSeenAt
	}
	if snd.BatteryPercent != nil {
		out["battery_percent"] = *snd.BatteryPercent
	}
	if snd.SignalDBM != nil {
		out["signal_dbm"] = *snd.SignalDBM
	}
	if snd.AppVersion != nil {
		out["app_version"] = *snd.AppVersion
	}
	return out
}

func (h *handlers) smsCredsSet(snd store.SMSSender) bool {
	if len(snd.CredentialsEncrypted) == 0 {
		return false
	}
	plain, err := secret.OpenWith(h.secretKeyring, h.secretKey, snd.CredentialsEncrypted)
	if err != nil {
		return false
	}
	c, err := store.UnmarshalSMSCredentials(plain)
	return err == nil && (c.AccountSID != "" || c.AuthToken != "" || c.APIKey != "" || c.APISecret != "" || c.Username != "" || c.Password != "" ||
		c.AccessKeyID != "" || c.SecretAccessKey != "" || c.SessionToken != "" || c.CallbackSecret != "")
}

// smsCallbackSecret reads callback_secret from encrypted credentials first,
// falling back to legacy plaintext config_json for pre-existing rows.
func (h *handlers) smsCallbackSecret(snd store.SMSSender) string {
	if creds, err := h.openSMSCreds(snd); err == nil && creds.CallbackSecret != "" {
		return creds.CallbackSecret
	}
	return store.ParseSMSConfig(snd.ConfigJSON).CallbackSecret
}

// extractCallbackSecret moves any plaintext callback_secret out of config
// JSON into creds so secrets are always sealed inside CredentialsEncrypted.
func extractCallbackSecret(cfgRaw json.RawMessage, creds *store.SMSCredentials) json.RawMessage {
	if len(cfgRaw) == 0 {
		return cfgRaw
	}
	var m map[string]any
	if json.Unmarshal(cfgRaw, &m) != nil || m == nil {
		return cfgRaw
	}
	v, ok := m["callback_secret"]
	if !ok {
		return cfgRaw
	}
	if s, isStr := v.(string); isStr && creds.CallbackSecret == "" {
		creds.CallbackSecret = s
	}
	delete(m, "callback_secret")
	cleaned, err := json.Marshal(m)
	if err != nil {
		return cfgRaw
	}
	return cleaned
}

func validSMSURLSyntax(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

func (h *handlers) sealSMSCreds(c store.SMSCredentials) ([]byte, error) {
	plain, err := c.Marshal()
	if err != nil {
		return nil, err
	}
	if c == (store.SMSCredentials{}) {
		return nil, nil
	}
	return secret.SealWith(h.secretKeyring, h.secretKey, plain)
}

func (h *handlers) openSMSCreds(snd store.SMSSender) (store.SMSCredentials, error) {
	if len(snd.CredentialsEncrypted) == 0 {
		return store.SMSCredentials{}, nil
	}
	plain, err := secret.OpenWith(h.secretKeyring, h.secretKey, snd.CredentialsEncrypted)
	if err != nil {
		return store.SMSCredentials{}, err
	}
	return store.UnmarshalSMSCredentials(plain)
}

func smsCredsFromRequest(r *smsCredentialsRequest) store.SMSCredentials {
	if r == nil {
		return store.SMSCredentials{}
	}
	get := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	return store.SMSCredentials{
		AccountSID: get(r.AccountSID), AuthToken: get(r.AuthToken),
		APIKey: get(r.APIKey), APISecret: get(r.APISecret), Username: get(r.Username), Password: get(r.Password),
		AccessKeyID: get(r.AccessKeyID), SecretAccessKey: get(r.SecretAccessKey), SessionToken: get(r.SessionToken),
		CallbackSecret: get(r.CallbackSecret),
	}
}

func smsCredsMerge(current store.SMSCredentials, r *smsCredentialsRequest) store.SMSCredentials {
	if r == nil {
		return current
	}
	if r.AccountSID != nil {
		current.AccountSID = *r.AccountSID
	}
	if r.AuthToken != nil {
		current.AuthToken = *r.AuthToken
	}
	if r.APIKey != nil {
		current.APIKey = *r.APIKey
	}
	if r.APISecret != nil {
		current.APISecret = *r.APISecret
	}
	if r.Username != nil {
		current.Username = *r.Username
	}
	if r.Password != nil {
		current.Password = *r.Password
	}
	if r.AccessKeyID != nil {
		current.AccessKeyID = *r.AccessKeyID
	}
	if r.SecretAccessKey != nil {
		current.SecretAccessKey = *r.SecretAccessKey
	}
	if r.SessionToken != nil {
		current.SessionToken = *r.SessionToken
	}
	if r.CallbackSecret != nil {
		current.CallbackSecret = *r.CallbackSecret
	}
	return current
}

// mergeSMSConfig overlays patch keys onto the stored config object.
func mergeSMSConfig(current json.RawMessage, patch map[string]any) (json.RawMessage, bool) {
	base := map[string]any{}
	if len(current) > 0 {
		_ = json.Unmarshal(current, &base)
	}
	for k, v := range patch {
		if v == nil {
			delete(base, k)
		} else {
			base[k] = v
		}
	}
	raw, err := json.Marshal(base)
	return raw, err == nil
}

func smsConfigRaw(m map[string]any) (json.RawMessage, bool) {
	if m == nil {
		return json.RawMessage("{}"), true
	}
	raw, err := json.Marshal(m)
	return raw, err == nil
}

// validSNSConfig reports whether the sns config reads sanely: a region
// that looks like an AWS region name, an sms_type the adapter knows,
// and a max_price that parses as a non-negative number when set.
func validAWSRegion(region string) bool {
	return snsRegionPattern.MatchString(region) && !strings.HasSuffix(region, "-")
}

func validSNSConfig(cfg store.SMSConfig) bool {
	if !validAWSRegion(strings.TrimSpace(cfg.Region)) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(cfg.SMSType)) {
	case "", "transactional", "promotional":
	default:
		return false
	}
	if mp := strings.TrimSpace(cfg.MaxPrice); mp != "" {
		f, err := strconv.ParseFloat(mp, 64)
		if err != nil || f < 0 {
			return false
		}
	}
	return true
}

// validateSMSConfig checks the kind-shaped config the adapters will read.
func validateSMSConfig(kind string, cfg store.SMSConfig, from *string) bool {
	if !store.ValidQuietHours(cfg) {
		return false
	}
	switch kind {
	case "twilio", "vonage", "plivo", "telnyx":
		return from != nil && strings.TrimSpace(*from) != ""
	case "http":
		return strings.TrimSpace(cfg.Endpoint) != "" && from != nil && strings.TrimSpace(*from) != "" &&
			(cfg.AuthStyle == "" || cfg.AuthStyle == "bearer" || cfg.AuthStyle == "basic")
	case "sns":
		return from != nil && strings.TrimSpace(*from) != "" && validSNSConfig(cfg)
	case "android":
		return cfg.MinIntervalSeconds >= 0
	}
	return false
}

func (h *handlers) createSMSSender(c *gin.Context) {
	var req createSMSSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS sender JSON.")
		return
	}
	name := strings.TrimSpace(req.Name)
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if name == "" || utf8.RuneCountInString(name) > 120 || (kind != "twilio" && kind != "http" && kind != "android" && kind != "sns" && kind != "vonage" && kind != "plivo" && kind != "telnyx") {
		fail(c, http.StatusBadRequest, "invalid_request", "name and a kind of twilio, http, sns, vonage, plivo, telnyx or android are required.")
		return
	}
	var from *string
	if req.FromNumber != nil {
		if strings.TrimSpace(*req.FromNumber) != "" {
			v, ok := validSMSFromForKind(kind, *req.FromNumber)
			if !ok {
				fail(c, http.StatusBadRequest, "invalid_request", smsFromNumberError(kind))
				return
			}
			from = &v
		}
	}
	cfgRaw, ok := smsConfigRaw(req.Config)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "config must be a JSON object.")
		return
	}
	cfg := store.ParseSMSConfig(cfgRaw)
	if !validateSMSConfig(kind, cfg, from) {
		fail(c, http.StatusBadRequest, "invalid_request", smsKindRequirement(kind))
		return
	}
	if !validSMSURLSyntax(cfg.Endpoint) || !validSMSURLSyntax(cfg.BaseURL) {
		fail(c, http.StatusBadRequest, "invalid_request", "config.endpoint and config.base_url must be http or https URLs without credentials.")
		return
	}
	creds := smsCredsFromRequest(req.Credentials)
	cfgRaw = extractCallbackSecret(cfgRaw, &creds)
	switch kind {
	case "sns":
		if strings.TrimSpace(creds.AccessKeyID) == "" || strings.TrimSpace(creds.SecretAccessKey) == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "An sns sender needs credentials.access_key_id, credentials.secret_access_key, config.region and from_number.")
			return
		}
	case "twilio":
		if strings.TrimSpace(creds.AccountSID) == "" || strings.TrimSpace(creds.AuthToken) == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "A twilio sender needs credentials.account_sid, credentials.auth_token and from_number.")
			return
		}
	case "vonage":
		if strings.TrimSpace(creds.APIKey) == "" || strings.TrimSpace(creds.APISecret) == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "A vonage sender needs credentials.api_key, credentials.api_secret and from_number.")
			return
		}
	case "plivo":
		if strings.TrimSpace(creds.AccountSID) == "" || strings.TrimSpace(creds.AuthToken) == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "A plivo sender needs credentials.account_sid (the Plivo Auth ID), credentials.auth_token and from_number.")
			return
		}
	case "telnyx":
		if strings.TrimSpace(creds.APIKey) == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "A telnyx sender needs credentials.api_key and from_number.")
			return
		}
	case "http":
		style := cfg.AuthStyle
		if (style == "" || style == "bearer") && strings.TrimSpace(creds.APIKey) == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "An http sender with bearer auth needs credentials.api_key, config.endpoint and from_number.")
			return
		}
		if style == "basic" && (strings.TrimSpace(creds.Username) == "" || creds.Password == "") {
			fail(c, http.StatusBadRequest, "invalid_request", "An http sender with basic auth needs credentials.username, credentials.password, config.endpoint and from_number.")
			return
		}
	case "android":
		creds = store.SMSCredentials{}
	}
	sealed, err := h.sealSMSCreds(creds)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the sender credentials. Try again shortly.")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	snd := store.SMSSender{
		ProjectID: keyOf(c).ProjectID, Kind: kind, Name: name, Enabled: enabled,
		FromNumber: from, CredentialsEncrypted: sealed, ConfigJSON: cfgRaw,
	}
	var token string
	if kind == "android" {
		var prefix string
		token, prefix, snd.TokenHash = apikey.NewDeviceToken()
		snd.TokenPrefix = &prefix
	}
	created, err := h.store.CreateSMSSender(c.Request.Context(), snd, actorOf(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "sms_sender_exists", "That SMS sender already exists.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "create sms sender", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the SMS sender. Try again shortly.")
		return
	}
	out := smsSenderJSON(created, creds != store.SMSCredentials{})
	if token != "" {
		out["token"] = token // shown once, like inbound source tokens
	}
	c.JSON(http.StatusCreated, out)
}

func smsKindRequirement(kind string) string {
	switch kind {
	case "twilio":
		return "A twilio sender needs from_number."
	case "vonage":
		return "A vonage sender needs from_number."
	case "plivo":
		return "A plivo sender needs from_number."
	case "telnyx":
		return "A telnyx sender needs from_number."
	case "sns":
		return "An sns sender needs from_number and config.region; config.sms_type must be transactional or promotional and config.max_price, when set, a non-negative number."
	case "http":
		return "An http sender needs config.endpoint and from_number; config.auth_style must be bearer or basic."
	default:
		return "config.min_interval_seconds must not be negative."
	}
}

func (h *handlers) listSMSSenders(c *gin.Context) {
	senders, err := h.store.ListSMSSenders(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list SMS senders. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, snd := range senders {
		data = append(data, smsSenderJSON(snd, h.smsCredsSet(snd)))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getSMSSender(c *gin.Context) {
	snd, err := h.store.GetSMSSender(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsSenderJSON(snd, h.smsCredsSet(snd)))
}

func (h *handlers) updateSMSSender(c *gin.Context) {
	var req updateSMSSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS sender JSON.")
		return
	}
	projectID := keyOf(c).ProjectID
	current, err := h.store.GetSMSSender(c.Request.Context(), projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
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
	if req.FromNumber != nil {
		if strings.TrimSpace(*req.FromNumber) == "" {
			next.FromNumber = nil
		} else {
			v, ok := validSMSFromForKind(next.Kind, *req.FromNumber)
			if !ok {
				fail(c, http.StatusBadRequest, "invalid_request", smsFromNumberError(next.Kind))
				return
			}
			next.FromNumber = &v
		}
	}
	if req.Config != nil {
		merged, ok := mergeSMSConfig(current.ConfigJSON, req.Config)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "config must be a JSON object.")
			return
		}
		next.ConfigJSON = merged
	}
	if !validateSMSConfig(next.Kind, store.ParseSMSConfig(next.ConfigJSON), next.FromNumber) {
		fail(c, http.StatusBadRequest, "invalid_request", smsKindRequirement(next.Kind))
		return
	}
	nextCfg := store.ParseSMSConfig(next.ConfigJSON)
	if !validSMSURLSyntax(nextCfg.Endpoint) || !validSMSURLSyntax(nextCfg.BaseURL) {
		fail(c, http.StatusBadRequest, "invalid_request", "config.endpoint and config.base_url must be http or https URLs without credentials.")
		return
	}
	_, configHadSecret := req.Config["callback_secret"]
	if (req.Credentials != nil || configHadSecret) && next.Kind != "android" {
		creds, err := h.openSMSCreds(current)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
			return
		}
		merged := smsCredsMerge(creds, req.Credentials)
		next.ConfigJSON = extractCallbackSecret(next.ConfigJSON, &merged)
		if configHadSecret && req.Config["callback_secret"] == nil {
			merged.CallbackSecret = ""
		} else if s, ok := req.Config["callback_secret"].(string); ok {
			merged.CallbackSecret = s
		}
		sealed, err := h.sealSMSCreds(merged)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the sender credentials. Try again shortly.")
			return
		}
		next.CredentialsEncrypted = sealed
	}
	updated, err := h.store.UpdateSMSSender(c.Request.Context(), projectID, next, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "update sms sender", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the SMS sender. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsSenderJSON(updated, h.smsCredsSet(updated)))
}

func (h *handlers) deleteSMSSender(c *gin.Context) {
	err := h.store.DeleteSMSSender(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrSMSInUse) {
		fail(c, http.StatusConflict, "sms_sender_in_use", "This sender still has queued or sending messages; cancel or drain them first.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the SMS sender. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) rotateSMSToken(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	snd, err := h.store.GetSMSSender(c.Request.Context(), projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
		return
	}
	if snd.Kind != "android" {
		fail(c, http.StatusBadRequest, "invalid_request", "Only android senders have a device token to rotate.")
		return
	}
	token, prefix, hash := apikey.NewDeviceToken()
	updated, err := h.store.RotateSMSToken(c.Request.Context(), projectID, snd.ID, hash, prefix, actorOf(c))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not rotate the device token. Try again shortly.")
		return
	}
	out := smsSenderJSON(updated, false)
	out["token"] = token
	c.JSON(http.StatusOK, out)
}

func (h *handlers) testSMSSender(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	snd, err := h.store.GetSMSSender(c.Request.Context(), projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
		return
	}
	if snd.Kind == "android" {
		fail(c, http.StatusBadRequest, "invalid_request", "Android senders have no provider to probe; the device heartbeat is the liveness signal.")
		return
	}
	creds, err := h.openSMSCreds(snd)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
		return
	}
	// Never probe with an unguarded client: the sender's base_url is
	// operator-supplied config, and a private/loopback target must be
	// explicitly allowlisted (webhookGuard carries the operator's
	// allowlist; tests inject an allowlisted guard for httptest).
	guard := h.webhookGuard
	if guard == nil {
		guard = netguard.NewDefault()
	}
	adapter, err := smsprovider.NewForSender(snd, creds, guard.HTTPClient(15*time.Second))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "This sender is not configured completely enough to probe: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	if err := adapter.TestConnection(ctx); err != nil {
		status := http.StatusServiceUnavailable
		code := "sms_probe_failed"
		if smsprovider.IsPermanent(err) {
			status, code = http.StatusBadGateway, "sms_probe_rejected"
		}
		fail(c, status, code, "The provider probe failed: "+err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": snd.ID, "kind": snd.Kind, "ok": true})
}

func (h *handlers) getSMSSenderMonitoring(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	snd, err := h.store.GetSMSSender(c.Request.Context(), projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
		return
	}
	if snd.Kind != "sns" {
		fail(c, http.StatusBadRequest, "invalid_request", "Only AWS SNS senders expose live spend and CloudWatch monitoring.")
		return
	}
	creds, err := h.openSMSCreds(snd)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
		return
	}
	guard := h.webhookGuard
	if guard == nil {
		guard = netguard.NewDefault()
	}
	adapter, err := smsprovider.NewForSender(snd, creds, guard.HTTPClient(15*time.Second))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "This sender is not configured completely enough to monitor: "+err.Error())
		return
	}
	monitor, ok := adapter.(smsprovider.SNSMonitor)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "This sender kind does not expose live monitoring.")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	out, err := monitor.Monitoring(ctx)
	if err != nil {
		status := http.StatusServiceUnavailable
		code := "sms_monitoring_failed"
		if smsprovider.IsPermanent(err) {
			status, code = http.StatusBadGateway, "sms_monitoring_rejected"
		}
		fail(c, status, code, "The AWS monitoring query failed: "+err.Error())
		return
	}
	out.SenderID = snd.ID
	c.JSON(http.StatusOK, out)
}

// --- messages ---
