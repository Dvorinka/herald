package voiceprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const defaultPlivoBaseURL = "https://api.plivo.com"

type PlivoConfig struct {
	AuthID     string
	AuthToken  string
	BaseURL    string
	AnswerURL  string
	From       string
	HTTPClient *http.Client
}

type Plivo struct {
	cfg    PlivoConfig
	client *http.Client
}

func NewPlivo(cfg PlivoConfig) (*Plivo, error) {
	if strings.TrimSpace(cfg.AuthID) == "" || strings.TrimSpace(cfg.AuthToken) == "" {
		return nil, fmt.Errorf("plivo voice needs auth_id and auth_token")
	}
	if strings.TrimSpace(cfg.From) == "" {
		return nil, fmt.Errorf("plivo voice needs a from number")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultPlivoBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Plivo{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (p *Plivo) Name() string { return "plivo" }

func (p *Plivo) Dial(ctx context.Context, req DialRequest) (DialResult, error) {
	from := req.From
	if from == "" {
		from = p.cfg.From
	}
	answerURL := p.cfg.AnswerURL
	if answerURL == "" {
		answerURL = req.StatusCallbackURL
	}
	payload := map[string]any{
		"from":       from,
		"to":         req.To,
		"answer_url": answerURL,
	}
	if req.StatusCallbackURL != "" {
		payload["hangup_url"] = req.StatusCallbackURL
		payload["ring_url"] = req.StatusCallbackURL
	}
	if req.AudioURL != "" {
		payload["audio_url"] = req.AudioURL
	}
	if req.TTSText != "" {
		payload["tts_text"] = req.TTSText
	}
	if req.Record {
		payload["record"] = true
	}
	raw, _ := json.Marshal(payload)
	endpoint := p.cfg.BaseURL + "/v1/Account/" + url.PathEscape(p.cfg.AuthID) + "/Call/"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return DialResult{}, Permanent(fmt.Errorf("plivo build request: %w", err))
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(p.cfg.AuthID, p.cfg.AuthToken)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return DialResult{}, Transient(fmt.Errorf("plivo dial: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("plivo HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return DialResult{}, Transient(err)
		}
		return DialResult{}, Permanent(err)
	}
	var out struct {
		RequestUUID string `json:"request_uuid"`
	}
	_ = json.Unmarshal(body, &out)
	if out.RequestUUID == "" {
		return DialResult{}, Transient(fmt.Errorf("plivo response carries no request_uuid"))
	}
	return DialResult{ProviderCallID: out.RequestUUID, Status: "dialing"}, nil
}

func (p *Plivo) FetchRecording(ctx context.Context, recordingURL string) ([]byte, string, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, recordingURL, nil)
	if err != nil {
		return nil, "", err
	}
	if providerHostAllowed(recordingURL, p.cfg.BaseURL, "plivo.com") {
		httpReq.SetBasicAuth(p.cfg.AuthID, p.cfg.AuthToken)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, "", err
	}
	return readRecordingBody(resp)
}
