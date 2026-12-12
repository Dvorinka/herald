package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	netmail "net/mail"
	"strings"
	"time"
)

// BrevoConfig configures the Brevo HTTP adapter. BaseURL defaults to the
// Brevo transactional API; tests point it at a fake server.
type BrevoConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

type Brevo struct {
	cfg    BrevoConfig
	client *http.Client
}

const defaultBrevoBaseURL = "https://api.brevo.com/v3"

// NewBrevo builds the adapter. DKIM signing is Brevo-side: herald sends
// the structured message and Brevo signs with the sender domain's DKIM
// configured in Brevo, the same way Postmark signs itself.
func NewBrevo(cfg BrevoConfig) (*Brevo, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("brevo needs an API key")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBrevoBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Brevo{cfg: cfg, client: client}, nil
}

func (p *Brevo) Name() string { return "brevo" }

type brevoContact struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type brevoAttachment struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type brevoSendRequest struct {
	Sender      brevoContact      `json:"sender"`
	To          []brevoContact    `json:"to"`
	Cc          []brevoContact    `json:"cc,omitempty"`
	Bcc         []brevoContact    `json:"bcc,omitempty"`
	ReplyTo     *brevoContact     `json:"replyTo,omitempty"`
	Subject     string            `json:"subject"`
	TextContent string            `json:"textContent,omitempty"`
	HTMLContent string            `json:"htmlContent,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Attachment  []brevoAttachment `json:"attachment,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
}

type brevoSendResponse struct {
	MessageID string `json:"messageId"`
	Code      string `json:"code"`
	Message   string `json:"message"`
}

func brevoContacts(value string) ([]brevoContact, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	addrs, err := netmail.ParseAddressList(value)
	if err != nil {
		return nil, err
	}
	out := make([]brevoContact, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, brevoContact{Email: a.Address, Name: a.Name})
	}
	return out, nil
}

// brevoRequest converts the shared MIME parse (the postmarkRequest seam
// every HTTP provider reuses) into Brevo's send shape. The herald email
// id rides in tags so delivery webhooks can correlate back when Brevo
// echoes them; the provider message id is the primary correlation key.
// Tags rather than params: Brevo params are template parameters for
// template sends and are not echoed reliably on transactional events,
// while tags are the correlation mechanism Brevo returns in webhooks.
func brevoRequest(msg Message) (brevoSendRequest, error) {
	pm, err := postmarkRequest("", msg)
	if err != nil {
		return brevoSendRequest{}, err
	}
	sender, err := brevoContacts(pm.From)
	if err != nil || len(sender) != 1 {
		return brevoSendRequest{}, fmt.Errorf("brevo needs exactly one sender address")
	}
	to, err := brevoContacts(pm.To)
	if err != nil {
		return brevoSendRequest{}, fmt.Errorf("brevo recipients: %w", err)
	}
	cc, err := brevoContacts(pm.Cc)
	if err != nil {
		return brevoSendRequest{}, fmt.Errorf("brevo cc: %w", err)
	}
	bcc, err := brevoContacts(pm.Bcc)
	if err != nil {
		return brevoSendRequest{}, fmt.Errorf("brevo bcc: %w", err)
	}
	out := brevoSendRequest{
		Sender: sender[0], To: to, Cc: cc, Bcc: bcc,
		Subject: pm.Subject, TextContent: pm.TextBody, HTMLContent: pm.HtmlBody,
	}
	if len(to) == 0 {
		return brevoSendRequest{}, fmt.Errorf("brevo needs at least one recipient")
	}
	if replies, err := brevoContacts(pm.ReplyTo); err == nil && len(replies) > 0 {
		out.ReplyTo = &replies[0]
	}
	if len(pm.Headers) > 0 {
		out.Headers = map[string]string{}
		for _, h := range pm.Headers {
			out.Headers[h.Name] = h.Value
		}
	}
	for _, a := range pm.Attachments {
		out.Attachment = append(out.Attachment, brevoAttachment{Name: a.Name, Content: a.Content})
	}
	if pm.Tag != "" {
		out.Tags = []string{pm.Tag}
	}
	return out, nil
}

// Send posts the message to Brevo's /smtp/email endpoint. It returns
// Brevo's messageId, which delivery webhooks echo back as message-id.
func (p *Brevo) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := brevoRequest(msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("brevo encode request: %w", err))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/smtp/email", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("brevo build request: %w", err))
	}
	httpReq.Header.Set("api-key", p.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("brevo send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out brevoSendResponse
	_ = json.Unmarshal(body, &out)
	detail := out.Message
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", p.classifyError(resp.StatusCode, detail, msg)
	}
	if out.MessageID == "" {
		return "", Transient(fmt.Errorf("brevo response carries no messageId"))
	}
	return out.MessageID, nil
}

// TestConnection probes the account endpoint with the stored key; no
// mail is sent.
func (p *Brevo) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.BaseURL+"/account", nil)
	if err != nil {
		return Permanent(fmt.Errorf("brevo build request: %w", err))
	}
	httpReq.Header.Set("api-key", p.cfg.APIKey)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("brevo connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return p.classifyError(resp.StatusCode, strings.TrimSpace(string(body)), Message{})
}

func (p *Brevo) classifyError(status int, detail string, msg Message) error {
	err := fmt.Errorf("brevo %d %s", status, detail)
	if status == http.StatusTooManyRequests || status >= 500 {
		return Transient(err)
	}
	for _, rcpt := range append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...) {
		if detail != "" && strings.Contains(detail, rcpt) {
			return withRecipient(Permanent(err), rcpt)
		}
	}
	return Permanent(err)
}

var _ Tester = (*Brevo)(nil)
