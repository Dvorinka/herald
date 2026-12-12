// SendGrid adapter: outbound via the Mail Send API, events via signed webhooks.
package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	netmail "net/mail"
	"sort"
	"strings"
	"time"
)

// SendGridConfig configures the SendGrid HTTP adapter. BaseURL defaults
// to https://api.sendgrid.com; tests set it to a fake API base without a
// trailing path.
type SendGridConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

type SendGrid struct {
	cfg    SendGridConfig
	client *http.Client
}

const defaultSendGridBaseURL = "https://api.sendgrid.com"

// NewSendGrid builds the adapter. DKIM signing is SendGrid-side: herald
// passes the parsed message through and SendGrid signs with the sender
// domain authentication configured in SendGrid, the same way SES,
// Postmark and Mailgun sign themselves.
func NewSendGrid(cfg SendGridConfig) (*SendGrid, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("sendgrid needs an api key")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultSendGridBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &SendGrid{cfg: cfg, client: client}, nil
}

func (s *SendGrid) Name() string { return "sendgrid" }

type sendgridAddress struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type sendgridPersonalization struct {
	To         []sendgridAddress `json:"to,omitempty"`
	Cc         []sendgridAddress `json:"cc,omitempty"`
	Bcc        []sendgridAddress `json:"bcc,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	CustomArgs map[string]string `json:"custom_args,omitempty"`
}

type sendgridContent struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type sendgridAttachment struct {
	Content     string `json:"content"`
	Filename    string `json:"filename"`
	Type        string `json:"type,omitempty"`
	Disposition string `json:"disposition,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
}

type sendgridSendRequest struct {
	Personalizations []sendgridPersonalization `json:"personalizations"`
	From             sendgridAddress           `json:"from"`
	ReplyTo          *sendgridAddress          `json:"reply_to,omitempty"`
	Subject          string                    `json:"subject"`
	Content          []sendgridContent         `json:"content,omitempty"`
	Headers          map[string]string         `json:"headers,omitempty"`
	Attachments      []sendgridAttachment      `json:"attachments,omitempty"`
}

type sendgridError struct {
	Message string `json:"message"`
}

// Send parses the MIME handed down by the outbox (the one seam every
// provider implements carries Raw, not structured fields) and posts it
// to SendGrid's /v3/mail/send endpoint with Bearer auth. The
// personalization's custom_args carry the herald email id as
// herald_email_id so the Event Webhook can correlate events back to
// the row. SendGrid answers 202 with the message id in the
// X-Message-Id response header and no body.
func (s *SendGrid) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := sendgridRequest(msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("sendgrid encode request: %w", err))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.BaseURL+"/v3/mail/send", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("sendgrid build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("sendgrid send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", s.classifyError(resp.StatusCode, sendgridErrorDetail(body), msg)
	}
	id := strings.TrimSpace(resp.Header.Get("X-Message-Id"))
	if id == "" {
		return "", Transient(fmt.Errorf("sendgrid response carries no X-Message-Id"))
	}
	return id, nil
}

