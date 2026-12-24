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

// CloudflareConfig configures the Cloudflare Email Service adapter.
// BaseURL defaults to the Cloudflare v4 API root; tests point it at a
// fake server. AccountID is the Cloudflare account the API token is
// scoped to.
type CloudflareConfig struct {
	APIToken   string
	AccountID  string
	BaseURL    string
	HTTPClient *http.Client
}

type Cloudflare struct {
	cfg    CloudflareConfig
	client *http.Client
}

const defaultCloudflareBaseURL = "https://api.cloudflare.com/client/v4"

// NewCloudflare builds the adapter. DKIM signing is Cloudflare-side:
// herald sends the structured message and Cloudflare signs with the
// sending domain's DKIM configured there (the cf-bounce._domainkey
// record it manages), the same way Brevo signs itself.
func NewCloudflare(cfg CloudflareConfig) (*Cloudflare, error) {
	if strings.TrimSpace(cfg.APIToken) == "" {
		return nil, fmt.Errorf("cloudflare needs an API token")
	}
	if strings.TrimSpace(cfg.AccountID) == "" {
		return nil, fmt.Errorf("cloudflare needs an account id")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultCloudflareBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Cloudflare{cfg: cfg, client: client}, nil
}

func (p *Cloudflare) Name() string { return "cloudflare" }

type cloudflareAddress struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
}

type cloudflareAttachment struct {
	Content     string `json:"content"`
	Filename    string `json:"filename"`
	Type        string `json:"type,omitempty"`
	Disposition string `json:"disposition,omitempty"`
}

type cloudflareSendRequest struct {
	From        cloudflareAddress      `json:"from"`
	To          []cloudflareAddress    `json:"to"`
	Cc          []cloudflareAddress    `json:"cc,omitempty"`
	Bcc         []cloudflareAddress    `json:"bcc,omitempty"`
	ReplyTo     string                 `json:"reply_to,omitempty"`
	Subject     string                 `json:"subject"`
	HTML        string                 `json:"html,omitempty"`
	Text        string                 `json:"text,omitempty"`
	Headers     map[string]string      `json:"headers,omitempty"`
	Attachments []cloudflareAttachment `json:"attachments,omitempty"`
}

type cloudflareAPIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cloudflareSendResponse struct {
	Success bool                  `json:"success"`
	Errors  []cloudflareAPIError  `json:"errors"`
	Result  *cloudflareSendResult `json:"result"`
}

type cloudflareSendResult struct {
	MessageID            string   `json:"message_id"`
	Delivered            []string `json:"delivered"`
	PermanentBounces     []string `json:"permanent_bounces"`
	Queued               []string `json:"queued"`
	SuppressedRecipients []string `json:"suppressed_recipients"`
}

func cloudflareAddresses(value string) ([]cloudflareAddress, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	addrs, err := netmail.ParseAddressList(value)
	if err != nil {
		return nil, err
	}
	out := make([]cloudflareAddress, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, cloudflareAddress{Address: a.Address, Name: a.Name})
	}
	return out, nil
}

// cloudflareRequest converts the shared MIME parse (the postmarkRequest
// seam every HTTP provider reuses) into Cloudflare's send shape. The
// herald email id rides in the X-Herald-Email-Id custom header (the
// Scaleway/Postmark correlation choice): Cloudflare's own message_id,
// returned in result.message_id, is the primary correlation key for
// events, and the header is a belt-and-braces copy should a forwarder
// surface the sent headers. Cloudflare drops nothing we rely on: the
// header map passes custom headers through.
func cloudflareRequest(msg Message) (cloudflareSendRequest, error) {
	pm, err := postmarkRequest("", msg)
	if err != nil {
		return cloudflareSendRequest{}, err
	}
	sender, err := cloudflareAddresses(pm.From)
	if err != nil || len(sender) != 1 {
		return cloudflareSendRequest{}, fmt.Errorf("cloudflare needs exactly one sender address")
	}
	to, err := cloudflareAddresses(pm.To)
	if err != nil {
		return cloudflareSendRequest{}, fmt.Errorf("cloudflare recipients: %w", err)
	}
	if len(to) == 0 {
		return cloudflareSendRequest{}, fmt.Errorf("cloudflare needs at least one recipient")
	}
	cc, err := cloudflareAddresses(pm.Cc)
	if err != nil {
		return cloudflareSendRequest{}, fmt.Errorf("cloudflare cc: %w", err)
	}
	bcc, err := cloudflareAddresses(pm.Bcc)
	if err != nil {
		return cloudflareSendRequest{}, fmt.Errorf("cloudflare bcc: %w", err)
	}
	out := cloudflareSendRequest{
		From: sender[0], To: to, Cc: cc, Bcc: bcc,
		Subject: pm.Subject, HTML: pm.HtmlBody, Text: pm.TextBody,
	}
	if replies, err := cloudflareAddresses(pm.ReplyTo); err == nil && len(replies) > 0 {
		out.ReplyTo = replies[0].Address
	}
	out.Headers = map[string]string{}
	for _, h := range pm.Headers {
		out.Headers[h.Name] = h.Value
	}
	if msg.ID != "" {
		out.Headers["X-Herald-Email-Id"] = msg.ID
	}
	if len(out.Headers) == 0 {
		out.Headers = nil
	}
	for _, a := range pm.Attachments {
		out.Attachments = append(out.Attachments, cloudflareAttachment{
			Content: a.Content, Filename: a.Name, Type: a.ContentType, Disposition: "attachment",
		})
	}
	return out, nil
}

