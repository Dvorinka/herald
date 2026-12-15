package provider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	netmail "net/mail"
	"strings"
	"time"
)

// MailerSendConfig configures the MailerSend HTTP adapter. BaseURL
// defaults to https://api.mailersend.com; tests point it at a fake.
type MailerSendConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

type MailerSend struct {
	cfg    MailerSendConfig
	client *http.Client
}

const defaultMailerSendBaseURL = "https://api.mailersend.com"

func NewMailerSend(cfg MailerSendConfig) (*MailerSend, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("mailersend needs an API key")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultMailerSendBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &MailerSend{cfg: cfg, client: client}, nil
}

func (p *MailerSend) Name() string { return "mailersend" }

type mailersendContact struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type mailersendSendRequest struct {
	From    mailersendContact   `json:"from"`
	To      []mailersendContact `json:"to"`
	Cc      []mailersendContact `json:"cc,omitempty"`
	Bcc     []mailersendContact `json:"bcc,omitempty"`
	Subject string              `json:"subject"`
	Text    string              `json:"text,omitempty"`
	HTML    string              `json:"html,omitempty"`
	Headers map[string]string   `json:"headers,omitempty"`
}

func mailersendContacts(v string) ([]mailersendContact, error) {
	if strings.TrimSpace(v) == "" {
		return nil, nil
	}
	addrs, err := netmail.ParseAddressList(v)
	if err != nil {
		return nil, err
	}
	out := make([]mailersendContact, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, mailersendContact{Email: a.Address, Name: a.Name})
	}
	return out, nil
}

func mailersendRequest(msg Message) (mailersendSendRequest, error) {
	pm, err := postmarkRequest("", msg)
	if err != nil {
		return mailersendSendRequest{}, err
	}
	from, err := mailersendContacts(pm.From)
	if err != nil || len(from) != 1 {
		return mailersendSendRequest{}, fmt.Errorf("mailersend needs exactly one sender address")
	}
	to, err := mailersendContacts(pm.To)
	if err != nil {
		return mailersendSendRequest{}, err
	}
	if len(to) == 0 {
		return mailersendSendRequest{}, fmt.Errorf("mailersend needs at least one recipient")
	}
	cc, _ := mailersendContacts(pm.Cc)
	bcc, _ := mailersendContacts(pm.Bcc)
	out := mailersendSendRequest{
		From: from[0], To: to, Cc: cc, Bcc: bcc,
		Subject: pm.Subject, Text: pm.TextBody, HTML: pm.HtmlBody,
	}
	if len(pm.Headers) > 0 {
		out.Headers = map[string]string{}
		for _, h := range pm.Headers {
			out.Headers[h.Name] = h.Value
		}
	}
	return out, nil
}

// Send posts to /v1/email and returns the X-Message-Id response header
// (falling back to a body id field).
func (p *MailerSend) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := mailersendRequest(msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("mailersend encode request: %w", err))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/v1/email", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("mailersend build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("mailersend send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", classifyHTTPError("mailersend", resp.StatusCode, strings.TrimSpace(string(body)), msg)
	}
	if id := resp.Header.Get("X-Message-Id"); id != "" {
		return id, nil
	}
	var out struct {
		ID        string `json:"id"`
		MessageID string `json:"message_id"`
	}
	_ = json.Unmarshal(body, &out)
	if out.ID != "" {
		return out.ID, nil
	}
	if out.MessageID != "" {
		return out.MessageID, nil
	}
	return "", Transient(fmt.Errorf("mailersend response carries no message id"))
}

// VerifyMailerSendWebhook reports whether signature is the hex
// HMAC-SHA256 of body under secret, compared in constant time.
func VerifyMailerSendWebhook(secret string, body []byte, signature string) bool {
	if secret == "" || signature == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(strings.ToLower(strings.TrimSpace(signature))))
}

var _ Tester = (*MailerSend)(nil)

// TestConnection probes with a GET on /v1/email; MailerSend answers
// 401/405 for bad/missing auth, which classifies like Send.
func (p *MailerSend) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.BaseURL+"/v1/email", nil)
	if err != nil {
		return Permanent(fmt.Errorf("mailersend build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("mailersend connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300, resp.StatusCode == http.StatusMethodNotAllowed:
		return nil
	default:
		return classifyHTTPError("mailersend", resp.StatusCode, strings.TrimSpace(string(body)), Message{})
	}
}
