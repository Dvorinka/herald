package smsprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// --- Vonage (Nexmo) ---
//
// Sends through POST {base}/sms/json with Basic Auth (api_key : api_secret)
// and a JSON body {from, to, text, type:"text"}. Vonage answers 200 with a
// per-message status string even for rejections, so the body's status code
// classifies the outcome whenever it is present; the HTTP status only
// classifies bodiless failures (auth pages, 5xx, ...).
//
// Status codes below are Vonage's documented SMS API codes (API reference,
// "error codes"): 0 success, 1 throttled, 2 missing parameters, 3 invalid
// parameters, 4 invalid credentials, 5 internal error, 6 invalid message
// (e.g. an unrecognized number prefix), 7 number barred, 8 partner account
// barred, 9 partner quota violation (insufficient credit — top up and
// retry), 10 too many existing binds (back off and retry), 11 account not
// enabled for HTTP, 12 message too long, 14 invalid signature, 15 invalid
// sender address, 17 message blocked by provider, 22 invalid network code,
// 23 invalid callback URL, 29 non-whitelisted destination (demo mode), 32
// signature and api_secret disallowed, 33 number de-activated.

const defaultVonageBaseURL = "https://rest.nexmo.com"

type VonageConfig struct {
	APIKey     string
	APISecret  string
	BaseURL    string // override for tests; default https://rest.nexmo.com
	HTTPClient *http.Client
	From       string
}

type Vonage struct {
	cfg    VonageConfig
	client *http.Client
}

func NewVonage(cfg VonageConfig) (*Vonage, error) {
	if strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.APISecret) == "" {
		return nil, fmt.Errorf("vonage needs api_key and api_secret")
	}
	if strings.TrimSpace(cfg.From) == "" {
		return nil, fmt.Errorf("vonage needs a from number")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultVonageBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Vonage{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (v *Vonage) Name() string { return "vonage" }

type vonageSendRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
	Text string `json:"text"`
	Type string `json:"type"` // always "text" (v1)
}

type vonageSendResponse struct {
	Messages []vonageMessage `json:"messages"`
}

type vonageMessage struct {
	Status    string `json:"status"`
	MessageID string `json:"message-id"`
	To        string `json:"to"`
	ErrorText string `json:"error-text"`
}

// vonageTransientCodes are worth retrying: throttling ("1"), platform
// internal errors ("5"), quota/credit ("9" — top up and retry) and too
// many binds ("10" — back off and retry).
var vonageTransientCodes = map[string]bool{
	"1":  true,
	"5":  true,
	"9":  true,
	"10": true,
}

// vonageRecipientCodes are permanent rejections about the destination
// number itself; the worker auto-suppresses it. Kept conservative:
// "6" (invalid message, e.g. an unrecognized number prefix — that number
// can never be reached), "7" (number barred) and "33" (number
// de-activated). Sender-side codes ("15" invalid sender address) and
// request-shape codes ("2"/"3") are permanent without suppressing: the
// number is innocent and a fixed sender/request must still reach it.
var vonageRecipientCodes = map[string]bool{
	"6":  true,
	"7":  true,
	"33": true,
}

func (v *Vonage) Send(ctx context.Context, msg Message) (string, error) {
	from := msg.From
	if from == "" {
		from = v.cfg.From
	}
	raw, _ := json.Marshal(vonageSendRequest{From: from, To: msg.To, Text: msg.Body, Type: "text"})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, v.cfg.BaseURL+"/sms/json", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("vonage build request: %w", err), "")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(v.cfg.APIKey, v.cfg.APISecret)
	resp, err := v.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("vonage send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out vonageSendResponse
	_ = json.Unmarshal(body, &out)
	if len(out.Messages) > 0 {
		m := out.Messages[0]
		if m.Status == "0" {
			if m.MessageID == "" {
				return "", Transient(fmt.Errorf("vonage success response carries no message-id"))
			}
			return m.MessageID, nil
		}
		detail := m.ErrorText
		if detail == "" {
			detail = "status " + m.Status
		}
		err := fmt.Errorf("vonage status %s: %s", m.Status, detail)
		switch {
		case vonageTransientCodes[m.Status]:
			return "", Transient(err)
		case vonageRecipientCodes[m.Status]:
			return "", Permanent(err, msg.To)
		default:
			// Auth ("4"/"14"), sender ("15"), request shape ("2"/"3")
			// and every other documented or unknown code: permanent,
			// nothing safe to suppress.
			return "", Permanent(err, "")
		}
	}
	// No per-message status in the body: classify by HTTP status.
	err = fmt.Errorf("vonage HTTP %d", resp.StatusCode)
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", Transient(err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// A 2xx with no messages array is a shape we cannot trust.
		return "", Transient(err)
	}
	// 401/403 are credential problems; other 4xx name the request (often
	// the recipient's format/route), so they suppress like the recipient
	// codes above.
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", Permanent(err, "")
	}
	return "", Permanent(err, msg.To)
}

// TestConnection probes GET /account/get-balance with the stored
// credentials; no message is sent. Vonage has no free ping — the balance
// lookup authenticates the same api_key/api_secret pair and reads a
// harmless account fact (assumption documented in docs/transports.md).
func (v *Vonage) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, v.cfg.BaseURL+"/account/get-balance", nil)
	if err != nil {
		return Permanent(fmt.Errorf("vonage build request: %w", err), "")
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(v.cfg.APIKey, v.cfg.APISecret)
	resp, err := v.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("vonage connect: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	err = fmt.Errorf("vonage probe: HTTP %d", resp.StatusCode)
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return Transient(err)
	}
	return Permanent(err, "")
}
