package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/smsprovider"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/voiceprovider"
)

func validVoiceSenderKind(k string) bool {
	return k == "twilio" || k == "telnyx" || k == "plivo" || k == "http"
}

func validVoiceCallStatus(s string) bool {
	switch s {
	case "queued", "scheduled", "dialing", "ringing", "in_progress", "completed", "busy", "no_answer", "failed", "suppressed", "canceled", "test":
		return true
	}
	return false
}

func validateVoiceConfigURL(ctx context.Context, guard *netguard.Guard, raw, field string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%s must be an http(s) URL", field)
	}
	if guard != nil {
		if err := guard.ValidateURL(ctx, raw); err != nil {
			return fmt.Errorf("%s rejected by egress policy: %w", field, err)
		}
	}
	return nil
}

func validateVoiceSenderConfig(ctx context.Context, guard *netguard.Guard, kind string, cfg *voiceprovider.Config) error {
	if cfg == nil {
		cfg = &voiceprovider.Config{}
	}
	if err := validateVoiceConfigURL(ctx, guard, cfg.BaseURL, "config.base_url"); err != nil {
		return err
	}
	if err := validateVoiceConfigURL(ctx, guard, cfg.Endpoint, "config.endpoint"); err != nil {
		return err
	}
	if err := validateVoiceConfigURL(ctx, guard, cfg.AnswerURL, "config.answer_url"); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(cfg.AuthStyle)) {
	case "", "bearer", "basic", "none":
	default:
		return errors.New("config.auth_style must be bearer, basic or none")
	}
	if kind == "http" && strings.TrimSpace(cfg.Endpoint) == "" {
		return errors.New("config.endpoint is required for http voice senders")
	}
	return nil
}

func validateVoiceSenderCredentials(kind string, creds *voiceprovider.Credentials) error {
	if creds == nil {
		creds = &voiceprovider.Credentials{}
	}
	switch kind {
	case "twilio":
		if strings.TrimSpace(creds.AccountSID) == "" || strings.TrimSpace(creds.AuthToken) == "" {
			return errors.New("twilio voice senders require credentials.account_sid and credentials.auth_token")
		}
	case "telnyx":
		if strings.TrimSpace(creds.APIKey) == "" || strings.TrimSpace(creds.ConnectionID) == "" {
			return errors.New("telnyx voice senders require credentials.api_key and credentials.connection_id")
		}
		if strings.TrimSpace(creds.PublicKey) == "" && strings.TrimSpace(creds.CallbackSecret) == "" {
			return errors.New("telnyx voice senders require credentials.public_key or credentials.callback_secret so webhooks fail closed")
		}
	case "plivo":
		if strings.TrimSpace(creds.AuthID) == "" || strings.TrimSpace(creds.AuthToken) == "" {
			return errors.New("plivo voice senders require credentials.auth_id and credentials.auth_token")
		}
	case "http":
		if strings.TrimSpace(creds.CallbackSecret) == "" {
			return errors.New("http voice senders require credentials.callback_secret so webhooks fail closed")
		}
	}
	return nil
}

