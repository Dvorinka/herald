package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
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

const ctxSMSSender = "herald.sms_sender"

// maxSMSBodyRunes bounds one message body. Multipart segmentation into
// 160-char segments (and its billing) is the provider's concern; herald
// accepts up to this many characters in one API call.
const maxSMSBodyRunes = 1600

const maxSMSMetadataBytes = 8192

var e164Pattern = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

// normalizeE164 strips spaces, dashes, parentheses and dots, converts a
// leading 00 international prefix, and requires E.164 (+, then 7–15
// digits, first non-zero).
func normalizeE164(raw string) (string, bool) {
	s := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '-', '(', ')', '.':
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	if strings.HasPrefix(s, "00") {
		s = "+" + s[2:]
	}
	if !e164Pattern.MatchString(s) {
		return "", false
	}
	return s, true
}

// Sender-ID rules per provider kind. An E.164 number is accepted for
// every kind (it is normalized first). Alphanumeric Sender IDs are
// one-way: there is no number to reply to, so inbound keyword opt-outs
// do not apply to them.
//
//	twilio:  1–11 chars, letters/digits/spaces, at least one letter
//	         (Twilio alphanumeric Sender ID; e.g. "ACME").
//	vonage:  same alphanumeric Sender ID family as twilio (≤11 chars,
//	         letters/digits/spaces, at least one letter; e.g. "ACME").
//	sns:     1–11 chars starting with a letter, letters/digits/spaces
//	         only (AWS SNS SenderID rules; e.g. "ACME").
//	http:    the legacy generic short string (≤32 chars); the far-end
//	         gateway decides what it accepts.
//	android: E.164 only — a device's SIM number; an alphanumeric
//	         Sender ID is meaningless there and is rejected.
//
// The raw (untrimmed) value is validated for twilio/sns so a
// leading/trailing space fails instead of being silently trimmed into
// a valid ID. Rules apply on create and on a from_number patch; rows
// stored before a rule change are not migrated and keep sending.
var (
	twilioSenderIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ]{0,10}$`)
	snsSenderIDPattern    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 ]{0,10}$`)
	smsLetterPattern      = regexp.MustCompile(`[A-Za-z]`)
	snsRegionPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
)

// validSMSFromForKind validates raw against the kind's Sender-ID rules
// and returns the stored (E.164-normalized or trimmed) value.
func validSMSFromForKind(kind, raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if n, ok := normalizeE164(trimmed); ok {
		return n, true
	}
	switch kind {
	case "android":
		return "", false
	case "twilio", "vonage":
		if raw != trimmed || !twilioSenderIDPattern.MatchString(raw) || !smsLetterPattern.MatchString(raw) {
			return "", false
		}
		return trimmed, true
	case "sns":
		if raw != trimmed || !snsSenderIDPattern.MatchString(raw) {
			return "", false
		}
		return trimmed, true
	case "plivo", "telnyx":
		// Plivo/Telnyx send from a provisioned number; E.164 was handled above.
		return "", false
	default: // http and any legacy kind: the generic short-string allowance
		if !validSMSFrom(trimmed) {
			return "", false
		}
		return trimmed, true
	}
}

// smsFromNumberError is the kind-specific from_number rejection message.
func smsFromNumberError(kind string) string {
	switch kind {
	case "twilio":
		return "from_number must be an E.164 number or an alphanumeric Sender ID of 1–11 characters (letters, digits and spaces, at least one letter, e.g. ACME)."
	case "vonage":
		return "from_number must be an E.164 number or an alphanumeric Sender ID of 1–11 characters (letters, digits and spaces, at least one letter, e.g. ACME)."
	case "sns":
		return "from_number must be an E.164 origination number or an alphanumeric Sender ID of 1–11 characters starting with a letter (letters, digits and spaces only, e.g. ACME)."
	case "android":
		return "from_number must be an E.164 number; an Android device sends from its SIM number and cannot use an alphanumeric Sender ID."
	case "plivo":
		return "from_number must be an E.164 number; a Plivo sender sends from a provisioned Plivo number and cannot use an alphanumeric Sender ID."
	case "telnyx":
		return "from_number must be an E.164 number; a Telnyx sender sends from a provisioned Telnyx number and cannot use an alphanumeric Sender ID."
	case "http":
		return "from_number must be E.164 or a short sender-id string (up to 32 characters)."
	default:
		return "from_number must be E.164 or a short sender-id string."
	}
}

