package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

func voiceToolDefs() []toolDef {
	return []toolDef{
		{
			name:        "list_voice_senders",
			description: "List configured voice senders; credentials are never returned (GET /v1/voice/senders).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/voice/senders"),
		},
		{
			name:        "create_voice_call",
			description: "Queue a programmable outbound voice call with TTS text or a netguard-validated audio URL (POST /v1/voice/calls). Test-mode keys record a sandbox call without dialing.",
			schema: objectSchema(map[string]any{
				"to":              stringProp("Recipient E.164 phone number."),
				"from":            stringProp("Optional caller ID override (E.164)."),
				"sender_id":       stringProp("Optional voice sender id; defaults to the oldest enabled sender (not required in test mode)."),
				"tts_text":        stringProp("Text to speak (max 4000 characters)."),
				"tts_voice":       stringProp("Optional TTS voice name."),
				"tts_language":    stringProp("Optional TTS language code."),
				"audio_url":       stringProp("Optional http(s) audio URL played instead of TTS."),
				"record":          map[string]any{"type": "boolean", "description": "Record the call when supported."},
				"scheduled_at":    stringProp("Optional future RFC3339 time to place the call."),
				"metadata":        map[string]any{"type": "object", "description": "Free-form JSON metadata stored with the call."},
				"idempotency_key": stringProp("Idempotency-Key header value. Same key with the same effective payload replays; a changed payload conflicts."),
			}, []string{"to"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a createVoiceCallArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("create_voice_call: %v", err)
				}
				if strings.TrimSpace(a.To) == "" {
					return nil, invalidParams("create_voice_call needs a non-empty to")
				}
				if strings.TrimSpace(a.TTSText) == "" && strings.TrimSpace(a.AudioURL) == "" {
					return nil, invalidParams("create_voice_call needs tts_text or audio_url")
				}
				payload := map[string]any{"to": a.To}
				if a.From != "" {
					payload["from"] = a.From
				}
				if a.SenderID != "" {
					payload["sender_id"] = a.SenderID
				}
				if a.TTSText != "" {
					payload["tts_text"] = a.TTSText
				}
				if a.TTSVoice != "" {
					payload["tts_voice"] = a.TTSVoice
				}
				if a.TTSLanguage != "" {
					payload["tts_language"] = a.TTSLanguage
				}
				if a.AudioURL != "" {
					payload["audio_url"] = a.AudioURL
				}
				if a.Record != nil {
					payload["record"] = *a.Record
				}
				if a.ScheduledAt != "" {
					payload["scheduled_at"] = a.ScheduledAt
				}
				if len(a.Metadata) > 0 {
					payload["metadata"] = a.Metadata
				}
				body, _ := json.Marshal(payload)
				var extra map[string]string
				if a.IdempotencyKey != "" {
					extra = map[string]string{"Idempotency-Key": a.IdempotencyKey}
				}
				return s.callAPI(ctx, http.MethodPost, "/v1/voice/calls", nil, body, extra), nil
			},
		},
		{
			name:        "list_voice_calls",
			description: "List outbound voice calls in the caller key's mode (GET /v1/voice/calls).",
			schema: objectSchema(map[string]any{
				"status":    enumProp([]string{"queued", "scheduled", "dialing", "ringing", "in_progress", "completed", "busy", "no_answer", "failed", "suppressed", "canceled", "test"}, "Filter by call status."),
				"sender_id": stringProp("Filter by voice sender id."),
				"to":        stringProp("Filter by recipient E.164 number."),
				"limit":     limitProp(),
				"cursor":    cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a listVoiceCallsArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("list_voice_calls: %v", err)
				}
				if err := checkLimit("list_voice_calls", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "status", a.Status)
				setStr(q, "sender_id", a.SenderID)
				setStr(q, "to", a.To)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/voice/calls", q, nil, nil), nil
			},
		},
		{
			name:        "get_voice_call",
			description: "Get one outbound voice call with status, timing, recording and metadata (GET /v1/voice/calls/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("The voice call id (vc_...).")}, []string{"id"}),
			readOnly:    true,
			call:        idOnly("get_voice_call", http.MethodGet, "/v1/voice/calls/", ""),
		},
		{
			name:        "cancel_voice_call",
			description: "Cancel a queued or scheduled voice call (POST /v1/voice/calls/{id}/cancel). Returns 409 once dialing has started.",
			schema:      objectSchema(map[string]any{"id": stringProp("The voice call id (vc_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("cancel_voice_call", http.MethodPost, "/v1/voice/calls/", "/cancel"),
		},
		{
			name:        "list_voice_inbound",
			description: "List inbound voice calls received by webhooks (GET /v1/voice/inbound).",
			schema: objectSchema(map[string]any{
				"sender_id":   stringProp("Filter by voice sender id."),
				"from_number": stringProp("Filter by caller E.164 number."),
				"limit":       limitProp(),
				"cursor":      cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a listVoiceInboundArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("list_voice_inbound: %v", err)
				}
				if err := checkLimit("list_voice_inbound", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "sender_id", a.SenderID)
				setStr(q, "from_number", a.FromNumber)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/voice/inbound", q, nil, nil), nil
			},
		},
	}
}

type createVoiceCallArgs struct {
	To             string         `json:"to"`
	From           string         `json:"from"`
	SenderID       string         `json:"sender_id"`
	TTSText        string         `json:"tts_text"`
	TTSVoice       string         `json:"tts_voice"`
	TTSLanguage    string         `json:"tts_language"`
	AudioURL       string         `json:"audio_url"`
	Record         *bool          `json:"record"`
	ScheduledAt    string         `json:"scheduled_at"`
	Metadata       map[string]any `json:"metadata"`
	IdempotencyKey string         `json:"idempotency_key"`
}

type listVoiceCallsArgs struct {
	Status   string `json:"status"`
	SenderID string `json:"sender_id"`
	To       string `json:"to"`
	Limit    *int   `json:"limit"`
	Cursor   string `json:"cursor"`
}

type listVoiceInboundArgs struct {
	SenderID   string `json:"sender_id"`
	FromNumber string `json:"from_number"`
	Limit      *int   `json:"limit"`
	Cursor     string `json:"cursor"`
}