func voiceSenderJSON(s store.VoiceSender) gin.H {
	var cfg map[string]any
	if len(s.ConfigJSON) > 0 {
		_ = json.Unmarshal(s.ConfigJSON, &cfg)
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	return gin.H{
		"id":              s.ID,
		"kind":            s.Kind,
		"name":            s.Name,
		"enabled":         s.Enabled,
		"from_number":     s.FromNumber,
		"credentials_set": len(s.CredentialsEncrypted) > 0,
		"config":          cfg,
		"created_at":      s.CreatedAt,
		"updated_at":      s.UpdatedAt,
	}
}

func voiceCallJSON(c store.VoiceCall) gin.H {
	var meta map[string]any
	if len(c.Metadata) > 0 {
		_ = json.Unmarshal(c.Metadata, &meta)
	}
	if meta == nil {
		meta = map[string]any{}
	}
	return gin.H{
		"id":               c.ID,
		"mode":             c.Mode,
		"sender_id":        c.SenderID,
		"to":               c.ToNumber,
		"from":             c.FromNumber,
		"tts_text":         c.TTSText,
		"tts_voice":        c.TTSVoice,
		"tts_language":     c.TTSLanguage,
		"audio_url":        c.AudioURL,
		"record":           c.Record,
		"status":           c.Status,
		"attempts":         c.Attempts,
		"scheduled_at":     c.ScheduledAt,
		"provider_call_id": c.ProviderCallID,
		"duration_seconds": c.DurationSeconds,
		"recording_url":    c.RecordingURL,
		"has_recording":    c.RecordingURL != nil && *c.RecordingURL != "",
		"last_error":       c.LastError,
		"started_at":       c.StartedAt,
		"answered_at":      c.AnsweredAt,
		"ended_at":         c.EndedAt,
		"metadata":         meta,
		"created_at":       c.CreatedAt,
		"updated_at":       c.UpdatedAt,
	}
}

func voiceInboundJSON(c store.VoiceInboundCall) gin.H {
	var raw map[string]any
	if len(c.RawPayload) > 0 {
		_ = json.Unmarshal(c.RawPayload, &raw)
	}
	if raw == nil {
		raw = map[string]any{}
	}
	return gin.H{
		"id":               c.ID,
		"sender_id":        c.SenderID,
		"from_number":      c.FromNumber,
		"to_number":        c.ToNumber,
		"provider_call_id": c.ProviderCallID,
		"status":           c.Status,
		"duration_seconds": c.DurationSeconds,
		"recording_url":    c.RecordingURL,
		"digits":           c.Digits,
		"raw_payload":      raw,
		"created_at":       c.CreatedAt,
	}
}

func (h *handlers) sealVoiceCreds(raw *voiceprovider.Credentials) ([]byte, error) {
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	return secret.SealWith(h.secretKeyring, h.secretKey, data)
}

func (h *handlers) openVoiceCreds(blob []byte) (voiceprovider.Credentials, error) {
	var creds voiceprovider.Credentials
	if len(blob) == 0 {
		return creds, nil
	}
	plain, err := secret.OpenWith(h.secretKeyring, h.secretKey, blob)
	if err != nil {
		return creds, err
	}
	err = json.Unmarshal(plain, &creds)
	return creds, err
}

func (h *handlers) listVoiceSenders(c *gin.Context) {
	rows, err := h.store.ListVoiceSenders(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list voice senders. Try again shortly.")
		return
	}
	data := make([]gin.H, 0, len(rows))
	for _, s := range rows {
		data = append(data, voiceSenderJSON(s))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getVoiceSender(c *gin.Context) {
	snd, err := h.store.GetVoiceSender(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no voice sender with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read that voice sender.")
		return
	}
	c.JSON(http.StatusOK, voiceSenderJSON(snd))
}

type createVoiceSenderRequest struct {
	Kind                        string                     `json:"kind"`
	Name                        string                     `json:"name"`
	Enabled                     *bool                      `json:"enabled"`
	FromNumber                  string                     `json:"from_number"`
	Credentials                 *voiceprovider.Credentials `json:"credentials"`
	CopyCredentialsFromSenderID string                     `json:"copy_credentials_from_sender_id"`
	Config                      *voiceprovider.Config      `json:"config"`
}

func (h *handlers) createVoiceSender(c *gin.Context) {
	var req createVoiceSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid voice sender JSON.")
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if !validVoiceSenderKind(kind) {
		fail(c, http.StatusBadRequest, "invalid_request", "kind must be twilio, telnyx, plivo or http.")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 120 {
		fail(c, http.StatusBadRequest, "invalid_request", "name must be 1 to 120 characters.")
		return
	}
	from, ok := normalizeE164(req.FromNumber)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "from_number must be a valid E.164 number.")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if err := validateVoiceSenderConfig(c.Request.Context(), h.webhookGuard, kind, req.Config); err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	credsToSave := req.Credentials
	if srcID := strings.TrimSpace(req.CopyCredentialsFromSenderID); srcID != "" {
		src, err := h.store.GetVoiceSender(c.Request.Context(), keyOf(c).ProjectID, srcID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "copy_credentials_from_sender_id was not found in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load source voice sender.")
			return
		}
		if src.Kind != kind {
			fail(c, http.StatusBadRequest, "invalid_request", "Source voice sender kind ("+src.Kind+") does not match "+kind+".")
			return
		}
		copied, err := h.openVoiceCreds(src.CredentialsEncrypted)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not decrypt source voice sender credentials.")
			return
		}
		credsToSave = &copied
	}
	if err := validateVoiceSenderCredentials(kind, credsToSave); err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	var cfgRaw json.RawMessage = json.RawMessage("{}")
	if req.Config != nil {
		if b, err := json.Marshal(req.Config); err == nil {
			cfgRaw = b
		}
	}
	sealed, err := h.sealVoiceCreds(credsToSave)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not seal voice sender credentials.")
		return
	}
	snd, err := h.store.CreateVoiceSender(c.Request.Context(), store.VoiceSender{
		ProjectID:            keyOf(c).ProjectID,
		Kind:                 kind,
		Name:                 name,
		Enabled:              enabled,
		FromNumber:           from,
		CredentialsEncrypted: sealed,
		ConfigJSON:           cfgRaw,
	}, actorOf(c))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create voice sender.")
		return
	}
	c.JSON(http.StatusCreated, voiceSenderJSON(snd))
}

