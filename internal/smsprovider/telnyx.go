package smsprovider

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// TelnyxConfig configures the Telnyx SMS adapter (POST /v2/messages).
type TelnyxConfig struct {
	APIKey     string
	BaseURL    string // default https://api.telnyx.com
	HTTPClient *http.Client
	From       string
}

type Telnyx struct {
	cfg    TelnyxConfig
	client *http.Client
}

const defaultTelnyxBaseURL = "https://api.telnyx.com"

func NewTelnyx(cfg TelnyxConfig) (*Telnyx, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("telnyx needs an API key")
	}
	if strings.TrimSpace(cfg.From) == "" {
		return nil, fmt.Errorf("telnyx needs a from number")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultTelnyxBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Telnyx{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (p *Telnyx) Name() string { return "telnyx" }

type telnyxSendRequest struct {
	From      string   `json:"from"`
	To        string   `json:"to"`
	Text      string   `json:"text"`
	MediaURLs []string `json:"media_urls,omitempty"`
}

type telnyxSendResponse struct {
	Data struct {
		ID string `json:"id"`
	} `json:"data"`
}

func (p *Telnyx) Send(ctx context.Context, msg Message) (string, error) {
	from := msg.From
	if from == "" {
		from = p.cfg.From
	}
	raw, _ := json.Marshal(telnyxSendRequest{From: from, To: msg.To, Text: msg.Body, MediaURLs: msg.MediaURLs})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/v2/messages", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("telnyx build request: %w", err), "")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("telnyx send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("telnyx HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return "", Transient(err)
		}
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return "", Permanent(err, "")
		}
		return "", Permanent(err, msg.To)
	}
	var out telnyxSendResponse
	_ = json.Unmarshal(body, &out)
	if out.Data.ID == "" {
		return "", Transient(fmt.Errorf("telnyx response carries no data.id"))
	}
	return out.Data.ID, nil
}

// TestConnection probes GET /v2/balance; no message is sent.
func (p *Telnyx) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.BaseURL+"/v2/balance", nil)
	if err != nil {
		return Permanent(fmt.Errorf("telnyx build request: %w", err), "")
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("telnyx connect: %w", err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		return Transient(fmt.Errorf("telnyx probe: HTTP %d", resp.StatusCode))
	default:
		return Permanent(fmt.Errorf("telnyx probe: HTTP %d", resp.StatusCode), "")
	}
}

// VerifyTelnyxWebhook verifies a Telnyx webhook signature: Ed25519 over
// "<timestamp>|<body>" and the timestamp within tolerance of now.
func VerifyTelnyxWebhook(publicKeyBase64, timestamp, signatureBase64 string, body []byte, tolerance time.Duration) error {
	pub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKeyBase64))
	if err != nil {
		// Telnyx keys are base64; accept raw-url form too.
		pub, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(publicKeyBase64))
		if err != nil {
			return fmt.Errorf("telnyx webhook public key: %w", err)
		}
	}
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("telnyx webhook public key must be %d bytes", ed25519.PublicKeySize)
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return fmt.Errorf("telnyx webhook timestamp: %w", err)
	}
	if tolerance > 0 {
		now := time.Now().Unix()
		diff := now - ts
		if diff < 0 {
			diff = -diff
		}
		if time.Duration(diff)*time.Second > tolerance {
			return fmt.Errorf("telnyx webhook timestamp outside tolerance")
		}
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signatureBase64))
	if err != nil {
		sig, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(signatureBase64))
		if err != nil {
			return fmt.Errorf("telnyx webhook signature: %w", err)
		}
	}
	msg := append([]byte(timestamp+"|"), body...)
	if !ed25519.Verify(ed25519.PublicKey(pub), msg, sig) {
		return fmt.Errorf("telnyx webhook signature mismatch")
	}
	return nil
}
