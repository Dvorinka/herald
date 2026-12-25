package voiceprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const defaultTelnyxBaseURL = "https://api.telnyx.com"

type TelnyxConfig struct {
	APIKey       string
	ConnectionID string
	BaseURL      string
	From         string
	HTTPClient   *http.Client
}

type Telnyx struct {
	cfg    TelnyxConfig
	client *http.Client
}

func NewTelnyx(cfg TelnyxConfig) (*Telnyx, error) {
	if strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.ConnectionID) == "" {
		return nil, fmt.Errorf("telnyx voice needs api_key and connection_id")
	}
	if strings.TrimSpace(cfg.From) == "" {
		return nil, fmt.Errorf("telnyx voice needs a from number")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultTelnyxBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Telnyx{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (p *Telnyx) Name() string { return "telnyx" }

func (p *Telnyx) Dial(ctx context.Context, req DialRequest) (DialResult, error) {
	from := req.From
	if from == "" {
		from = p.cfg.From
	}
	payload := map[string]any{
		"connection_id": p.cfg.ConnectionID,
		"to":            req.To,
		"from":          from,
	}
	if req.StatusCallbackURL != "" {
		payload["webhook_url"] = req.StatusCallbackURL
	}
	if req.AudioURL != "" {
		payload["audio_url"] = req.AudioURL
	}
	if req.TTSText != "" {
		payload["client_state"] = req.ID
		payload["tts_text"] = req.TTSText
		if req.TTSVoice != "" {
			payload["tts_voice"] = req.TTSVoice
		}
		if req.TTSLanguage != "" {
			payload["tts_language"] = req.TTSLanguage
		}
	}
	if req.Record {
		payload["record"] = "record-from-answer"
	}
	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/v2/calls", bytes.NewReader(raw))
	if err != nil {
		return DialResult{}, Permanent(fmt.Errorf("telnyx build request: %w", err))
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return DialResult{}, Transient(fmt.Errorf("telnyx dial: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("telnyx HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return DialResult{}, Transient(err)
		}
		return DialResult{}, Permanent(err)
	}
	var out struct {
		Data struct {
			CallControlID string `json:"call_control_id"`
			CallLegID     string `json:"call_leg_id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &out)
	id := out.Data.CallControlID
	if id == "" {
		id = out.Data.CallLegID
	}
	if id == "" {
		return DialResult{}, Transient(fmt.Errorf("telnyx response carries no call_control_id"))
	}
	return DialResult{ProviderCallID: id, Status: "dialing"}, nil
}

func (p *Telnyx) FetchRecording(ctx context.Context, recordingURL string) ([]byte, string, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, recordingURL, nil)
	if err != nil {
		return nil, "", err
	}
	if providerHostAllowed(recordingURL, p.cfg.BaseURL, "telnyx.com") {
		httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, "", err
	}
	return readRecordingBody(resp)
}