type updateVoiceSenderRequest struct {
	Name        *string                    `json:"name"`
	Enabled     *bool                      `json:"enabled"`
	FromNumber  *string                    `json:"from_number"`
	Credentials *voiceprovider.Credentials `json:"credentials"`
	Config      *voiceprovider.Config      `json:"config"`
}

func (h *handlers) updateVoiceSender(c *gin.Context) {
	var req updateVoiceSenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid voice sender JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	existing, err := h.store.GetVoiceSender(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no voice sender with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read voice sender.")
		return
	}
	var in store.UpdateVoiceSenderInput
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" || len([]rune(n)) > 120 {
			fail(c, http.StatusBadRequest, "invalid_request", "name must be 1 to 120 characters.")
			return
		}
		in.Name = &n
	}
	in.Enabled = req.Enabled
	if req.FromNumber != nil {
		from, ok := normalizeE164(*req.FromNumber)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "from_number must be a valid E.164 number.")
			return
		}
		in.FromNumber = &from
	}
	if req.Credentials != nil {
		if err := validateVoiceSenderCredentials(existing.Kind, req.Credentials); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		sealed, err := h.sealVoiceCreds(req.Credentials)
		if err != nil {
			fail(c, http.StatusInternalServerError, "internal_error", "Could not seal voice sender credentials.")
			return
		}
		in.CredentialsEncrypted = sealed
	}
	if req.Config != nil {
		if err := validateVoiceSenderConfig(ctx, h.webhookGuard, existing.Kind, req.Config); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if b, err := json.Marshal(req.Config); err == nil {
			in.ConfigJSON = b
		}
	}
	snd, err := h.store.UpdateVoiceSender(ctx, projectID, c.Param("id"), in, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no voice sender with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update voice sender.")
		return
	}
	c.JSON(http.StatusOK, voiceSenderJSON(snd))
}

func (h *handlers) deleteVoiceSender(c *gin.Context) {
	err := h.store.DeleteVoiceSender(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no voice sender with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete voice sender.")
		return
	}
	c.Status(http.StatusNoContent)
}

type createVoiceCallRequest struct {
	To             string          `json:"to"`
	From           string          `json:"from"`
	SenderID       string          `json:"sender_id"`
	TTSText        string          `json:"tts_text"`
	TTSVoice       string          `json:"tts_voice"`
	TTSLanguage    string          `json:"tts_language"`
	AudioURL       string          `json:"audio_url"`
	Record         bool            `json:"record"`
	ScheduledAt    *time.Time      `json:"scheduled_at"`
	Metadata       json.RawMessage `json:"metadata"`
	IdempotencyKey string          `json:"idempotency_key"`
}

