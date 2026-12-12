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

// ResendConfig configures the Resend HTTP adapter. BaseURL defaults to
// the Resend API; tests point it at a fake server.
type ResendConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

type Resend struct {
	cfg    ResendConfig
	client *http.Client
}

const defaultResendBaseURL = "https://api.resend.com"

// resendTagName is the tag name carrying the herald email id on every
// send, the Resend equivalent of Postmark's Tag / Brevo's tag: Resend
// tags are name/value pairs echoed back in webhook payloads
// (data.tags), while a custom header would ride along in the delivered
// mail itself. Correlation preference at webhook time is the tag, with
// Resend's own email id (stored from the send response) as fallback.
const resendTagName = "herald_email_id"

// NewResend builds the adapter. DKIM signing is Resend-side: Resend
// signs with the sender domain's DKIM configured in Resend, the same
// way Postmark signs itself.
func NewResend(cfg ResendConfig) (*Resend, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("resend needs an API key")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultResendBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Resend{cfg: cfg, client: client}, nil
}

func (p *Resend) Name() string { return "resend" }

type resendTag struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type resendAttachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"`
	ContentType string `json:"content_type,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
}

type resendSendRequest struct {
	From        string             `json:"from"`
	To          []string           `json:"to"`
	Cc          []string           `json:"cc,omitempty"`
	Bcc         []string           `json:"bcc,omitempty"`
	ReplyTo     string             `json:"reply_to,omitempty"`
	Subject     string             `json:"subject"`
	HTML        string             `json:"html,omitempty"`
	Text        string             `json:"text,omitempty"`
	Headers     map[string]string  `json:"headers,omitempty"`
	Attachments []resendAttachment `json:"attachments,omitempty"`
	Tags        []resendTag        `json:"tags,omitempty"`
}

type resendSendResponse struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	Name    string `json:"name"`
}

// resendAddress renders one parsed address as a Resend string
// address: the bare mailbox when there is no display name (mail's
// Address.String brackets even a bare address), else the RFC
// "Name <addr>" form mail encodes.
func resendAddress(a *netmail.Address) string {
	if a.Name == "" {
		return a.Address
	}
	return a.String()
}

// resendAddresses renders an address-list header value as Resend
// string addresses, both forms Resend's send API accepts.
func resendAddresses(value string) ([]string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	addrs, err := netmail.ParseAddressList(value)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, resendAddress(a))
	}
	return out, nil
}

// resendRequest converts the shared MIME parse (the postmarkRequest
// seam every HTTP provider reuses) into Resend's send shape. The
// herald email id rides in the herald_email_id tag so delivery
// webhooks can correlate back when Resend echoes tags; the provider
// message id is the fallback correlation key.
func resendRequest(msg Message) (resendSendRequest, error) {
	pm, err := postmarkRequest("", msg)
	if err != nil {
		return resendSendRequest{}, err
	}
	from := strings.TrimSpace(pm.From)
	if parsed, err := netmail.ParseAddress(from); err == nil {
		from = resendAddress(parsed)
	}
	to, err := resendAddresses(pm.To)
	if err != nil {
		return resendSendRequest{}, fmt.Errorf("resend recipients: %w", err)
	}
	cc, err := resendAddresses(pm.Cc)
	if err != nil {
		return resendSendRequest{}, fmt.Errorf("resend cc: %w", err)
	}
	bcc, err := resendAddresses(pm.Bcc)
	if err != nil {
		return resendSendRequest{}, fmt.Errorf("resend bcc: %w", err)
	}
	if len(to) == 0 {
		return resendSendRequest{}, fmt.Errorf("resend needs at least one recipient")
	}
	out := resendSendRequest{
		From: from, To: to, Cc: cc, Bcc: bcc,
		Subject: pm.Subject, Text: pm.TextBody, HTML: pm.HtmlBody,
		ReplyTo: strings.TrimSpace(pm.ReplyTo),
	}
	if len(pm.Headers) > 0 {
		out.Headers = map[string]string{}
		for _, h := range pm.Headers {
			out.Headers[h.Name] = h.Value
		}
	}
	for _, a := range pm.Attachments {
		out.Attachments = append(out.Attachments, resendAttachment{
			Filename: a.Name, Content: a.Content, ContentType: a.ContentType, ContentID: a.ContentID,
		})
	}
	if msg.ID != "" {
		out.Tags = []resendTag{{Name: resendTagName, Value: msg.ID}}
	}
	return out, nil
}

// Send posts the message to Resend's /emails endpoint. It returns
// Resend's email id, which delivery webhooks echo back as
// data.email_id.
func (p *Resend) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := resendRequest(msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("resend encode request: %w", err))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/emails", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("resend build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("resend send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out resendSendResponse
	_ = json.Unmarshal(body, &out)
	detail := out.Message
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", p.classifyError(resp.StatusCode, detail, msg)
	}
	if out.ID == "" {
		return "", Transient(fmt.Errorf("resend response carries no id"))
	}
	return out.ID, nil
}

// TestConnection probes the domains list with the stored key; no mail
// is sent.
func (p *Resend) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.BaseURL+"/domains", nil)
	if err != nil {
		return Permanent(fmt.Errorf("resend build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("resend connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var out resendSendResponse
	_ = json.Unmarshal(body, &out)
	detail := out.Message
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	return p.classifyError(resp.StatusCode, detail, Message{})
}

func (p *Resend) classifyError(status int, detail string, msg Message) error {
	err := fmt.Errorf("resend %d %s", status, detail)
	if status == http.StatusTooManyRequests || status >= 500 {
		return Transient(err)
	}
	// A permanent rejection naming one envelope recipient is that
	// recipient's fault, so the outbox can auto-suppress it (the
	// Postmark/Mailgun/Brevo precedent).
	for _, rcpt := range append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...) {
		if detail != "" && strings.Contains(detail, rcpt) {
			return withRecipient(Permanent(err), rcpt)
		}
	}
	return Permanent(err)
}

var _ Tester = (*Resend)(nil)
