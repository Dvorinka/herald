package smsprovider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// PlivoConfig configures the Plivo SMS adapter
// (POST /v1/Account/{auth_id}/Message/).
type PlivoConfig struct {
	AuthID     string
	AuthToken  string
	BaseURL    string // default https://api.plivo.com
	HTTPClient *http.Client
	From       string
}

type Plivo struct {
	cfg    PlivoConfig
	client *http.Client
}

const defaultPlivoBaseURL = "https://api.plivo.com"

func NewPlivo(cfg PlivoConfig) (*Plivo, error) {
	if strings.TrimSpace(cfg.AuthID) == "" || strings.TrimSpace(cfg.AuthToken) == "" {
		return nil, fmt.Errorf("plivo needs auth_id and auth_token")
	}
	if strings.TrimSpace(cfg.From) == "" {
		return nil, fmt.Errorf("plivo needs a from number")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultPlivoBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Plivo{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (p *Plivo) Name() string { return "plivo" }

type plivoSendRequest struct {
	Src       string   `json:"src"`
	Dst       string   `json:"dst"`
	Text      string   `json:"text"`
	Type      string   `json:"type,omitempty"` // "mms" when media present
	MediaURLs []string `json:"media_urls,omitempty"`
}

type plivoSendResponse struct {
	MessageUUID []string `json:"message_uuid"`
	Message     string   `json:"message"`
}

func (p *Plivo) Send(ctx context.Context, msg Message) (string, error) {
	from := msg.From
	if from == "" {
		from = p.cfg.From
	}
	reqBody := plivoSendRequest{Src: from, Dst: msg.To, Text: msg.Body}
	if len(msg.MediaURLs) > 0 {
		reqBody.Type = "mms"
		reqBody.MediaURLs = msg.MediaURLs
	}
	raw, _ := json.Marshal(reqBody)
	u := p.cfg.BaseURL + "/v1/Account/" + p.cfg.AuthID + "/Message/"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("plivo build request: %w", err), "")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(p.cfg.AuthID, p.cfg.AuthToken)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("plivo send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("plivo HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return "", Transient(err)
		}
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return "", Permanent(err, "")
		}
		return "", Permanent(err, msg.To)
	}
	var out plivoSendResponse
	_ = json.Unmarshal(body, &out)
	if len(out.MessageUUID) == 0 || out.MessageUUID[0] == "" {
		return "", Transient(fmt.Errorf("plivo response carries no message_uuid"))
	}
	return out.MessageUUID[0], nil
}

// TestConnection probes GET /v1/Account/{auth_id}/; no message sent.
func (p *Plivo) TestConnection(ctx context.Context) error {
	u := p.cfg.BaseURL + "/v1/Account/" + p.cfg.AuthID + "/"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Permanent(fmt.Errorf("plivo build request: %w", err), "")
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(p.cfg.AuthID, p.cfg.AuthToken)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("plivo connect: %w", err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		return Transient(fmt.Errorf("plivo probe: HTTP %d", resp.StatusCode))
	default:
		return Permanent(fmt.Errorf("plivo probe: HTTP %d", resp.StatusCode), "")
	}
}

// VerifyPlivoV3Signature verifies a Plivo v3 webhook signature:
// base64(HMAC-SHA256(authToken, method + fullURL + nonce + body)),
// compared in constant time.
func VerifyPlivoV3Signature(authToken, method, fullURL, nonce string, body []byte, sigHeader string) bool {
	if authToken == "" || sigHeader == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(authToken))
	mac.Write([]byte(method + fullURL + nonce))
	mac.Write(body)
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(sigHeader)))
}