func (h *handlers) createVoiceCall(c *gin.Context) {
	var req createVoiceCallRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid voice call JSON.")
		return
	}
	to, ok := normalizeE164(req.To)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "to must be a valid E.164 number.")
		return
	}
	ttsText := strings.TrimSpace(req.TTSText)
	ttsVoice := strings.TrimSpace(req.TTSVoice)
	ttsLanguage := strings.TrimSpace(req.TTSLanguage)
	audioURL := strings.TrimSpace(req.AudioURL)
	if ttsText == "" && audioURL == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "Provide either tts_text or audio_url.")
		return
	}
	if len(ttsText) > 4000 {
		fail(c, http.StatusBadRequest, "invalid_request", "tts_text must be at most 4000 characters.")
		return
	}
	if len(ttsVoice) > 80 {
		fail(c, http.StatusBadRequest, "invalid_request", "tts_voice must be at most 80 characters.")
		return
	}
	if len(ttsLanguage) > 20 {
		fail(c, http.StatusBadRequest, "invalid_request", "tts_language must be at most 20 characters.")
		return
	}
	if len(audioURL) > 2048 {
		fail(c, http.StatusBadRequest, "invalid_request", "audio_url must be at most 2048 characters.")
		return
	}
	if audioURL != "" {
		if err := h.webhookGuard.ValidateURL(c.Request.Context(), audioURL); err != nil {
			fail(c, http.StatusBadRequest, "invalid_url", "audio_url rejected by egress policy: "+err.Error())
			return
		}
	}
	ctx := c.Request.Context()
	key := keyOf(c)
	projectID := key.ProjectID
	mode := string(key.Mode)
	if mode != string(apikey.Test) {
		mode = string(apikey.Live)
	}
	if mode == string(apikey.Live) && !h.requireDestinationAllowed(c, to) {
		return
	}

	var meta json.RawMessage
	if len(req.Metadata) > 0 {
		if len(req.Metadata) > 16<<10 {
			fail(c, http.StatusBadRequest, "invalid_request", "metadata must be at most 16 KiB.")
			return
		}
		var obj map[string]any
		if err := json.Unmarshal(req.Metadata, &obj); err != nil || obj == nil {
			fail(c, http.StatusBadRequest, "invalid_request", "metadata must be a JSON object.")
			return
		}
		canonical, err := json.Marshal(obj)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "metadata must be a JSON object.")
			return
		}
		meta = canonical
	}

	var snd store.VoiceSender
	var senderID *string
	var err error
	if sid := strings.TrimSpace(req.SenderID); sid != "" {
		snd, err = h.store.GetVoiceSender(ctx, projectID, sid)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "voice_sender_not_found", "No such voice sender in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read voice sender.")
			return
		}
		if !snd.Enabled {
			fail(c, http.StatusBadRequest, "invalid_request", "That voice sender is disabled.")
			return
		}
		senderID = &snd.ID
	} else if mode != string(apikey.Test) {
		snd, err = h.store.FirstEnabledVoiceSender(ctx, projectID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "no_voice_sender", "This project has no enabled voice sender; create one at POST /v1/voice/senders first.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not assign a voice sender.")
			return
		}
		senderID = &snd.ID
	}
	from := snd.FromNumber
	if mode == string(apikey.Test) && senderID == nil {
		from = ""
	}
	if strings.TrimSpace(req.From) != "" {
		n, ok := normalizeE164(req.From)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "from must be a valid E.164 number.")
			return
		}
		from = n
	}

	hits, err := h.store.SuppressedAddressesForChannel(ctx, projectID, "voice", []string{to})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check DNC suppressions.")
		return
	}
	sup, hit := hits[to]
	suppressed := hit && sup.Type == "voice"

	idemKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if idemKey == "" {
		idemKey = strings.TrimSpace(req.IdempotencyKey)
	}
	if len(idemKey) > 255 {
		fail(c, http.StatusBadRequest, "invalid_request", "Idempotency-Key may be at most 255 characters.")
		return
	}
	var ttsPtr, voicePtr, langPtr, audioPtr *string
	if ttsText != "" {
		ttsPtr = &ttsText
	}
	if ttsVoice != "" {
		voicePtr = &ttsVoice
	}
	if ttsLanguage != "" {
		langPtr = &ttsLanguage
	}
	if audioURL != "" {
		audioPtr = &audioURL
	}
	call, replayed, err := h.store.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID:      projectID,
		Mode:           mode,
		SenderID:       senderID,
		ToNumber:       to,
		FromNumber:     from,
		TTSText:        ttsPtr,
		TTSVoice:       voicePtr,
		TTSLanguage:    langPtr,
		AudioURL:       audioPtr,
		Record:         req.Record,
		ScheduledAt:    req.ScheduledAt,
		Suppressed:     suppressed,
		IdempotencyKey: idemKey,
		Metadata:       meta,
		Actor:          actorOf(c),
		DailyCap:       h.voiceDailyCap,
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different call payload.")
		return
	}
	if errors.Is(err, store.ErrVoiceDailyLimit) {
		fail(c, http.StatusTooManyRequests, "daily_cap_reached", voiceDailyCapMessage)
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue voice call.")
		return
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	c.JSON(status, voiceCallJSON(call))
}

