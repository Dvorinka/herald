package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	netmail "net/mail"
	"strings"
	"time"
)

// MailjetConfig configures the Mailjet HTTP adapter. BaseURL defaults
// to the Mailjet v3.1 API; tests point it at a fake server.
type MailjetConfig struct {
	APIKey     string
	SecretKey  string
	BaseURL    string
	HTTPClient *http.Client
}

type Mailjet struct {
	cfg    MailjetConfig
	client *http.Client
}

const defaultMailjetBaseURL = "https://api.mailjet.com/v3.1"

func NewMailjet(cfg MailjetConfig) (*Mailjet, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("mailjet needs an API key")
	}
	if strings.TrimSpace(cfg.SecretKey) == "" {
		return nil, fmt.Errorf("mailjet needs a secret key")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultMailjetBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Mailjet{cfg: cfg, client: client}, nil
}

func (p *Mailjet) Name() string { return "mailjet" }

func (p *Mailjet) auth(req *http.Request) {
	cred := base64.StdEncoding.EncodeToString([]byte(p.cfg.APIKey + ":" + p.cfg.SecretKey))
	req.Header.Set("Authorization", "Basic "+cred)
}

type mailjetContact struct {
	Email string `json:"Email"`
	Name  string `json:"Name,omitempty"`
}

type mailjetAttachment struct {
	ContentType   string `json:"ContentType"`
	Filename      string `json:"Filename"`
	Base64Content string `json:"Base64Content"`
}

type mailjetMessage struct {
	From        mailjetContact      `json:"From"`
	To          []mailjetContact    `json:"To"`
	Cc          []mailjetContact    `json:"Cc,omitempty"`
	Bcc         []mailjetContact    `json:"Bcc,omitempty"`
	Subject     string              `json:"Subject"`
	TextPart    string              `json:"TextPart,omitempty"`
	HTMLPart    string              `json:"HTMLPart,omitempty"`
	CustomID    string              `json:"CustomID,omitempty"`
	Headers     map[string]string   `json:"Headers,omitempty"`
	Attachments []mailjetAttachment `json:"Attachments,omitempty"`
}

type mailjetSendRequest struct {
	Messages []mailjetMessage `json:"Messages"`
}

type mailjetResult struct {
	MessageID string            `json:"MessageID"`
	Errors    []json.RawMessage `json:"Errors"`
}

type mailjetSendResponse struct {
	Messages []mailjetResult `json:"Messages"`
}

func mailjetContacts(value string) ([]mailjetContact, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	addrs, err := netmail.ParseAddressList(value)
	if err != nil {
		return nil, err
	}
	out := make([]mailjetContact, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, mailjetContact{Email: a.Address, Name: a.Name})
	}
	return out, nil
}

// mailjetRequest converts the shared MIME parse into Mailjet's send
// shape. The herald email id rides in CustomID (echoed on events) and
// the provider MessageID is the primary correlation key.
func mailjetRequest(msg Message) (mailjetSendRequest, error) {
	pm, err := postmarkRequest("", msg)
	if err != nil {
		return mailjetSendRequest{}, err
	}
	sender, err := mailjetContacts(pm.From)
	if err != nil || len(sender) != 1 {
		return mailjetSendRequest{}, fmt.Errorf("mailjet needs exactly one sender address")
	}
	to, err := mailjetContacts(pm.To)
	if err != nil {
		return mailjetSendRequest{}, fmt.Errorf("mailjet recipients: %w", err)
	}
	if len(to) == 0 {
		return mailjetSendRequest{}, fmt.Errorf("mailjet needs at least one recipient")
	}
	cc, err := mailjetContacts(pm.Cc)
	if err != nil {
		return mailjetSendRequest{}, fmt.Errorf("mailjet cc: %w", err)
	}
	bcc, err := mailjetContacts(pm.Bcc)
	if err != nil {
		return mailjetSendRequest{}, fmt.Errorf("mailjet bcc: %w", err)
	}
	m := mailjetMessage{
		From: sender[0], To: to, Cc: cc, Bcc: bcc,
		Subject: pm.Subject, TextPart: pm.TextBody, HTMLPart: pm.HtmlBody, CustomID: pm.Tag,
	}
	if replies, err := mailjetContacts(pm.ReplyTo); err == nil && len(replies) > 0 {
		if m.Headers == nil {
			m.Headers = map[string]string{}
		}
		m.Headers["Reply-To"] = replies[0].Email
	}
	for _, h := range pm.Headers {
		if m.Headers == nil {
			m.Headers = map[string]string{}
		}
		m.Headers[h.Name] = h.Value
	}
	for _, a := range pm.Attachments {
		m.Attachments = append(m.Attachments, mailjetAttachment{ContentType: a.ContentType, Filename: a.Name, Base64Content: a.Content})
	}
	return mailjetSendRequest{Messages: []mailjetMessage{m}}, nil
}

func (p *Mailjet) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := mailjetRequest(msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("mailjet encode request: %w", err))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/send", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("mailjet build request: %w", err))
	}
	p.auth(httpReq)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("mailjet send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out mailjetSendResponse
	_ = json.Unmarshal(body, &out)
	detail := strings.TrimSpace(string(body))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", p.classifyError(resp.StatusCode, detail, msg)
	}
	if len(out.Messages) == 0 || out.Messages[0].MessageID == "" {
		return "", Transient(fmt.Errorf("mailjet response carries no MessageID"))
	}
	if len(out.Messages[0].Errors) > 0 {
		return "", Transient(fmt.Errorf("mailjet send errors: %s", out.Messages[0].Errors))
	}
	return out.Messages[0].MessageID, nil
}

// TestConnection probes the senders list with the stored keys; no mail
// is sent.
func (p *Mailjet) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.BaseURL+"/senderslist", nil)
	if err != nil {
		return Permanent(fmt.Errorf("mailjet build request: %w", err))
	}
	p.auth(httpReq)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("mailjet connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return p.classifyError(resp.StatusCode, strings.TrimSpace(string(body)), Message{})
}

func (p *Mailjet) classifyError(status int, detail string, msg Message) error {
	err := fmt.Errorf("mailjet %d %s", status, detail)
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

var _ Tester = (*Mailjet)(nil)