// TestConnection probes GET /v3/scopes with the stored API key; no
// mail is sent.
func (s *SendGrid) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.BaseURL+"/v3/scopes", nil)
	if err != nil {
		return Permanent(fmt.Errorf("sendgrid build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("sendgrid connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return s.classifyError(resp.StatusCode, sendgridErrorDetail(body), Message{})
}

// sendgridErrorDetail flattens SendGrid's error shape
// ({"errors":[{"message":...}]}) into one detail string, falling back
// to the trimmed raw body.
func sendgridErrorDetail(body []byte) string {
	var out struct {
		Errors []sendgridError `json:"errors"`
	}
	if err := json.Unmarshal(body, &out); err == nil && len(out.Errors) > 0 {
		msgs := make([]string, 0, len(out.Errors))
		for _, e := range out.Errors {
			if strings.TrimSpace(e.Message) != "" {
				msgs = append(msgs, e.Message)
			}
		}
		if len(msgs) > 0 {
			return strings.Join(msgs, "; ")
		}
	}
	return strings.TrimSpace(string(body))
}

func (s *SendGrid) classifyError(status int, detail string, msg Message) error {
	err := fmt.Errorf("sendgrid %d %s", status, detail)
	if status == http.StatusTooManyRequests || status >= 500 {
		return Transient(err)
	}
	// A permanent rejection naming one envelope recipient is that
	// recipient's fault, so the outbox can auto-suppress it (the
	// SES/SMTP/Postmark precedent).
	for _, rcpt := range append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...) {
		if detail != "" && strings.Contains(detail, rcpt) {
			return withRecipient(Permanent(err), rcpt)
		}
	}
	return Permanent(err)
}

func sendgridRequest(msg Message) (sendgridSendRequest, error) {
	if len(msg.Raw) == 0 {
		return sendgridSendRequest{}, fmt.Errorf("sendgrid needs a message body")
	}
	parsed, err := netmail.ReadMessage(bytes.NewReader(msg.Raw))
	if err != nil {
		return sendgridSendRequest{}, fmt.Errorf("parse message for sendgrid: %w", err)
	}
	fromHeader := strings.TrimSpace(parsed.Header.Get("From"))
	if fromHeader == "" {
		fromHeader = msg.From
	}
	if len(msg.To)+len(msg.CC)+len(msg.BCC) == 0 {
		return sendgridSendRequest{}, fmt.Errorf("sendgrid needs at least one recipient")
	}
	from, err := parseSendgridAddress(fromHeader)
	if err != nil || from.Email == "" {
		return sendgridSendRequest{}, fmt.Errorf("sendgrid needs a sender address")
	}
	out := sendgridSendRequest{
		From:    from,
		Subject: parsed.Header.Get("Subject"),
	}
	if replyTo := strings.TrimSpace(parsed.Header.Get("Reply-To")); replyTo != "" {
		if addr, err := parseSendgridAddress(replyTo); err == nil && addr.Email != "" {
			out.ReplyTo = &addr
		}
	}
	pers := sendgridPersonalization{
		To:         sendgridAddresses(msg.To),
		Cc:         sendgridAddresses(msg.CC),
		Bcc:        sendgridAddresses(msg.BCC),
		CustomArgs: map[string]string{"herald_email_id": msg.ID},
	}
	out.Personalizations = []sendgridPersonalization{pers}

	// Custom headers ride in the global headers map; controlled
	// headers are the fields above (same drop set as Postmark).
	type kv struct{ k, v string }
	var pairs []kv
	for key, values := range parsed.Header {
		if postmarkDropHeaders[strings.ToLower(key)] {
			continue
		}
		for _, v := range values {
			pairs = append(pairs, kv{key, v})
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return strings.ToLower(pairs[i].k) < strings.ToLower(pairs[j].k) })
	if len(pairs) > 0 {
		out.Headers = map[string]string{}
		for _, p := range pairs {
			out.Headers[p.k] = p.v
		}
	}

	mediaType, params, _ := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if mediaType == "" {
		mediaType = "text/plain"
	}
	rawBody := messageBodyBytes(msg.Raw)
	if strings.HasPrefix(mediaType, "multipart/") {
		if params["boundary"] == "" {
			return sendgridSendRequest{}, fmt.Errorf("multipart message without a boundary")
		}
		if err := collectSendgridParts(&out, multipart.NewReader(bytes.NewReader(rawBody), params["boundary"])); err != nil {
			return sendgridSendRequest{}, err
		}
	} else {
		decoded, err := decodeBytes(rawBody, parsed.Header.Get("Content-Transfer-Encoding"))
		if err != nil {
			return sendgridSendRequest{}, err
		}
		setSendgridPart(&out, mediaType, "", string(decoded), nil)
	}
	// Plain before HTML, as most clients render.
	sort.SliceStable(out.Content, func(i, j int) bool {
		rank := func(c sendgridContent) int {
			if c.Type == "text/plain" {
				return 0
			}
			return 1
		}
		return rank(out.Content[i]) < rank(out.Content[j])
	})
	if len(out.Content) == 0 {
		out.Content = []sendgridContent{{Type: "text/plain", Value: ""}}
	}
	return out, nil
}

func parseSendgridAddress(header string) (sendgridAddress, error) {
	header = strings.TrimSpace(header)
	if parsed, err := netmail.ParseAddress(header); err == nil {
		return sendgridAddress{Email: strings.TrimSpace(parsed.Address), Name: strings.TrimSpace(parsed.Name)}, nil
	}
	return sendgridAddress{Email: header}, nil
}

func sendgridAddresses(addrs []string) []sendgridAddress {
	if len(addrs) == 0 {
		return nil
	}
	out := make([]sendgridAddress, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, sendgridAddress{Email: strings.TrimSpace(a)})
	}
	return out
}

func collectSendgridParts(out *sendgridSendRequest, reader *multipart.Reader) error {
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parse multipart for sendgrid: %w", err)
		}
		mediaType, params, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if mediaType == "" {
			mediaType = "text/plain"
		}
		if strings.HasPrefix(mediaType, "multipart/") {
			if params["boundary"] == "" {
				_, _ = io.Copy(io.Discard, part)
				continue
			}
			if err := collectSendgridParts(out, multipart.NewReader(part, params["boundary"])); err != nil {
				return err
			}
			continue
		}
		raw, err := io.ReadAll(part)
		if err != nil {
			return fmt.Errorf("read part for sendgrid: %w", err)
		}
		decoded, err := decodeBytes(raw, part.Header.Get("Content-Transfer-Encoding"))
		if err != nil {
			return err
		}
		disposition, dispParams, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		filename := dispParams["filename"]
		if filename == "" {
			filename = params["name"]
		}
		setSendgridPart(out, mediaType, filename, string(decoded), &partInfo{disposition: disposition, contentID: strings.Trim(part.Header.Get("Content-ID"), "<>")})
		_ = part.Close()
	}
}

func setSendgridPart(out *sendgridSendRequest, mediaType string, filename, body string, info *partInfo) {
	isAttachment := filename != "" || (info != nil && info.disposition == "attachment")
	switch {
	case !isAttachment && (mediaType == "text/plain" || mediaType == "text/html"):
		for _, c := range out.Content {
			if c.Type == mediaType {
				return
			}
		}
		out.Content = append(out.Content, sendgridContent{Type: mediaType, Value: body})
	case isAttachment || filename != "":
		name := filename
		if name == "" {
			name = "attachment"
		}
		att := sendgridAttachment{
			Filename: name, Type: mediaType, Disposition: "attachment",
			Content: base64.StdEncoding.EncodeToString([]byte(body)),
		}
		if info != nil {
			att.ContentID = info.contentID
		}
		out.Attachments = append(out.Attachments, att)
	default:
		// Inline non-text parts without a filename (for example a
		// nested report) ride as SendGrid inline attachments when
		// they carry a Content-ID, as with Postmark attachments.
		if info != nil && info.contentID != "" {
			out.Attachments = append(out.Attachments, sendgridAttachment{
				Filename: "attachment", Type: mediaType, Disposition: "inline", ContentID: info.contentID,
				Content: base64.StdEncoding.EncodeToString([]byte(body)),
			})
		}
	}
}

var _ Tester = (*SendGrid)(nil)