func (h *handlers) listVoiceCalls(c *gin.Context) {
	mode := keyOf(c).Mode
	if raw, present := c.GetQuery("mode"); present {
		if raw != string(apikey.Live) && raw != string(apikey.Test) {
			fail(c, http.StatusBadRequest, "invalid_filter", "mode must be live or test.")
			return
		}
		if keyOf(c).Mode == string(apikey.Test) && raw == string(apikey.Live) {
			fail(c, http.StatusForbidden, "test_key_live_mode_forbidden", "Test keys cannot read live voice calls.")
			return
		}
		mode = raw
	}
	f := store.VoiceCallFilter{
		Mode:     mode,
		Status:   strings.TrimSpace(c.Query("status")),
		SenderID: strings.TrimSpace(c.Query("sender_id")),
		To:       strings.TrimSpace(c.Query("to")),
	}
	if f.Status != "" && !validVoiceCallStatus(f.Status) {
		fail(c, http.StatusBadRequest, "invalid_filter", "Unknown voice call status.")
		return
	}
	rows, next, err := h.store.ListVoiceCalls(c.Request.Context(), keyOf(c).ProjectID, f, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list voice calls.")
		return
	}
	data := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		data = append(data, voiceCallJSON(r))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getVoiceCall(c *gin.Context) {
	call, err := h.store.GetVoiceCall(c.Request.Context(), keyOf(c).ProjectID, keyOf(c).Mode, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no voice call with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read voice call.")
		return
	}
	c.JSON(http.StatusOK, voiceCallJSON(call))
}

func (h *handlers) cancelVoiceCall(c *gin.Context) {
	call, err := h.store.CancelVoiceCall(c.Request.Context(), keyOf(c).ProjectID, keyOf(c).Mode, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no voice call with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrVoiceCallNotCancelable) {
		fail(c, http.StatusConflict, "voice_call_not_cancelable", "Only queued or scheduled voice calls can be canceled.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not cancel voice call.")
		return
	}
	c.JSON(http.StatusOK, voiceCallJSON(call))
}

// safeRecordingContentType reflects only audio types from the provider (or
// application/octet-stream when unnamed/unsafe); an active origin's
// text/html response is never passed through verbatim.
func safeRecordingContentType(raw string) string {
	media, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "application/octet-stream"
	}
	switch strings.ToLower(media) {
	case "audio/mpeg", "audio/wav", "audio/x-wav", "audio/ogg", "audio/mp4", "audio/aac", "audio/webm", "application/octet-stream":
		return strings.ToLower(media)
	default:
		return "application/octet-stream"
	}
}

func safeRecordingFilename(callID string) string {
	var b strings.Builder
	for _, r := range callID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "recording.bin"
	}
	return b.String() + ".audio"
}