// validSMSFrom accepts an E.164 number or a short alphanumeric sender-id
// (the string providers like Twilio accept as From for some accounts).
// Kept as the http kind's generic allowance.
func validSMSFrom(s string) bool {
	if _, ok := normalizeE164(s); ok {
		return true
	}
	if len(s) == 0 || len(s) > 32 || utf8.RuneCountInString(s) > 32 {
		return false
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return false
		}
	}
	return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]*$`).MatchString(s)
}

// --- request/response shapes ---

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
	plain, err := secret.Open(h.secretKey, snd.CredentialsEncrypted)
	if err != nil {
		return false
	}
	c, err := store.UnmarshalSMSCredentials(plain)
	return err == nil && (c.AccountSID != "" || c.AuthToken != "" || c.APIKey != "" || c.APISecret != "" || c.Username != "" || c.Password != "" ||
		c.AccessKeyID != "" || c.SecretAccessKey != "" || c.SessionToken != "")
}

func (h *handlers) sealSMSCreds(c store.SMSCredentials) ([]byte, error) {
	plain, err := c.Marshal()
	if err != nil {
		return nil, err
	}
	if c == (store.SMSCredentials{}) {
		return nil, nil
	}
	return secret.Seal(h.secretKey, plain)
}

func (h *handlers) openSMSCreds(snd store.SMSSender) (store.SMSCredentials, error) {
	if len(snd.CredentialsEncrypted) == 0 {
		return store.SMSCredentials{}, nil
	}
	plain, err := secret.Open(h.secretKey, snd.CredentialsEncrypted)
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
func validSNSConfig(cfg store.SMSConfig) bool {
	region := strings.TrimSpace(cfg.Region)
	if region == "" || strings.HasSuffix(region, "-") || !snsRegionPattern.MatchString(region) {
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
	creds := smsCredsFromRequest(req.Credentials)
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
	if req.Credentials != nil && next.Kind != "android" {
		creds, err := h.openSMSCreds(current)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
			return
		}
		merged := smsCredsMerge(creds, req.Credentials)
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

// --- messages ---

type sendSMSRequest struct {
	To              *string           `json:"to"`
	Body            string            `json:"body"`
	SenderID        *string           `json:"sender_id"`
	InReplyTo       *string           `json:"in_reply_to"`
	MediaURLs       []string          `json:"media_urls"`
	IdempotencyKey  string            `json:"idempotency_key"`
	Metadata        json.RawMessage   `json:"metadata"`
	ScheduledAt     *string           `json:"scheduled_at"`
	TemplateID      *string           `json:"template_id"`
	TemplateVersion *int              `json:"template_version"`
	Variables       map[string]string `json:"variables"`
}

// maxSMSMediaURLs bounds MMS attachments on one send (Twilio accepts up
// to 10 media URLs per message; provider-side per-file size limits
// apply at handoff and are not enforced by herald).
const maxSMSMediaURLs = 10

// validSMSMediaURLs trims and validates MMS attachment URLs: at most
// maxSMSMediaURLs, each a well-formed http(s) URL of at most 2048
// characters. Returns the cleaned list (empty for no media).
func validSMSMediaURLs(raw []string) ([]string, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if len(raw) > maxSMSMediaURLs {
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		u = strings.TrimSpace(u)
		if u == "" || len(u) > 2048 {
			return nil, false
		}
		parsed, err := url.Parse(u)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, false
		}
		out = append(out, u)
	}
	return out, true
}

// smsSenderSupportsMedia reports whether a sender kind carries MMS
// media: twilio (MediaUrl form params) and the generic http adapter
// (media_urls JSON field). sns, vonage and android refuse media at
// send-acceptance time instead of silently dropping it.
func smsSenderSupportsMedia(kind string) bool {
	return kind == "twilio" || kind == "http" || kind == "plivo" || kind == "telnyx"
}

func smsMessageJSON(m store.SMSMessage) gin.H {
	out := gin.H{
		"id": m.ID, "sender_id": nullablePtr(m.SenderID), "to": m.ToNumber,
		"body": m.Body, "status": m.Status, "attempts": m.Attempts,
		"next_attempt_at": m.NextAttemptAt, "created_at": m.CreatedAt, "updated_at": m.UpdatedAt,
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
	if m.DeliveredAt != nil {
		out["delivered_at"] = m.DeliveredAt
	}
	if len(m.Metadata) > 0 {
		var meta any
		if json.Unmarshal(m.Metadata, &meta) == nil {
			out["metadata"] = meta
		}
	}
	if len(m.MediaURLs) > 0 {
		out["media_urls"] = m.MediaURLs
	}
	if m.ScheduledAt != nil {
		out["scheduled_at"] = m.ScheduledAt
	}
	if m.TemplateID != nil {
		out["template_id"] = *m.TemplateID
	}
	if m.TemplateVersion != nil {
		out["template_version"] = *m.TemplateVersion
	}
	if len(m.Variables) > 0 && string(m.Variables) != "{}" {
		var vars any
		if json.Unmarshal(m.Variables, &vars) == nil {
			out["variables"] = vars
		}
	}
	if m.BroadcastID != nil {
		out["broadcast_id"] = *m.BroadcastID
	}
	return out
}

// smsBodyHash is the idempotency payload hash. media_urls and
// in_reply_to join the canonical payload only when present, so a key
// minted before MMS/replies existed still replays against the same
// payload after upgrade.
func smsBodyHash(to, body, senderID string, metadata json.RawMessage, mediaURLs []string, inReplyTo string) []byte {
	return smsBodyHashFull(to, body, senderID, metadata, mediaURLs, inReplyTo, "")
}

func smsBodyHashFull(to, body, senderID string, metadata json.RawMessage, mediaURLs []string, inReplyTo, extra string) []byte {
	var meta any
	_ = json.Unmarshal(metadata, &meta)
	canonical := map[string]any{"to": to, "body": body, "sender_id": senderID, "metadata": meta}
	if len(mediaURLs) > 0 {
		canonical["media_urls"] = mediaURLs
	}
	if inReplyTo != "" {
		canonical["in_reply_to"] = inReplyTo
	}
	if extra != "" {
		canonical["schedule_template"] = extra
	}
	raw, _ := json.Marshal(canonical)
	h := sha256.Sum256(raw)
	return h[:]
}

func (h *handlers) sendSMS(c *gin.Context) {
	var req sendSMSRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS JSON.")
		return
	}
	var templateIDPtr *string
	var templateVersionPtr *int
	variables := json.RawMessage("{}")
	templateID := ""
	if req.TemplateID != nil {
		templateID = strings.TrimSpace(*req.TemplateID)
	}
	if templateID != "" {
		if strings.TrimSpace(req.Body) != "" {
			fail(c, http.StatusBadRequest, "invalid_request", "Send either body or template_id, not both.")
			return
		}
		rendered, version, renderedVars, rerr := h.renderSMSTemplate(c.Request.Context(), keyOf(c).ProjectID, templateID, derefInt(req.TemplateVersion), req.Variables)
		if rerr != nil {
			fail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		req.Body = rendered
		templateIDPtr = &templateID
		templateVersionPtr = &version
		variables = renderedVars
	}
	if n := utf8.RuneCountInString(req.Body); n < 1 || n > maxSMSBodyRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "body must be 1–1600 characters.")
		return
	}
	scheduledAt, scheduledOK := parseScheduledSMSAt(req.ScheduledAt)
	if !scheduledOK {
		fail(c, http.StatusBadRequest, "invalid_request", "scheduled_at must be a future RFC 3339 timestamp.")
		return
	}
	metadata := req.Metadata
	if len(metadata) > 0 {
		if len(metadata) > maxSMSMetadataBytes {
			fail(c, http.StatusBadRequest, "invalid_request", "metadata must be at most 8192 bytes.")
			return
		}
		var obj map[string]any
		if err := json.Unmarshal(metadata, &obj); err != nil || obj == nil {
			fail(c, http.StatusBadRequest, "invalid_request", "metadata must be a JSON object.")
			return
		}
	}
	// Idempotency-Key header takes precedence over the body field when
	// both are sent (documented in the spec); either alone works.
	idemKey := c.GetHeader("Idempotency-Key")
	if idemKey == "" {
		idemKey = req.IdempotencyKey
	}
	if utf8.RuneCountInString(idemKey) > 255 {
		fail(c, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.")
		return
	}
	mediaURLs, mediaOK := validSMSMediaURLs(req.MediaURLs)
	if !mediaOK {
		fail(c, http.StatusBadRequest, "invalid_request", "media_urls must be at most 10 http(s) URLs, each at most 2048 characters.")
		return
	}
	requestedSender := ""
	if req.SenderID != nil {
		requestedSender = strings.TrimSpace(*req.SenderID)
	}
	projectID := keyOf(c).ProjectID
	ctx := c.Request.Context()
	// Reply resolution: with in_reply_to, the recipient defaults to the
	// inbound message's originator and the sender to the identity that
	// received it (replying FROM the same number/device is the point).
	// `to` and `sender_id` may be repeated only when they match those
	// defaults; metadata.reply_to is then recorded automatically.
	inReplyTo := ""
	if req.InReplyTo != nil {
		inReplyTo = strings.TrimSpace(*req.InReplyTo)
	}
	var replySender *store.SMSSender
	to := ""
	if inReplyTo != "" {
		inbound, err := h.store.GetSMSInbound(ctx, projectID, inReplyTo)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "sms_inbound_not_found", "No such inbound SMS message in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound SMS message. Try again shortly.")
			return
		}
		originator, isNumber := normalizeE164(inbound.FromNumber)
		if !isNumber {
			fail(c, http.StatusConflict, "sms_reply_not_possible", "That inbound message did not come from a phone number, so there is no number to reply to.")
			return
		}
		to = originator
		if req.To != nil && strings.TrimSpace(*req.To) != "" {
			given, ok := normalizeE164(*req.To)
			if !ok {
				fail(c, http.StatusBadRequest, "invalid_request", "to must be an E.164 number like +14155550132.")
				return
			}
			if given != to {
				fail(c, http.StatusBadRequest, "invalid_request", "to does not match the inbound message's from_number; with in_reply_to, to must be absent or equal to it.")
				return
			}
		}
		if inbound.SenderID == nil {
			fail(c, http.StatusConflict, "sms_reply_not_possible", "The sender that received that inbound message no longer exists, so there is no identity to reply from.")
			return
		}
		snd, err := h.store.GetSMSSender(ctx, projectID, *inbound.SenderID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusConflict, "sms_reply_not_possible", "The sender that received that inbound message no longer exists, so there is no identity to reply from.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
			return
		}
		if snd.FromNumber != nil {
			if _, isNumber := normalizeE164(*snd.FromNumber); !isNumber {
				fail(c, http.StatusConflict, "sms_reply_not_possible", "That message arrived on an alphanumeric Sender ID, which cannot receive replies; there is no number to reply from.")
				return
			}
		}
		if requestedSender != "" && requestedSender != snd.ID {
			fail(c, http.StatusBadRequest, "invalid_request", "sender_id does not match the inbound message's receiving sender; with in_reply_to, sender_id must be absent or equal to it.")
			return
		}
		replySender = &snd
		merged := map[string]any{}
		_ = json.Unmarshal(metadata, &merged)
		if merged == nil {
			merged = map[string]any{}
		}
		merged["reply_to"] = inbound.ID
		rawMerged, merr := json.Marshal(merged)
		if merr != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not record the reply link. Try again shortly.")
			return
		}
		metadata = rawMerged
	} else {
		if req.To == nil {
			fail(c, http.StatusBadRequest, "invalid_request", "to must be an E.164 number like +14155550132 (or set in_reply_to to reply to an inbound message).")
			return
		}
		normalized, ok := normalizeE164(*req.To)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "to must be an E.164 number like +14155550132.")
			return
		}
		to = normalized
	}
	hashSender := requestedSender
	if replySender != nil {
		hashSender = replySender.ID
	}
	extraHash := ""
	if templateIDPtr != nil || scheduledAt != nil {
		rawExtra, _ := json.Marshal(map[string]any{"scheduled_at": scheduledAt, "template_id": templateIDPtr, "template_version": templateVersionPtr, "variables": json.RawMessage(variables)})
		extraHash = string(rawExtra)
	}
	hash := smsBodyHashFull(to, req.Body, hashSender, metadata, mediaURLs, inReplyTo, extraHash)
	if idemKey != "" {
		if existing, found, err := h.store.FindIdempotentSMS(ctx, projectID, idemKey, hash); err != nil {
			if errors.Is(err, store.ErrIdempotencyConflict) {
				fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
				return
			}
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the idempotency key. Try again shortly.")
			return
		} else if found {
			c.JSON(http.StatusOK, smsMessageJSON(existing))
			return
		}
	}
	// Suppression check pre-queue: a suppressed number still returns 201
	// with status suppressed (and an sms.suppressed event), mirroring
	// email semantics.
	suppressed := false
	hits, err := h.store.SuppressedAddresses(ctx, projectID, []string{to})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check suppressions. Try again shortly.")
		return
	}
	if sup, hit := hits[to]; hit && sup.Type == "sms" {
		suppressed = true
	}
	var senderID *string
	chosenKind := ""
	if replySender != nil {
		if !replySender.Enabled && !suppressed {
			fail(c, http.StatusBadRequest, "invalid_request", "That SMS sender is disabled.")
			return
		}
		senderID = &replySender.ID
		chosenKind = replySender.Kind
	} else if requestedSender != "" {
		snd, err := h.store.GetSMSSender(ctx, projectID, requestedSender)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
			return
		}
		if !snd.Enabled && !suppressed {
			fail(c, http.StatusBadRequest, "invalid_request", "That SMS sender is disabled.")
			return
		}
		senderID = &snd.ID
		chosenKind = snd.Kind
	} else if !suppressed {
		snd, err := h.store.FirstEnabledSMSSender(ctx, projectID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "no_sms_sender", "This project has no enabled SMS sender; create one at POST /v1/sms/senders first.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not assign an SMS sender. Try again shortly.")
			return
		}
		senderID = &snd.ID
		chosenKind = snd.Kind
	}
	// MMS kinds refuse at send-acceptance time rather than silently
	// dropping attachments. A suppressed recipient is recorded-only
	// (never handed over), so the kind check does not apply to it.
	if len(mediaURLs) > 0 && !suppressed && senderID != nil && !smsSenderSupportsMedia(chosenKind) {
		fail(c, http.StatusBadRequest, "unsupported_media", "MMS media_urls are only supported by twilio, plivo, telnyx and http senders; the sns, vonage and android kinds cannot carry attachments.")
		return
	}
	created, duplicate, err := h.store.CreateSMSMessage(ctx, store.CreateSMSInput{
		ProjectID: projectID, SenderID: senderID, ToNumber: to, Body: req.Body, MediaURLs: mediaURLs,
		IdempotencyKey: idemKey, IdempotencyHash: hash, Metadata: metadata,
		Suppressed: suppressed, Actor: actorOf(c), ScheduledAt: scheduledAt,
		TemplateID: templateIDPtr, TemplateVersion: templateVersionPtr, Variables: variables,
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "create sms message", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the SMS. Try again shortly.")
		return
	}
	status := http.StatusCreated
	if duplicate {
		status = http.StatusOK
	}
	c.JSON(status, smsMessageJSON(created))
}

func (h *handlers) listSMSMessages(c *gin.Context) {
	f := store.SMSFilter{Status: c.Query("status"), SenderID: c.Query("sender_id")}
	if to := c.Query("to"); to != "" {
		if n, ok := normalizeE164(to); ok {
			f.To = n
		} else {
			f.To = to
		}
	}
	msgs, next, err := h.store.ListSMSMessages(c.Request.Context(), keyOf(c).ProjectID, f, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list SMS messages. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, m := range msgs {
		data = append(data, smsMessageJSON(m))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getSMSMessage(c *gin.Context) {
	m, err := h.store.GetSMSMessage(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_not_found", "No such SMS message in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS message. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsMessageJSON(m))
}

// resendSMSMessage queues a new message copied from a stored one
// (to/body/sender/metadata, with metadata.resend_of naming the source),
// through the same send path as POST /v1/sms/messages: suppression
// pre-check, sender assignment, actor-recorded queue event. Only
// finished messages resend (sent/delivered/failed — emails resend any
// stored body, but an in-flight SMS resend would double-send while the
// original may still land; suppressed/canceled were never sent by
// choice, so they answer 409 sms_not_resendable). An Idempotency-Key
// header dedupes a repeated resend.
func (h *handlers) resendSMSMessage(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	src, err := h.store.GetSMSMessage(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_not_found", "No such SMS message in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS message. Try again shortly.")
		return
	}
	switch src.Status {
	case "sent", "delivered", "failed":
	default:
		fail(c, http.StatusConflict, "sms_not_resendable", "Only a sent, delivered or failed SMS message can be resent.")
		return
	}
	meta := map[string]any{}
	_ = json.Unmarshal(src.Metadata, &meta)
	if meta == nil {
		meta = map[string]any{}
	}
	meta["resend_of"] = src.ID
	metadata, merr := json.Marshal(meta)
	if merr != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not copy the SMS message. Try again shortly.")
		return
	}
	idemKey := c.GetHeader("Idempotency-Key")
	if utf8.RuneCountInString(idemKey) > 255 {
		fail(c, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key may be at most 255 characters.")
		return
	}
	senderStr := ""
	if src.SenderID != nil {
		senderStr = *src.SenderID
	}
	hash := smsBodyHash(src.ToNumber, src.Body, senderStr, metadata, src.MediaURLs, "")
	if idemKey != "" {
		if existing, found, ferr := h.store.FindIdempotentSMS(ctx, projectID, idemKey, hash); ferr != nil {
			if errors.Is(ferr, store.ErrIdempotencyConflict) {
				fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
				return
			}
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the idempotency key. Try again shortly.")
			return
		} else if found {
			c.JSON(http.StatusOK, smsMessageJSON(existing))
			return
		}
	}
	suppressed := false
	hits, err := h.store.SuppressedAddresses(ctx, projectID, []string{src.ToNumber})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check suppressions. Try again shortly.")
		return
	}
	if sup, hit := hits[src.ToNumber]; hit && sup.Type == "sms" {
		suppressed = true
	}
	var senderID *string
	chosenKind := ""
	assignFirst := func() bool {
		snd, ferr := h.store.FirstEnabledSMSSender(ctx, projectID)
		if errors.Is(ferr, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "no_sms_sender", "This project has no enabled SMS sender; create one at POST /v1/sms/senders first.")
			return false
		}
		if ferr != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not assign an SMS sender. Try again shortly.")
			return false
		}
		senderID = &snd.ID
		chosenKind = snd.Kind
		return true
	}
	if src.SenderID != nil {
		snd, ferr := h.store.GetSMSSender(ctx, projectID, *src.SenderID)
		switch {
		case errors.Is(ferr, store.ErrNotFound):
			// Sender deleted after the original send (its history rows
			// normally null sender_id; a racing delete lands here):
			// fall back to the default assignment, like a fresh send.
			if !suppressed && !assignFirst() {
				return
			}
		case ferr != nil:
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
			return
		case !snd.Enabled && !suppressed:
			fail(c, http.StatusBadRequest, "invalid_request", "That SMS sender is disabled.")
			return
		default:
			senderID = &snd.ID
			chosenKind = snd.Kind
		}
	} else if !suppressed && !assignFirst() {
		return
	}
	if len(src.MediaURLs) > 0 && !suppressed && senderID != nil && !smsSenderSupportsMedia(chosenKind) {
		fail(c, http.StatusBadRequest, "unsupported_media", "MMS media_urls are only supported by twilio, plivo, telnyx and http senders; the sns, vonage and android kinds cannot carry attachments.")
		return
	}
	created, duplicate, err := h.store.CreateSMSMessage(ctx, store.CreateSMSInput{
		ProjectID: projectID, SenderID: senderID, ToNumber: src.ToNumber, Body: src.Body, MediaURLs: src.MediaURLs,
		IdempotencyKey: idemKey, IdempotencyHash: hash, Metadata: metadata,
		Suppressed: suppressed, Actor: actorOf(c),
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "resend sms message", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the SMS. Try again shortly.")
		return
	}
	status := http.StatusCreated
	if duplicate {
		status = http.StatusOK
	}
	c.JSON(status, smsMessageJSON(created))
}

func (h *handlers) cancelSMSMessage(c *gin.Context) {
	m, err := h.store.CancelSMSMessage(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_not_found", "No such SMS message in this project.")
		return
	}
	if errors.Is(err, store.ErrSMSNotCancellable) {
		fail(c, http.StatusConflict, "sms_not_cancellable", "Only a queued or scheduled message can be canceled.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not cancel the SMS message. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsMessageJSON(m))
}

// --- Android device gateway (device-token auth, not an API key) ---

// authenticateSMSDevice resolves the Bearer device token to an enabled
// android sender. Unknown/revoked/disabled tokens answer 404 so the
// gateway enumerates nothing.
func authenticateSMSDevice(log *slog.Logger, st *store.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !ok || !apikey.PlausibleDeviceToken(token) {
			fail(c, http.StatusNotFound, "not_found", "No such SMS device.")
			return
		}
		snd, err := st.SMSSenderByTokenHash(c.Request.Context(), apikey.Hash(token))
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "No such SMS device.")
			return
		}
		if err != nil {
			log.ErrorContext(c.Request.Context(), "authenticate sms device", "error", err, "request_id", c.GetString(ctxRequestID))
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the device token. Try again shortly.")
			return
		}
		c.Set(ctxSMSSender, snd)
		c.Next()
	}
}

func smsSenderOf(c *gin.Context) store.SMSSender {
	v, _ := c.Get(ctxSMSSender)
	snd, _ := v.(store.SMSSender)
	return snd
}

type smsPollRequest struct {
	// TimeoutSeconds bounds the long-poll hold (default and cap 25).
	TimeoutSeconds *int `json:"timeout_seconds"`
}

func (h *handlers) pollSMS(c *gin.Context) {
	snd := smsSenderOf(c)
	var req smsPollRequest
	_ = c.ShouldBindJSON(&req) // empty body is fine; bind errors just use the default
	hold := 25 * time.Second
	if req.TimeoutSeconds != nil {
		hold = time.Duration(*req.TimeoutSeconds) * time.Second
		if hold < 0 {
			hold = 0
		}
		if hold > 25*time.Second {
			hold = 25 * time.Second
		}
	}
	ctx := c.Request.Context()
	deadline := time.Now().Add(hold)
	_, _ = h.store.PromoteDueScheduledSMS(ctx)
	for {
		// Reclaim this device's expired claim inline so a device that
		// died mid-send frees its queue without waiting for the worker.
		_, _ = h.store.ReclaimExpiredSMS(ctx, smsDeviceLease)
		if m, claimed, err := h.store.ClaimSMSForDevice(ctx, snd.ID); err == nil && claimed {
			if quiet, until := snd.QuietUntil(time.Now()); quiet {
				_ = h.store.DeferSMS(ctx, m.ID, until)
				c.Status(http.StatusNoContent)
				return
			}
			_ = h.store.TouchSMSSenderHeartbeat(ctx, snd.ID, nil, nil, nil)
			c.JSON(http.StatusOK, gin.H{"message_id": m.ID, "to": m.ToNumber, "body": m.Body})
			return
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			c.Status(http.StatusNoContent)
			return
		}
		select {
		case <-ctx.Done():
			c.Status(http.StatusNoContent)
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

const smsDeviceLease = 2 * time.Minute

type smsResultRequest struct {
	MessageID         string  `json:"message_id"`
	Status            string  `json:"status"`
	Error             *string `json:"error"`
	ProviderMessageID *string `json:"provider_message_id"`
}

func (h *handlers) resultSMS(c *gin.Context) {
	snd := smsSenderOf(c)
	var req smsResultRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS result JSON.")
		return
	}
	if req.MessageID == "" || (req.Status != "sent" && req.Status != "failed") {
		fail(c, http.StatusBadRequest, "invalid_request", "message_id and a status of sent or failed are required.")
		return
	}
	errDetail, provID := "", ""
	if req.Error != nil {
		errDetail = *req.Error
	}
	if req.ProviderMessageID != nil {
		provID = *req.ProviderMessageID
	}
	m, err := h.store.CompleteSMSDeviceResult(c.Request.Context(), snd.ID, req.MessageID, req.Status == "sent", errDetail, provID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_not_found", "No such SMS message.")
		return
	}
	if errors.Is(err, store.ErrSMSNotCancellable) {
		fail(c, http.StatusConflict, "sms_not_claimed", "That message is not claimed by this device.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not record the SMS result. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsMessageJSON(m))
}

type smsHeartbeatRequest struct {
	BatteryPercent *int    `json:"battery_percent"`
	SignalDBM      *int    `json:"signal_dbm"`
	AppVersion     *string `json:"app_version"`
}

func (h *handlers) heartbeatSMS(c *gin.Context) {
	snd := smsSenderOf(c)
	var req smsHeartbeatRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS heartbeat JSON.")
		return
	}
	if req.BatteryPercent != nil && (*req.BatteryPercent < 0 || *req.BatteryPercent > 100) {
		fail(c, http.StatusBadRequest, "invalid_request", "battery_percent must be 0–100.")
		return
	}
	if err := h.store.TouchSMSSenderHeartbeat(c.Request.Context(), snd.ID, req.BatteryPercent, req.SignalDBM, req.AppVersion); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not record the heartbeat. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"min_interval_seconds": int(snd.MinInterval() / time.Second)})
}

func (h *handlers) registerSMSRoutes(v1 *gin.RouterGroup) {
	v1.POST("/sms/messages", need(apikey.SMSSend), h.sendSMS)
	v1.GET("/sms/messages", need(apikey.SMSRead), h.listSMSMessages)
	v1.GET("/sms/messages/:id", need(apikey.SMSRead), h.getSMSMessage)
	v1.POST("/sms/messages/:id/cancel", need(apikey.SMSSend), h.cancelSMSMessage)
	v1.POST("/sms/messages/:id/resend", need(apikey.SMSSend), h.resendSMSMessage)
	v1.GET("/sms/inbound", need(apikey.SMSRead), h.listSMSInbound)
	v1.GET("/sms/inbound/:id", need(apikey.SMSRead), h.getSMSInbound)
	v1.GET("/sms/conversations", need(apikey.SMSRead), h.listSMSConversations)
	v1.GET("/sms/conversations/:number", need(apikey.SMSRead), h.getSMSConversation)
	v1.POST("/sms/senders", need(apikey.SMSAdmin), h.createSMSSender)
	v1.GET("/sms/senders", need(apikey.SMSRead), h.listSMSSenders)
	v1.GET("/sms/senders/:id", need(apikey.SMSRead), h.getSMSSender)
	v1.PATCH("/sms/senders/:id", need(apikey.SMSAdmin), h.updateSMSSender)
	v1.DELETE("/sms/senders/:id", need(apikey.SMSAdmin), h.deleteSMSSender)
	v1.POST("/sms/senders/:id/rotate-token", need(apikey.SMSAdmin), h.rotateSMSToken)
	v1.POST("/sms/senders/:id/test", need(apikey.SMSAdmin), h.testSMSSender)
	v1.POST("/sms/batch", need(apikey.SMSSend), h.sendSMSBatch)
	v1.POST("/sms/lookup", need(apikey.SMSRead), h.lookupSMSNumber)
	v1.POST("/sms/templates", need(apikey.SMSAdmin), h.createSMSTemplate)
	v1.GET("/sms/templates", need(apikey.SMSRead), h.listSMSTemplates)
	v1.GET("/sms/templates/:id", need(apikey.SMSRead), h.getSMSTemplate)
	v1.PATCH("/sms/templates/:id", need(apikey.SMSAdmin), h.updateSMSTemplate)
	v1.DELETE("/sms/templates/:id", need(apikey.SMSAdmin), h.deleteSMSTemplate)
	v1.GET("/sms/templates/:id/versions", need(apikey.SMSRead), h.listSMSTemplateVersions)
	v1.POST("/sms/templates/:id/preview", need(apikey.SMSRead), h.previewSMSTemplate)
	v1.POST("/sms/broadcasts", need(apikey.SMSAdmin), h.createSMSBroadcast)
	v1.GET("/sms/broadcasts", need(apikey.SMSRead), h.listSMSBroadcasts)
	v1.GET("/sms/broadcasts/:id", need(apikey.SMSRead), h.getSMSBroadcast)
	v1.DELETE("/sms/broadcasts/:id", need(apikey.SMSAdmin), h.deleteSMSBroadcast)
	v1.POST("/sms/broadcasts/:id/send", need(apikey.SMSSend), h.sendSMSBroadcast)
	v1.POST("/sms/broadcasts/:id/cancel", need(apikey.SMSAdmin), h.cancelSMSBroadcast)
}

func (h *handlers) registerSMSGatewayRoutes(r *gin.Engine) {
	g := r.Group("/v1/sms-gateway", authenticateSMSDevice(h.log, h.store))
	g.POST("/poll", h.pollSMS)
	g.POST("/result", h.resultSMS)
	g.POST("/heartbeat", h.heartbeatSMS)
	g.POST("/inbound", h.inboundSMS)
}