// Send posts the message to Cloudflare's Email Sending REST API
// (POST /accounts/{account_id}/email/sending/send). It returns
// result.message_id, which delivery events echo back as messageId.
func (p *Cloudflare) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := cloudflareRequest(msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("cloudflare encode request: %w", err))
	}
	url := p.cfg.BaseURL + "/accounts/" + p.cfg.AccountID + "/email/sending/send"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("cloudflare build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIToken)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("cloudflare send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out cloudflareSendResponse
	_ = json.Unmarshal(body, &out)
	detail := cloudflareErrorDetail(out.Errors)
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !out.Success {
		return "", p.classifyError(resp.StatusCode, detail, out.Errors, msg)
	}
	// A 2xx can still report every recipient permanently bounced or
	// suppressed (result.permanent_bounces / suppressed_recipients):
	// with nobody delivered or queued there is nothing to correlate an
	// event to, so fail permanently naming that recipient.
	if out.Result != nil && len(out.Result.Delivered) == 0 && len(out.Result.Queued) == 0 {
		if len(out.Result.PermanentBounces) > 0 {
			err := fmt.Errorf("cloudflare permanent bounce for %s", out.Result.PermanentBounces[0])
			return "", withRecipient(Permanent(err), out.Result.PermanentBounces[0])
		}
		if len(out.Result.SuppressedRecipients) > 0 {
			err := fmt.Errorf("cloudflare suppressed recipient %s", out.Result.SuppressedRecipients[0])
			return "", withRecipient(Permanent(err), out.Result.SuppressedRecipients[0])
		}
	}
	if out.Result == nil || out.Result.MessageID == "" {
		return "", Transient(fmt.Errorf("cloudflare response carries no message_id"))
	}
	return out.Result.MessageID, nil
}

// TestConnection verifies the stored token with Cloudflare. Account-owned
// tokens verify under /accounts/{account_id}/tokens/verify; user-owned tokens
// use /user/tokens/verify, so the second is tried when the first rejects the
// token. Cloudflare has no account-scoped whoami a send-only token can rely
// on, so this validates the token itself, not the account's Email Sending
// entitlement.
func (p *Cloudflare) TestConnection(ctx context.Context) error {
	accountErr := p.verifyToken(ctx, p.cfg.BaseURL+"/accounts/"+p.cfg.AccountID+"/tokens/verify")
	if accountErr == nil {
		return nil
	}
	if userErr := p.verifyToken(ctx, p.cfg.BaseURL+"/user/tokens/verify"); userErr == nil {
		return nil
	} else if IsTransient(accountErr) && IsTransient(userErr) {
		return accountErr
	} else {
		return userErr
	}
}

func (p *Cloudflare) verifyToken(ctx context.Context, url string) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Permanent(fmt.Errorf("cloudflare build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIToken)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("cloudflare connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var out cloudflareSendResponse
	_ = json.Unmarshal(body, &out)
	detail := cloudflareErrorDetail(out.Errors)
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	return p.classifyError(resp.StatusCode, detail, out.Errors, Message{})
}

func cloudflareErrorDetail(errs []cloudflareAPIError) string {
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		if e.Message != "" {
			parts = append(parts, fmt.Sprintf("%d %s", e.Code, e.Message))
		}
	}
	return strings.Join(parts, "; ")
}

func (p *Cloudflare) classifyError(status int, detail string, apiErrs []cloudflareAPIError, msg Message) error {
	err := fmt.Errorf("cloudflare %d %s", status, detail)
	// 409 is sending_not_ready (setup still in progress, nothing was
	// sent) — retry, don't fail the message. 429/5xx are transient.
	if status == http.StatusTooManyRequests || status == http.StatusConflict || status >= 500 {
		return Transient(err)
	}
	for _, e := range apiErrs {
		if e.Code == 10004 || e.Code == 10206 || e.Code == 10002 || e.Code == 10100 {
			return Transient(err)
		}
	}
	for _, rcpt := range append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...) {
		if detail != "" && strings.Contains(detail, rcpt) {
			return withRecipient(Permanent(err), rcpt)
		}
	}
	return Permanent(err)
}

var _ Tester = (*Cloudflare)(nil)