func (h *handlers) getVoiceCallRecording(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	call, err := h.store.GetVoiceCall(ctx, projectID, keyOf(c).Mode, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no voice call with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read voice call.")
		return
	}
	if call.RecordingURL == nil || *call.RecordingURL == "" {
		fail(c, http.StatusNotFound, "recording_not_found", "This voice call has no recording.")
		return
	}
	if err := h.webhookGuard.ValidateURL(ctx, *call.RecordingURL); err != nil {
		fail(c, http.StatusBadGateway, "recording_blocked", "Recording URL rejected by egress policy.")
		return
	}
	var creds voiceprovider.Credentials
	var cfg voiceprovider.Config
	kind := "http"
	from := call.FromNumber
	if call.SenderID != nil {
		if snd, err := h.store.GetVoiceSender(ctx, projectID, *call.SenderID); err == nil {
			kind = snd.Kind
			from = snd.FromNumber
			creds, _ = h.openVoiceCreds(snd.CredentialsEncrypted)
			_ = json.Unmarshal(snd.ConfigJSON, &cfg)
		}
	}
	if kind == "http" && cfg.Endpoint == "" {
		cfg.Endpoint = *call.RecordingURL
	}
	adapter, err := voiceprovider.New(kind, creds, cfg, from, h.webhookGuard.HTTPClient(30*time.Second))
	if err != nil {
		fail(c, http.StatusBadGateway, "recording_unavailable", "Could not initialize voice recording client.")
		return
	}
	data, ct, err := adapter.FetchRecording(ctx, *call.RecordingURL)
	if err != nil {
		fail(c, http.StatusBadGateway, "recording_unavailable", "Could not fetch the call recording.")
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", `inline; filename="`+safeRecordingFilename(call.ID)+`"`)
	c.Data(http.StatusOK, safeRecordingContentType(ct), data)
}

func (h *handlers) listVoiceInbound(c *gin.Context) {
	rows, next, err := h.store.ListVoiceInboundCalls(
		c.Request.Context(),
		keyOf(c).ProjectID,
		strings.TrimSpace(c.Query("sender_id")),
		strings.TrimSpace(c.Query("from_number")),
		c.Query("cursor"),
		pageLimit(c),
	)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list inbound voice calls.")
		return
	}
	data := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		data = append(data, voiceInboundJSON(r))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getVoiceInbound(c *gin.Context) {
	call, err := h.store.GetVoiceInboundCall(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound voice call with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read inbound voice call.")
		return
	}
	c.JSON(http.StatusOK, voiceInboundJSON(call))
}

func mapVoiceStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "queued":
		return "queued"
	case "scheduled":
		return "scheduled"
	case "initiated", "dialing", "call.initiated":
		return "dialing"
	case "ringing", "call.ringing":
		return "ringing"
	case "in-progress", "in_progress", "answered", "bridged", "active", "call.answered", "call.bridged":
		return "in_progress"
	case "completed", "hangup", "ended", "call.hangup", "call.completed":
		return "completed"
	case "busy", "call.busy":
		return "busy"
	case "no-answer", "no_answer", "timeout", "call.no_answer", "call.timeout":
		return "no_answer"
	case "canceled", "cancelled", "call.canceled", "call.cancelled":
		return "canceled"
	case "failed", "error", "call.failed":
		return "failed"
	case "suppressed":
		return "suppressed"
	default:
		return ""
	}
}

func parseIntPtr(raw string) *int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

func (h *handlers) lookupEnabledVoiceSender(c *gin.Context, kind string) (store.VoiceSender, voiceprovider.Credentials, bool) {
	snd, err := h.store.VoiceSenderByID(c.Request.Context(), c.Param("sender_id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && (snd.Kind != kind || !snd.Enabled)) {
		fail(c, http.StatusNotFound, "not_found", "There is no enabled "+kind+" voice sender with that id.")
		return snd, voiceprovider.Credentials{}, false
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read voice sender.")
		return snd, voiceprovider.Credentials{}, false
	}
	creds, err := h.openVoiceCreds(snd.CredentialsEncrypted)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not open voice sender credentials.")
		return snd, voiceprovider.Credentials{}, false
	}
	return snd, creds, true
}

