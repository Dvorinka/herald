package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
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
	case "queued", "scheduled", "dialing", "ringing", "in_progress", "completed", "busy", "no_answer", "failed", "suppressed", "canceled":
		return true
	}
	return false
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
	return secret.Seal(h.secretKey, data)
}

func (h *handlers) openVoiceCreds(blob []byte) (voiceprovider.Credentials, error) {
	var creds voiceprovider.Credentials
	if len(blob) == 0 {
		return creds, nil
	}
	plain, err := secret.Open(h.secretKey, blob)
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
	Kind        string                     `json:"kind"`
	Name        string                     `json:"name"`
	Enabled     *bool                      `json:"enabled"`
	FromNumber  string                     `json:"from_number"`
	Credentials *voiceprovider.Credentials `json:"credentials"`
	Config      *voiceprovider.Config      `json:"config"`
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
	var cfgRaw json.RawMessage = json.RawMessage("{}")
	if req.Config != nil {
		if req.Config.Endpoint != "" {
			if err := h.webhookGuard.ValidateURL(c.Request.Context(), req.Config.Endpoint); err != nil {
				fail(c, http.StatusBadRequest, "invalid_url", "Voice HTTP endpoint rejected by egress policy: "+err.Error())
				return
			}
		}
		if b, err := json.Marshal(req.Config); err == nil {
			cfgRaw = b
		}
	}
	sealed, err := h.sealVoiceCreds(req.Credentials)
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
		sealed, err := h.sealVoiceCreds(req.Credentials)
		if err != nil {
			fail(c, http.StatusInternalServerError, "internal_error", "Could not seal voice sender credentials.")
			return
		}
		in.CredentialsEncrypted = sealed
	}
	if req.Config != nil {
		if req.Config.Endpoint != "" {
			if err := h.webhookGuard.ValidateURL(c.Request.Context(), req.Config.Endpoint); err != nil {
				fail(c, http.StatusBadRequest, "invalid_url", "Voice HTTP endpoint rejected by egress policy: "+err.Error())
				return
			}
		}
		if b, err := json.Marshal(req.Config); err == nil {
			in.ConfigJSON = b
		}
	}
	snd, err := h.store.UpdateVoiceSender(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), in, actorOf(c))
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
	audioURL := strings.TrimSpace(req.AudioURL)
	if ttsText == "" && audioURL == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "Provide either tts_text or audio_url.")
		return
	}
	if audioURL != "" {
		if err := h.webhookGuard.ValidateURL(c.Request.Context(), audioURL); err != nil {
			fail(c, http.StatusBadRequest, "invalid_url", "audio_url rejected by egress policy: "+err.Error())
			return
		}
	}
	if len(ttsText) > 4000 {
		fail(c, http.StatusBadRequest, "invalid_request", "tts_text must be at most 4000 characters.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID

	var snd store.VoiceSender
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
	} else {
		snd, err = h.store.FirstEnabledVoiceSender(ctx, projectID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "no_voice_sender", "This project has no enabled voice sender; create one at POST /v1/voice/senders first.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not assign a voice sender.")
			return
		}
	}
	from := snd.FromNumber
	if strings.TrimSpace(req.From) != "" {
		n, ok := normalizeE164(req.From)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "from must be a valid E.164 number.")
			return
		}
		from = n
	}

	hits, err := h.store.SuppressedAddresses(ctx, projectID, []string{to})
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
	var ttsPtr, voicePtr, langPtr, audioPtr *string
	if ttsText != "" {
		ttsPtr = &ttsText
	}
	if v := strings.TrimSpace(req.TTSVoice); v != "" {
		voicePtr = &v
	}
	if l := strings.TrimSpace(req.TTSLanguage); l != "" {
		langPtr = &l
	}
	if audioURL != "" {
		audioPtr = &audioURL
	}
	call, replayed, err := h.store.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
		ProjectID:      projectID,
		SenderID:       &snd.ID,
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
		Metadata:       req.Metadata,
		Actor:          actorOf(c),
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different call payload.")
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
	f := store.VoiceCallFilter{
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
	call, err := h.store.GetVoiceCall(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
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
	call, err := h.store.CancelVoiceCall(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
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

func (h *handlers) getVoiceCallRecording(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	call, err := h.store.GetVoiceCall(ctx, projectID, c.Param("id"))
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
	c.Data(http.StatusOK, ct, data)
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
	case "initiated", "dialing", "call.initiated":
		return "dialing"
	case "ringing", "call.ringing":
		return "ringing"
	case "in-progress", "in_progress", "answered", "call.answered":
		return "in_progress"
	case "completed", "hangup", "call.hangup":
		return "completed"
	case "busy":
		return "busy"
	case "no-answer", "no_answer", "timeout":
		return "no_answer"
	case "canceled", "cancelled":
		return "canceled"
	case "failed":
		return "failed"
	default:
		return "completed"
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
	var recPtr *string
	if strings.TrimSpace(recordingURL) != "" {
		r := strings.TrimSpace(recordingURL)
		recPtr = &r
	}
	if direction != "inbound" && providerCallID != "" {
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
		if found {
			c.Status(http.StatusOK)
			return
		}
	}
	if direction == "inbound" || from != "" {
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
	if creds.CallbackSecret != "" {
		if !voiceprovider.VerifyHTTPSignature(creds.CallbackSecret, body, c.GetHeader("X-Herald-Signature")) {
			fail(c, http.StatusUnauthorized, "invalid_signature", "Invalid HTTP voice webhook signature.")
			return
		}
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
