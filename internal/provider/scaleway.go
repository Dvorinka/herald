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

// ScalewayConfig configures the Scaleway TEM HTTP adapter. BaseURL
// defaults to the Scaleway API host; tests point it at a fake server.
// Region defaults to fr-par, the only region serving TEM.
type ScalewayConfig struct {
	APIKey     string
	ProjectID  string
	Region     string
	BaseURL    string
	HTTPClient *http.Client
}

type Scaleway struct {
	cfg    ScalewayConfig
	client *http.Client
}

const defaultScalewayBaseURL = "https://api.scaleway.com/transactional-email/v1alpha1"

func NewScaleway(cfg ScalewayConfig) (*Scaleway, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("scaleway needs an API key")
	}
	if strings.TrimSpace(cfg.ProjectID) == "" {
		return nil, fmt.Errorf("scaleway needs a project id")
	}
	cfg.Region = strings.TrimSpace(cfg.Region)
	if cfg.Region == "" {
		cfg.Region = "fr-par"
	}
	if strings.ContainsAny(cfg.Region, " \t\r\n/") {
		return nil, fmt.Errorf("scaleway region %q is invalid", cfg.Region)
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultScalewayBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Scaleway{cfg: cfg, client: client}, nil
}

func (p *Scaleway) Name() string { return "scaleway" }

type scalewayContact struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type scalewayAttachment struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	Content string `json:"content"`
}

type scalewayHeader struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type scalewaySendRequest struct {
	ProjectID         string               `json:"project_id"`
	From              scalewayContact      `json:"from"`
	To                []scalewayContact    `json:"to"`
	Cc                []scalewayContact    `json:"cc,omitempty"`
	Bcc               []scalewayContact    `json:"bcc,omitempty"`
	Subject           string               `json:"subject"`
	Text              string               `json:"text,omitempty"`
	HTML              string               `json:"html,omitempty"`
	Attachments       []scalewayAttachment `json:"attachments,omitempty"`
	AdditionalHeaders []scalewayHeader     `json:"additional_headers,omitempty"`
}

type scalewayEmail struct {
	ID        string `json:"id"`
	MessageID string `json:"message_id"`
}

type scalewaySendResponse struct {
	Emails  []scalewayEmail `json:"emails"`
	Message string          `json:"message"`
}

func scalewayContacts(value string) ([]scalewayContact, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	addrs, err := netmail.ParseAddressList(value)
	if err != nil {
		return nil, err
	}
	out := make([]scalewayContact, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, scalewayContact{Email: a.Address, Name: a.Name})
	}
	return out, nil
}

// scalewayRequest converts the shared MIME parse into Scaleway's send
// shape. The herald email id rides in an X-Herald-Email-Id additional
// header: TEM webhook payloads echo email_headers, so feedback can
// correlate even though each recipient gets its own Scaleway email row.
func scalewayRequest(projectID string, msg Message) (scalewaySendRequest, error) {
	pm, err := postmarkRequest("", msg)
	if err != nil {
		return scalewaySendRequest{}, err
	}
	sender, err := scalewayContacts(pm.From)
	if err != nil || len(sender) != 1 {
		return scalewaySendRequest{}, fmt.Errorf("scaleway needs exactly one sender address")
	}
	to, err := scalewayContacts(pm.To)
	if err != nil {
		return scalewaySendRequest{}, fmt.Errorf("scaleway recipients: %w", err)
	}
	if len(to) == 0 {
		return scalewaySendRequest{}, fmt.Errorf("scaleway needs at least one recipient")
	}
	cc, err := scalewayContacts(pm.Cc)
	if err != nil {
		return scalewaySendRequest{}, fmt.Errorf("scaleway cc: %w", err)
	}
	bcc, err := scalewayContacts(pm.Bcc)
	if err != nil {
		return scalewaySendRequest{}, fmt.Errorf("scaleway bcc: %w", err)
	}
	out := scalewaySendRequest{
		ProjectID: projectID, From: sender[0], To: to, Cc: cc, Bcc: bcc,
		Subject: pm.Subject, Text: pm.TextBody, HTML: pm.HtmlBody,
	}
	for _, h := range pm.Headers {
		out.AdditionalHeaders = append(out.AdditionalHeaders, scalewayHeader{Key: h.Name, Value: h.Value})
	}
	if replies, err := scalewayContacts(pm.ReplyTo); err == nil && len(replies) > 0 {
		out.AdditionalHeaders = append(out.AdditionalHeaders, scalewayHeader{Key: "Reply-To", Value: replies[0].Email})
	}
	if pm.Tag != "" {
		out.AdditionalHeaders = append(out.AdditionalHeaders, scalewayHeader{Key: "X-Herald-Email-Id", Value: pm.Tag})
	}
	for _, a := range pm.Attachments {
		out.Attachments = append(out.Attachments, scalewayAttachment{Name: a.Name, Type: a.ContentType, Content: a.Content})
	}
	return out, nil
}

func (p *Scaleway) sendURL() string {
	return p.cfg.BaseURL + "/regions/" + p.cfg.Region + "/emails"
}

// Send posts the message to Scaleway TEM. It returns the first email
// row's message_id (falling back to its id), which TEM webhooks carry
// as email_id correlation alongside the X-Herald-Email-Id header.
func (p *Scaleway) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := scalewayRequest(p.cfg.ProjectID, msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("scaleway encode request: %w", err))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.sendURL(), bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("scaleway build request: %w", err))
	}
	httpReq.Header.Set("X-Auth-Token", p.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("scaleway send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out scalewaySendResponse
	_ = json.Unmarshal(body, &out)
	detail := out.Message
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", p.classifyError(resp.StatusCode, detail, msg)
	}
	if len(out.Emails) == 0 {
		return "", Transient(fmt.Errorf("scaleway response carries no emails"))
	}
	id := out.Emails[0].MessageID
	if id == "" {
		id = out.Emails[0].ID
	}
	if id == "" {
		return "", Transient(fmt.Errorf("scaleway response carries no message id"))
	}
	return id, nil
}

// TestConnection probes the domains list with the stored key; no mail
// is sent.
func (p *Scaleway) TestConnection(ctx context.Context) error {
	url := p.cfg.BaseURL + "/regions/" + p.cfg.Region + "/domains"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Permanent(fmt.Errorf("scaleway build request: %w", err))
	}
	httpReq.Header.Set("X-Auth-Token", p.cfg.APIKey)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("scaleway connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return p.classifyError(resp.StatusCode, strings.TrimSpace(string(body)), Message{})
}

func (p *Scaleway) classifyError(status int, detail string, msg Message) error {
	err := fmt.Errorf("scaleway %d %s", status, detail)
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

var _ Tester = (*Scaleway)(nil)