func (h *handlers) applyVoiceWebhookEvent(c *gin.Context, snd store.VoiceSender, providerCallID, direction, from, to, rawStatus string, duration *int, recordingURL, digits string, rawPayload json.RawMessage) {
	ctx := c.Request.Context()
	status := mapVoiceStatus(rawStatus)
	if status == "" {
		h.log.WarnContext(ctx, "ignored voice callback with unknown status",
			"sender_id", snd.ID, "provider_call_id", providerCallID, "status", rawStatus)
		c.Status(http.StatusOK)
		return
	}
	var recPtr *string
	if strings.TrimSpace(recordingURL) != "" {
		r := strings.TrimSpace(recordingURL)
		recPtr = &r
	}
	dir := strings.ToLower(strings.TrimSpace(direction))
	if dir == "inbound" {
		if strings.TrimSpace(from) == "" || strings.TrimSpace(to) == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "Inbound voice callbacks need from and to numbers.")
			return
		}
		var pCallID, digPtr *string
		if providerCallID != "" {
			pCallID = &providerCallID
		}
		if digits != "" {
			digPtr = &digits
		}
		if _, err := h.store.CreateVoiceInboundCall(ctx, store.VoiceInboundCall{
			ProjectID:       snd.ProjectID,
			SenderID:        &snd.ID,
			FromNumber:      from,
			ToNumber:        to,
			ProviderCallID:  pCallID,
			Status:          status,
			DurationSeconds: duration,
			RecordingURL:    recPtr,
			Digits:          digPtr,
			RawPayload:      rawPayload,
		}); err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store inbound voice call.")
			return
		}
		c.Status(http.StatusOK)
		return
	}
	if providerCallID == "" {
		h.log.InfoContext(ctx, "ignored voice callback without call id", "sender_id", snd.ID, "direction", direction)
		c.Status(http.StatusOK)
		return
	}
	found, err := h.store.ApplyVoiceCallStatus(ctx, store.VoiceStatusUpdate{
		SenderID:        snd.ID,
		ProviderCallID:  providerCallID,
		Status:          status,
		DurationSeconds: duration,
		RecordingURL:    recPtr,
	})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not apply voice status update.")
		return
	}
	if !found {
		h.log.InfoContext(ctx, "ignored voice callback for unknown outbound call",
			"sender_id", snd.ID, "provider_call_id", providerCallID, "direction", direction)
	}
	c.Status(http.StatusOK)
}

