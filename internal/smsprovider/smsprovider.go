// Package smsprovider is the SMS outbound seam for provider-kind senders
// (twilio, http, sns, vonage). Android devices are not adapters here: they pull work
// through /v1/sms-gateway/*. The package is separate from
// internal/provider because that seam carries raw MIME email; SMS carries
// a structured {to, from, body} and its own small error classification,
// mirroring provider.Error's shape.
package smsprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

// Message is one SMS send.
type Message struct {
	ID   string // herald sms_… id (correlation)
	To   string // E.164
	From string // E.164 or sender-id
	Body string
	// MediaURLs are MMS attachment URLs. Only the twilio and http
	// adapters carry them (MediaUrl form params / a media_urls JSON
	// field); the send API refuses media on sns/vonage/android senders,
	// so other adapters never see a non-empty list.
	MediaURLs []string
}

// Sender delivers SMS messages and probes its configuration.
type Sender interface {
	Name() string
	Send(ctx context.Context, msg Message) (providerID string, err error)
	// TestConnection probes credentials without sending; errors classify
	// transient/permanent like Send.
	TestConnection(ctx context.Context) error
}

// Error classifies a send failure, mirroring internal/provider.Error.
type Error struct {
	Transient bool
	Err       error
	// Recipient is the E.164 number the provider rejected permanently;
	// the worker auto-suppresses it.
	Recipient string
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func Transient(err error) error { return &Error{Transient: true, Err: err} }
func Permanent(err error, recipient string) error {
	return &Error{Transient: false, Err: err, Recipient: recipient}
}

func IsTransient(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Transient
}

func IsPermanent(err error) bool {
	var e *Error
	return errors.As(err, &e) && !e.Transient
}

// RejectedRecipient returns the number named by a permanent error.
func RejectedRecipient(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Recipient
	}
	return ""
}

func defaultClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// New builds the adapter for a sender row from its decrypted credentials
// and config. kind must be twilio, http, sns, vonage, plivo or telnyx (android has no adapter).
// BaseURL/HTTPClient are injectable for httptest, mirroring the email
// provider adapters; the http adapter's endpoint comes from config and
// is operator-configured (like a provider host), so it uses a plain
// client like its siblings, not the webhook SSRF guard.
func New(kind string, creds store.SMSCredentials, cfg store.SMSConfig, from string, client *http.Client) (Sender, error) {
	switch kind {
	case "twilio":
		return NewTwilio(TwilioConfig{
			AccountSID: creds.AccountSID, AuthToken: creds.AuthToken,
			BaseURL: cfg.BaseURL, HTTPClient: client, From: from,
		})
	case "http":
		return NewHTTP(HTTPConfig{
			Endpoint: cfg.Endpoint, AuthStyle: cfg.AuthStyle,
			APIKey: creds.APIKey, Username: creds.Username, Password: creds.Password,
			HTTPClient: client, From: from,
		})
	case "sns":
		return NewSNS(SNSConfig{
			Region:      cfg.Region,
			AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey,
			SessionToken: creds.SessionToken, BaseURL: cfg.BaseURL,
			SMSType: cfg.SMSType, MaxPrice: cfg.MaxPrice,
			HTTPClient: client, From: from,
		})
	case "vonage":
		return NewVonage(VonageConfig{
			APIKey: creds.APIKey, APISecret: creds.APISecret,
			BaseURL: cfg.BaseURL, HTTPClient: client, From: from,
		})
	case "telnyx":
		return NewTelnyx(TelnyxConfig{
			APIKey: creds.APIKey, BaseURL: cfg.BaseURL, HTTPClient: client, From: from,
		})
	case "plivo":
		// Plivo Auth ID rides the account_sid credential field (both are
		// the account identifier Plivo signs the API path with).
		return NewPlivo(PlivoConfig{
			AuthID: creds.AccountSID, AuthToken: creds.AuthToken,
			BaseURL: cfg.BaseURL, HTTPClient: client, From: from,
		})
	default:
		return nil, fmt.Errorf("smsprovider: no adapter for kind %q", kind)
	}
}

