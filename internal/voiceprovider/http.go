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

type HTTPConfig struct {
	Endpoint   string
	AuthStyle  string // "bearer" | "basic" | "none"
	APIKey     string
	Username   string
	Password   string
	From       string
	HTTPClient *http.Client
}

type HTTP struct {
	cfg    HTTPConfig
	client *http.Client
}

func NewHTTP(cfg HTTPConfig) (*HTTP, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, fmt.Errorf("http voice gateway needs endpoint")
	}
	cfg.AuthStyle = strings.ToLower(strings.TrimSpace(cfg.AuthStyle))
	if cfg.AuthStyle == "" {
		if cfg.APIKey != "" {
			cfg.AuthStyle = "bearer"
		} else if cfg.Username != "" {
			cfg.AuthStyle = "basic"
		} else {
			cfg.AuthStyle = "none"
		}
	}
	return &HTTP{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (p *HTTP) Name() string { return "http" }

func (p *HTTP) applyAuth(req *http.Request) {
	switch p.cfg.AuthStyle {
	case "bearer":
		if p.cfg.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
		}
	case "basic":
		if p.cfg.Username != "" || p.cfg.Password != "" {
			req.SetBasicAuth(p.cfg.Username, p.cfg.Password)
		}
	}
}

func (p *HTTP) Dial(ctx context.Context, req DialRequest) (DialResult, error) {
	from := req.From
	if from == "" {
		from = p.cfg.From
	}
	payload := map[string]any{
		"id":                  req.ID,
		"from":                from,
		"to":                  req.To,
		"tts_text":            req.TTSText,
		"tts_voice":           req.TTSVoice,
		"tts_language":        req.TTSLanguage,
		"audio_url":           req.AudioURL,
		"record":              req.Record,
		"status_callback_url": req.StatusCallbackURL,
	}
	raw, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.Endpoint, bytes.NewReader(raw))
	if err != nil {
		return DialResult{}, Permanent(fmt.Errorf("http voice build request: %w", err))
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	p.applyAuth(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return DialResult{}, Transient(fmt.Errorf("http voice dial: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("http voice HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return DialResult{}, Transient(err)
		}
		return DialResult{}, Permanent(err)
	}
	var out struct {
		ID             string `json:"id"`
		ProviderCallID string `json:"provider_call_id"`
		Status         string `json:"status"`
	}
	_ = json.Unmarshal(body, &out)
	id := out.ProviderCallID
	if id == "" {
		id = out.ID
	}
	if id == "" {
		id = req.ID
	}
	status := strings.ToLower(strings.TrimSpace(out.Status))
	if status == "" {
		status = "dialing"
	}
	return DialResult{ProviderCallID: id, Status: status}, nil
}

func (p *HTTP) FetchRecording(ctx context.Context, recordingURL string) ([]byte, string, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, recordingURL, nil)
	if err != nil {
		return nil, "", err
	}
	// Gateway credentials only go back to the configured endpoint origin;
	// an external recording host receives an unauthenticated request.
	if sameOrigin(recordingURL, p.cfg.Endpoint) {
		p.applyAuth(httpReq)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, "", err
	}
	return readRecordingBody(resp)
}
