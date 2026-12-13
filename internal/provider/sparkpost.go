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

// SparkPostConfig configures the SparkPost HTTP adapter. BaseURL
// defaults to the SparkPost transmissions API; tests point it at a
// fake server.
type SparkPostConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

type SparkPost struct {
	cfg    SparkPostConfig
	client *http.Client
}

const defaultSparkPostBaseURL = "https://api.sparkpost.com/api/v1"

// NewSparkPost builds the adapter. DKIM signing is SparkPost-side:
// herald sends the structured message and SparkPost signs with the
// sending domain's DKIM configured there.
func NewSparkPost(cfg SparkPostConfig) (*SparkPost, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("sparkpost needs an API key")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultSparkPostBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &SparkPost{cfg: cfg, client: client}, nil
}

func (p *SparkPost) Name() string { return "sparkpost" }

func (p *SparkPost) auth(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
}

type sparkpostAddress struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

// HeaderTo is set only for BCC recipients: SparkPost delivers to
// the address while keeping it out of the visible To header.
type sparkpostRecipient struct {
	Address  sparkpostAddress `json:"address"`
	HeaderTo string           `json:"header_to,omitempty"`
}

type sparkpostAttachment struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Data string `json:"data"`
}

type sparkpostContent struct {
	From        sparkpostAddress      `json:"from"`
	ReplyTo     *sparkpostAddress     `json:"reply_to,omitempty"`
	Subject     string                `json:"subject"`
	Text        string                `json:"text,omitempty"`
	HTML        string                `json:"html,omitempty"`
	Headers     map[string]string     `json:"headers,omitempty"`
	Attachments []sparkpostAttachment `json:"attachments,omitempty"`
}

type sparkpostSendRequest struct {
	Recipients []sparkpostRecipient `json:"recipients"`
	Content    sparkpostContent     `json:"content"`
	Metadata   map[string]string    `json:"metadata,omitempty"`
}

type sparkpostResult struct {
	ID                      string `json:"id"`
	TotalAcceptedRecipients int    `json:"total_accepted_recipients"`
	TotalRejectedRecipients int    `json:"total_rejected_recipients"`
}

type sparkpostError struct {
	Code        int    `json:"code"`
	Message     string `json:"message"`
	Description string `json:"description"`
}

type sparkpostSendResponse struct {
	Results []sparkpostResult `json:"results"`
	Errors  []sparkpostError  `json:"errors"`
}

func sparkpostContacts(value string) ([]sparkpostAddress, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	addrs, err := netmail.ParseAddressList(value)
	if err != nil {
		return nil, err
	}
	out := make([]sparkpostAddress, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, sparkpostAddress{Email: a.Address, Name: a.Name})
	}
	return out, nil
}

// sparkpostRequest converts the shared MIME parse (the
// postmarkRequest seam every HTTP provider reuses) into SparkPost's
// transmissions shape. The herald email id rides in metadata, which
// SparkPost echoes on events; the transmission id returned by the
// send is the primary correlation key. BCC recipients join the
// recipient list with header_to set to the visible To address, the
// SparkPost shape for hidden recipients.
func sparkpostRequest(msg Message) (sparkpostSendRequest, error) {
	pm, err := postmarkRequest("", msg)
	if err != nil {
		return sparkpostSendRequest{}, err
	}
	sender, err := sparkpostContacts(pm.From)
	if err != nil || len(sender) != 1 {
		return sparkpostSendRequest{}, fmt.Errorf("sparkpost needs exactly one sender address")
	}
	to, err := sparkpostContacts(pm.To)
	if err != nil {
		return sparkpostSendRequest{}, fmt.Errorf("sparkpost recipients: %w", err)
	}
	cc, err := sparkpostContacts(pm.Cc)
	if err != nil {
		return sparkpostSendRequest{}, fmt.Errorf("sparkpost cc: %w", err)
	}
	bcc, err := sparkpostContacts(pm.Bcc)
	if err != nil {
		return sparkpostSendRequest{}, fmt.Errorf("sparkpost bcc: %w", err)
	}
	if len(to) == 0 {
		return sparkpostSendRequest{}, fmt.Errorf("sparkpost needs at least one recipient")
	}
	out := sparkpostSendRequest{
		Content: sparkpostContent{
			From: sender[0], Subject: pm.Subject, Text: pm.TextBody, HTML: pm.HtmlBody,
		},
	}
	headerTo := ""
	if len(to) > 0 {
		parts := make([]string, 0, len(to))
		for _, a := range to {
			parts = append(parts, a.Email)
		}
		headerTo = strings.Join(parts, ", ")
	}
	for _, a := range append(append([]sparkpostAddress{}, to...), cc...) {
		out.Recipients = append(out.Recipients, sparkpostRecipient{Address: a})
	}
	for _, a := range bcc {
		out.Recipients = append(out.Recipients, sparkpostRecipient{Address: a, HeaderTo: headerTo})
	}
	if replies, err := sparkpostContacts(pm.ReplyTo); err == nil && len(replies) > 0 {
		out.Content.ReplyTo = &replies[0]
	}
	if len(pm.Headers) > 0 {
		out.Content.Headers = map[string]string{}
		for _, h := range pm.Headers {
			out.Content.Headers[h.Name] = h.Value
		}
	}
	for _, a := range pm.Attachments {
		out.Content.Attachments = append(out.Content.Attachments, sparkpostAttachment{Name: a.Name, Type: a.ContentType, Data: a.Content})
	}
	if pm.Tag != "" {
		out.Metadata = map[string]string{"herald_email_id": pm.Tag}
	}
	return out, nil
}

// Send posts the message to SparkPost's /transmissions endpoint. It
// returns the transmission id, which delivery webhooks echo back.
func (p *SparkPost) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := sparkpostRequest(msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("sparkpost encode request: %w", err))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/transmissions", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("sparkpost build request: %w", err))
	}
	p.auth(httpReq)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("sparkpost send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out sparkpostSendResponse
	_ = json.Unmarshal(body, &out)
	detail := strings.TrimSpace(string(body))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", p.classifyError(resp.StatusCode, detail, msg)
	}
	if len(out.Results) == 0 || out.Results[0].ID == "" {
		return "", Transient(fmt.Errorf("sparkpost response carries no transmission id"))
	}
	if len(out.Errors) > 0 {
		return "", Transient(fmt.Errorf("sparkpost send errors: %s", detail))
	}
	return out.Results[0].ID, nil
}

// TestConnection probes the account endpoint with the stored key; no
// mail is sent.
func (p *SparkPost) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.BaseURL+"/account", nil)
	if err != nil {
		return Permanent(fmt.Errorf("sparkpost build request: %w", err))
	}
	p.auth(httpReq)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("sparkpost connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return p.classifyError(resp.StatusCode, strings.TrimSpace(string(body)), Message{})
}

func (p *SparkPost) classifyError(status int, detail string, msg Message) error {
	err := fmt.Errorf("sparkpost %d %s", status, detail)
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

var _ Tester = (*SparkPost)(nil)
