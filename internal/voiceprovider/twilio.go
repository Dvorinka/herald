package voiceprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const defaultTwilioBaseURL = "https://api.twilio.com"

type TwilioConfig struct {
	AccountSID string
	AuthToken  string
	BaseURL    string
	From       string
	HTTPClient *http.Client
}

type Twilio struct {
	cfg    TwilioConfig
	client *http.Client
}

func NewTwilio(cfg TwilioConfig) (*Twilio, error) {
	if strings.TrimSpace(cfg.AccountSID) == "" || strings.TrimSpace(cfg.AuthToken) == "" {
		return nil, fmt.Errorf("twilio voice needs account_sid and auth_token")
	}
	if strings.TrimSpace(cfg.From) == "" {
		return nil, fmt.Errorf("twilio voice needs a from number")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultTwilioBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Twilio{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (p *Twilio) Name() string { return "twilio" }

// BuildTwiml generates escaped inline TwiML for TTS or audio playback.
func BuildTwiml(req DialRequest) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Response>`)
	if req.AudioURL != "" {
		b.WriteString("<Play>")
		b.WriteString(html.EscapeString(req.AudioURL))
		b.WriteString("</Play>")
	} else {
		b.WriteString("<Say")
		if req.TTSVoice != "" {
			b.WriteString(` voice="`)
			b.WriteString(html.EscapeString(req.TTSVoice))
			b.WriteString(`"`)
		}
		if req.TTSLanguage != "" {
			b.WriteString(` language="`)
			b.WriteString(html.EscapeString(req.TTSLanguage))
			b.WriteString(`"`)
		}
		b.WriteString(">")
		b.WriteString(html.EscapeString(req.TTSText))
		b.WriteString("</Say>")
	}
	b.WriteString("</Response>")
	return b.String()
}

func (p *Twilio) Dial(ctx context.Context, req DialRequest) (DialResult, error) {
	from := req.From
	if from == "" {
		from = p.cfg.From
	}
	form := url.Values{}
	form.Set("To", req.To)
	form.Set("From", from)
	form.Set("Twiml", BuildTwiml(req))
	if req.Record {
		form.Set("Record", "true")
	}
	if req.StatusCallbackURL != "" {
		form.Set("StatusCallback", req.StatusCallbackURL)
		form.Set("StatusCallbackMethod", "POST")
		form.Add("StatusCallbackEvent", "initiated")
		form.Add("StatusCallbackEvent", "ringing")
		form.Add("StatusCallbackEvent", "answered")
		form.Add("StatusCallbackEvent", "completed")
	}
	endpoint := p.cfg.BaseURL + "/2010-04-01/Accounts/" + url.PathEscape(p.cfg.AccountSID) + "/Calls.json"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return DialResult{}, Permanent(fmt.Errorf("twilio build request: %w", err))
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(p.cfg.AccountSID, p.cfg.AuthToken)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return DialResult{}, Transient(fmt.Errorf("twilio dial: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("twilio HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return DialResult{}, Transient(err)
		}
		return DialResult{}, Permanent(err)
	}
	var out struct {
		SID    string `json:"sid"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.SID == "" {
		return DialResult{}, Transient(fmt.Errorf("twilio response carries no call sid"))
	}
	status := strings.ToLower(strings.TrimSpace(out.Status))
	if status == "" {
		status = "dialing"
	}
	return DialResult{ProviderCallID: out.SID, Status: status}, nil
}

func (p *Twilio) FetchRecording(ctx context.Context, recordingURL string) ([]byte, string, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, recordingURL, nil)
	if err != nil {
		return nil, "", err
	}
	if providerHostAllowed(recordingURL, p.cfg.BaseURL, "twilio.com", "twiliocdn.com") {
		httpReq.SetBasicAuth(p.cfg.AccountSID, p.cfg.AuthToken)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, "", err
	}
	return readRecordingBody(resp)
}