func (h *handlers) twilioVoiceFeedback(c *gin.Context) {
	snd, creds, ok := h.lookupEnabledVoiceSender(c, "twilio")
	if !ok {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	params, _ := url.ParseQuery(string(body))
	if !voiceprovider.VerifyTwilioSignature(creds.AuthToken, requestFullURL(c), params, c.GetHeader("X-Twilio-Signature")) {
		fail(c, http.StatusUnauthorized, "invalid_signature", "Invalid Twilio voice webhook signature.")
		return
	}
	rawJSON, _ := json.Marshal(params)
	dir := strings.ToLower(params.Get("Direction"))
	if dir != "inbound" {
		dir = "outbound"
	}
	h.applyVoiceWebhookEvent(c, snd, params.Get("CallSid"), dir, params.Get("From"), params.Get("To"), params.Get("CallStatus"), parseIntPtr(params.Get("CallDuration")), params.Get("RecordingUrl"), params.Get("Digits"), rawJSON)
}

func (h *handlers) telnyxVoiceFeedback(c *gin.Context) {
	snd, creds, ok := h.lookupEnabledVoiceSender(c, "telnyx")
	if !ok {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if creds.PublicKey != "" {
		if err := smsprovider.VerifyTelnyxWebhook(creds.PublicKey, c.GetHeader("telnyx-timestamp"), c.GetHeader("telnyx-signature-ed25519"), body, 5*time.Minute); err != nil {
			fail(c, http.StatusUnauthorized, "invalid_signature", "Invalid Telnyx voice webhook signature.")
			return
		}
	} else if creds.CallbackSecret != "" {
		if !voiceprovider.VerifyHTTPSignature(creds.CallbackSecret, body, c.GetHeader("X-Herald-Signature")) {
			fail(c, http.StatusUnauthorized, "invalid_signature", "Invalid Telnyx callback signature.")
			return
		}
	} else {
		fail(c, http.StatusUnauthorized, "webhook_unconfigured", "Configure public_key or callback_secret on this Telnyx voice sender.")
		return
	}
	var env struct {
		Data struct {
			EventType string         `json:"event_type"`
			Payload   map[string]any `json:"payload"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &env)
	p := env.Data.Payload
	str := func(k string) string { v, _ := p[k].(string); return v }
	dir := strings.ToLower(str("direction"))
	if dir == "incoming" {
		dir = "inbound"
	}
	callID := str("call_control_id")
	if callID == "" {
		callID = str("call_leg_id")
	}
	var dur *int
	if f, ok := p["duration_secs"].(float64); ok && f >= 0 {
		n := int(f)
		dur = &n
	}
	h.applyVoiceWebhookEvent(c, snd, callID, dir, str("from"), str("to"), env.Data.EventType, dur, str("recording_url"), str("digits"), body)
}

func (h *handlers) plivoVoiceFeedback(c *gin.Context) {
	snd, creds, ok := h.lookupEnabledVoiceSender(c, "plivo")
	if !ok {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	params, _ := url.ParseQuery(string(body))
	if !smsprovider.VerifyPlivoV3Signature(creds.AuthToken, c.Request.Method, requestFullURL(c), c.GetHeader("X-Plivo-Signature-V3-Nonce"), params, c.GetHeader("X-Plivo-Signature-V3")) {
		fail(c, http.StatusUnauthorized, "invalid_signature", "Invalid Plivo voice webhook signature.")
		return
	}
	rawJSON, _ := json.Marshal(params)
	dir := strings.ToLower(params.Get("Direction"))
	h.applyVoiceWebhookEvent(c, snd, params.Get("CallUUID"), dir, params.Get("From"), params.Get("To"), params.Get("CallStatus"), parseIntPtr(params.Get("Duration")), params.Get("RecordUrl"), params.Get("Digits"), rawJSON)
}

func (h *handlers) httpVoiceFeedback(c *gin.Context) {
	snd, creds, ok := h.lookupEnabledVoiceSender(c, "http")
	if !ok {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if strings.TrimSpace(creds.CallbackSecret) == "" {
		fail(c, http.StatusUnauthorized, "webhook_unconfigured", "Configure callback_secret on this HTTP voice sender.")
		return
	}
	if !voiceprovider.VerifyHTTPSignature(creds.CallbackSecret, body, c.GetHeader("X-Herald-Signature")) {
		fail(c, http.StatusUnauthorized, "invalid_signature", "Invalid HTTP voice webhook signature.")
		return
	}
	var payload struct {
		ProviderCallID  string `json:"provider_call_id"`
		CallID          string `json:"call_id"`
		Direction       string `json:"direction"`
		From            string `json:"from"`
		To              string `json:"to"`
		Status          string `json:"status"`
		DurationSeconds *int   `json:"duration_seconds"`
		RecordingURL    string `json:"recording_url"`
		Digits          string `json:"digits"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "Invalid HTTP voice webhook JSON.")
		return
	}
	id := payload.ProviderCallID
	if id == "" {
		id = payload.CallID
	}
	h.applyVoiceWebhookEvent(c, snd, id, strings.ToLower(payload.Direction), payload.From, payload.To, payload.Status, payload.DurationSeconds, payload.RecordingURL, payload.Digits, body)
}

func (h *handlers) registerVoiceRoutes(v1 *gin.RouterGroup, cb *gin.RouterGroup) {
	v1.GET("/voice/senders", need(apikey.VoiceRead), h.listVoiceSenders)
	v1.POST("/voice/senders", need(apikey.VoiceAdmin), h.createVoiceSender)
	v1.GET("/voice/senders/:id", need(apikey.VoiceRead), h.getVoiceSender)
	v1.PATCH("/voice/senders/:id", need(apikey.VoiceAdmin), h.updateVoiceSender)
	v1.DELETE("/voice/senders/:id", need(apikey.VoiceAdmin), h.deleteVoiceSender)

	v1.POST("/voice/calls", need(apikey.VoiceSend), h.createVoiceCall)
	v1.GET("/voice/calls", need(apikey.VoiceRead), h.listVoiceCalls)
	v1.GET("/voice/calls/:id", need(apikey.VoiceRead), h.getVoiceCall)
	v1.POST("/voice/calls/:id/cancel", need(apikey.VoiceSend), h.cancelVoiceCall)
	v1.GET("/voice/calls/:id/recording", need(apikey.VoiceRead), h.getVoiceCallRecording)

	v1.GET("/voice/inbound", need(apikey.VoiceRead), h.listVoiceInbound)
	v1.GET("/voice/inbound/:id", need(apikey.VoiceRead), h.getVoiceInbound)

	cb.POST("/feedback/voice/twilio/:sender_id", h.twilioVoiceFeedback)
	cb.POST("/feedback/voice/telnyx/:sender_id", h.telnyxVoiceFeedback)
	cb.POST("/feedback/voice/plivo/:sender_id", h.plivoVoiceFeedback)
	cb.POST("/feedback/voice/http/:sender_id", h.httpVoiceFeedback)
}