// NewForSender builds an adapter from a stored sender row and its sealed
// credential blob opener supplied by the caller.
func NewForSender(snd store.SMSSender, creds store.SMSCredentials, client *http.Client) (Sender, error) {
	from := ""
	if snd.FromNumber != nil {
		from = *snd.FromNumber
	}
	return New(snd.Kind, creds, store.ParseSMSConfig(snd.ConfigJSON), from, client)
}

// --- Twilio ---

const defaultTwilioBaseURL = "https://api.twilio.com"

type TwilioConfig struct {
	AccountSID string
	AuthToken  string
	BaseURL    string // override for tests / regional endpoints
	HTTPClient *http.Client
	From       string
}

type Twilio struct {
	cfg    TwilioConfig
	client *http.Client
}

func NewTwilio(cfg TwilioConfig) (*Twilio, error) {
	if strings.TrimSpace(cfg.AccountSID) == "" || strings.TrimSpace(cfg.AuthToken) == "" {
		return nil, fmt.Errorf("twilio needs account_sid and auth_token")
	}
	if !validProviderID(cfg.AccountSID) {
		return nil, fmt.Errorf("twilio account_sid has invalid characters")
	}
	if strings.TrimSpace(cfg.From) == "" {
		return nil, fmt.Errorf("twilio needs a from number")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultTwilioBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Twilio{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (t *Twilio) Name() string { return "twilio" }

func validProviderID(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func (t *Twilio) messagesURL() string {
	return t.cfg.BaseURL + "/2010-04-01/Accounts/" + url.PathEscape(t.cfg.AccountSID) + "/Messages.json"
}

type twilioResponse struct {
	SID          string  `json:"sid"`
	Status       string  `json:"status"`
	ErrorMessage *string `json:"error_message"`
	Code         *int    `json:"code"`
}

func (t *Twilio) Send(ctx context.Context, msg Message) (string, error) {
	from := msg.From
	if from == "" {
		from = t.cfg.From
	}
	form := "To=" + url.QueryEscape(msg.To) + "&From=" + url.QueryEscape(from) + "&Body=" + url.QueryEscape(msg.Body)
	for _, mediaURL := range msg.MediaURLs {
		form += "&MediaUrl=" + url.QueryEscape(mediaURL)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, t.messagesURL(), strings.NewReader(form))
	if err != nil {
		return "", Permanent(fmt.Errorf("twilio build request: %w", err), "")
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(t.cfg.AccountSID, t.cfg.AuthToken)
	resp, err := t.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("twilio send: %w", err))
	}
	defer resp.Body.Close()
	var out twilioResponse
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(body, &out)
	detail := ""
	if out.ErrorMessage != nil {
		detail = *out.ErrorMessage
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code := 0
		if out.Code != nil {
			code = *out.Code
		}
		err := fmt.Errorf("twilio %d code %d %s", resp.StatusCode, code, detail)
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return "", Transient(err)
		}
		// 21211 (invalid 'To') and other recipient-address codes are
		// permanent for this number; auth/config 4xx are permanent
		// without a recipient to suppress.
		if code == 21211 || code == 21610 || code == 21614 {
			return "", Permanent(err, msg.To)
		}
		return "", Permanent(err, "")
	}
	if out.SID == "" {
		return "", Transient(fmt.Errorf("twilio response carries no sid"))
	}
	return out.SID, nil
}

// TestConnection probes GET /Accounts/{sid}.json; no message is sent.
func (t *Twilio) TestConnection(ctx context.Context) error {
	url := t.cfg.BaseURL + "/2010-04-01/Accounts/" + url.PathEscape(t.cfg.AccountSID) + ".json"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Permanent(fmt.Errorf("twilio build request: %w", err), "")
	}
	httpReq.SetBasicAuth(t.cfg.AccountSID, t.cfg.AuthToken)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := t.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("twilio connect: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	err = fmt.Errorf("twilio probe: HTTP %d", resp.StatusCode)
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return Transient(err)
	}
	return Permanent(err, "")
}

// --- Generic HTTP ---

type HTTPConfig struct {
	Endpoint   string // full POST URL from config_json.endpoint
	AuthStyle  string // bearer (default) | basic
	APIKey     string
	Username   string
	Password   string
	HTTPClient *http.Client
	From       string
}

type HTTP struct {
	cfg    HTTPConfig
	client *http.Client
}

func NewHTTP(cfg HTTPConfig) (*HTTP, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, fmt.Errorf("http sms sender needs config.endpoint")
	}
	style := strings.ToLower(strings.TrimSpace(cfg.AuthStyle))
	switch style {
	case "", "bearer":
		if strings.TrimSpace(cfg.APIKey) == "" {
			return nil, fmt.Errorf("http sms sender with bearer auth needs credentials.api_key")
		}
	case "basic":
		if strings.TrimSpace(cfg.Username) == "" || cfg.Password == "" {
			return nil, fmt.Errorf("http sms sender with basic auth needs credentials.username and credentials.password")
		}
	default:
		return nil, fmt.Errorf("http sms auth_style %q must be bearer or basic", cfg.AuthStyle)
	}
	cfg.AuthStyle = style
	return &HTTP{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (h *HTTP) Name() string { return "http" }

type httpSendRequest struct {
	To        string   `json:"to"`
	From      string   `json:"from"`
	Body      string   `json:"body"`
	ID        string   `json:"id"`
	MediaURLs []string `json:"media_urls,omitempty"`
}

type httpSendResponse struct {
	ID string `json:"id"`
}

func (h *HTTP) authorize(req *http.Request) {
	if h.cfg.AuthStyle == "basic" {
		req.SetBasicAuth(h.cfg.Username, h.cfg.Password)
		return
	}
	req.Header.Set("Authorization", "Bearer "+h.cfg.APIKey)
}

func (h *HTTP) Send(ctx context.Context, msg Message) (string, error) {
	from := msg.From
	if from == "" {
		from = h.cfg.From
	}
	raw, _ := json.Marshal(httpSendRequest{To: msg.To, From: from, Body: msg.Body, ID: msg.ID, MediaURLs: msg.MediaURLs})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, h.cfg.Endpoint, strings.NewReader(string(raw)))
	if err != nil {
		return "", Permanent(fmt.Errorf("http sms build request: %w", err), "")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	h.authorize(httpReq)
	resp, err := h.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("http sms send: %w", err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("http sms provider HTTP %d", resp.StatusCode)
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return "", Transient(err)
		}
		// Recipient/config 4xx are permanent; a 401/403 is a credential
		// problem, not the number's fault, so it suppresses nothing.
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return "", Permanent(err, "")
		}
		return "", Permanent(err, msg.To)
	}
	var out httpSendResponse
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(body, &out)
	if out.ID == "" {
		return msg.ID, nil // tolerate empty/id-less 2xx bodies
	}
	return out.ID, nil
}

// TestConnection probes GET on the endpoint with the configured auth and
// sends no message. A 405 (endpoint is POST-only) counts as reachable;
// 429/5xx are transient, other 4xx permanent.
func (h *HTTP) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, h.cfg.Endpoint, nil)
	if err != nil {
		return Permanent(fmt.Errorf("http sms build request: %w", err), "")
	}
	h.authorize(httpReq)
	resp, err := h.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("http sms connect: %w", err))
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300, resp.StatusCode == 405:
		return nil
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		return Transient(fmt.Errorf("http sms probe: HTTP %d", resp.StatusCode))
	default:
		return Permanent(fmt.Errorf("http sms probe: HTTP %d", resp.StatusCode), "")
	}
}
