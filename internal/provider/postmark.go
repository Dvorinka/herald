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
	"mime/quotedprintable"
	"net/http"
	netmail "net/mail"
	"strings"
	"time"
)

// PostmarkConfig configures the Postmark HTTP adapter. BaseURL defaults to
// the US Postmark API; tests and EU accounts set it to the API base
// (for example https://api.eu.postmarkapp.com) without a trailing path.
type PostmarkConfig struct {
	ServerToken   string
	MessageStream string
	BaseURL       string
	HTTPClient    *http.Client
}

type Postmark struct {
	cfg    PostmarkConfig
	client *http.Client
}

const defaultPostmarkBaseURL = "https://api.postmarkapp.com"

// NewPostmark builds the adapter. DKIM signing is Postmark-side: herald
// passes the parsed message through and Postmark signs with the sender
// domain's DKIM configured in Postmark, the same way SES signs itself.
func NewPostmark(cfg PostmarkConfig) (*Postmark, error) {
	if strings.TrimSpace(cfg.ServerToken) == "" {
		return nil, fmt.Errorf("postmark needs a server token")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultPostmarkBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Postmark{cfg: cfg, client: client}, nil
}

func (p *Postmark) Name() string { return "postmark" }

type postmarkHeader struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

type postmarkAttachment struct {
	Name        string `json:"Name"`
	ContentType string `json:"ContentType,omitempty"`
	Content     string `json:"Content"`
	ContentID   string `json:"ContentID,omitempty"`
}

type postmarkSendRequest struct {
	From          string               `json:"From"`
	To            string               `json:"To,omitempty"`
	Cc            string               `json:"Cc,omitempty"`
	Bcc           string               `json:"Bcc,omitempty"`
	Subject       string               `json:"Subject"`
	Tag           string               `json:"Tag,omitempty"`
	HtmlBody      string               `json:"HtmlBody,omitempty"`
	TextBody      string               `json:"TextBody,omitempty"`
	ReplyTo       string               `json:"ReplyTo,omitempty"`
	Headers       []postmarkHeader     `json:"Headers,omitempty"`
	MessageStream string               `json:"MessageStream,omitempty"`
	Attachments   []postmarkAttachment `json:"Attachments,omitempty"`
}

type postmarkSendResponse struct {
	MessageID string `json:"MessageID"`
	ErrorCode int    `json:"ErrorCode"`
	Message   string `json:"Message"`
}

// Send parses the MIME handed down by the outbox (the one seam every
// provider implements carries Raw, not structured fields) and posts it to
// Postmark's /email endpoint. Tag carries the herald email id so the
// delivery webhook can correlate events back to the row.
func (p *Postmark) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := postmarkRequest(p.cfg.MessageStream, msg)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("postmark encode request: %w", err))
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/email", bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("postmark build request: %w", err))
	}
	httpReq.Header.Set("X-Postmark-Server-Token", p.cfg.ServerToken)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("postmark send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out postmarkSendResponse
	_ = json.Unmarshal(body, &out)
	detail := out.Message
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", p.classifyError(resp.StatusCode, detail, msg)
	}
	if out.ErrorCode != 0 {
		err := fmt.Errorf("postmark %d %s", out.ErrorCode, detail)
		if out.ErrorCode == 429 || out.ErrorCode >= 500 {
			return "", Transient(err)
		}
		return "", p.classifyError(http.StatusUnprocessableEntity, detail, msg)
	}
	if out.MessageID == "" {
		return "", Transient(fmt.Errorf("postmark response carries no MessageID"))
	}
	return out.MessageID, nil
}

// TestConnection probes GET /server with the stored token; no mail is sent.
func (p *Postmark) TestConnection(ctx context.Context) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.BaseURL+"/server", nil)
	if err != nil {
		return Permanent(fmt.Errorf("postmark build request: %w", err))
	}
	httpReq.Header.Set("X-Postmark-Server-Token", p.cfg.ServerToken)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("postmark connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return p.classifyError(resp.StatusCode, strings.TrimSpace(string(body)), Message{})
}

func (p *Postmark) classifyError(status int, detail string, msg Message) error {
	err := fmt.Errorf("postmark %d %s", status, detail)
	if status == http.StatusTooManyRequests || status >= 500 {
		return Transient(err)
	}
	// A permanent rejection naming one envelope recipient is that
	// recipient's fault, so the outbox can auto-suppress it (the SES/SMTP
	// precedent).
	for _, rcpt := range append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...) {
		if detail != "" && strings.Contains(detail, rcpt) {
			return withRecipient(Permanent(err), rcpt)
		}
	}
	return Permanent(err)
}

var postmarkDropHeaders = map[string]bool{
	"from": true, "to": true, "cc": true, "bcc": true, "subject": true, "date": true,
	"message-id": true, "reply-to": true, "mime-version": true, "content-type": true,
	"content-transfer-encoding": true, "dkim-signature": true, "content-disposition": true,
}

func postmarkRequest(messageStream string, msg Message) (postmarkSendRequest, error) {
	if len(msg.Raw) == 0 {
		return postmarkSendRequest{}, fmt.Errorf("postmark needs a message body")
	}
	parsed, err := netmail.ReadMessage(bytes.NewReader(msg.Raw))
	if err != nil {
		return postmarkSendRequest{}, fmt.Errorf("parse message for postmark: %w", err)
	}
	out := postmarkSendRequest{
		From:          strings.TrimSpace(parsed.Header.Get("From")),
		To:            strings.Join(msg.To, ", "),
		Cc:            strings.Join(msg.CC, ", "),
		Bcc:           strings.Join(msg.BCC, ", "),
		Subject:       parsed.Header.Get("Subject"),
		Tag:           msg.ID,
		ReplyTo:       strings.TrimSpace(parsed.Header.Get("Reply-To")),
		MessageStream: strings.TrimSpace(messageStream),
	}
	if out.From == "" {
		out.From = msg.From
	}
	if out.To == "" {
		out.To = strings.TrimSpace(parsed.Header.Get("To"))
	}
	if out.Cc == "" {
		out.Cc = strings.TrimSpace(parsed.Header.Get("Cc"))
	}
	if len(msg.To)+len(msg.CC)+len(msg.BCC) == 0 {
		return postmarkSendRequest{}, fmt.Errorf("postmark needs at least one recipient")
	}
	if out.From == "" {
		return postmarkSendRequest{}, fmt.Errorf("postmark needs a sender")
	}
	for key, values := range parsed.Header {
		if postmarkDropHeaders[strings.ToLower(key)] {
			continue
		}
		for _, v := range values {
			out.Headers = append(out.Headers, postmarkHeader{Name: key, Value: v})
		}
	}
	// Deterministic order for repeatable requests and tests.
	for i := 0; i < len(out.Headers); i++ {
		for j := i + 1; j < len(out.Headers); j++ {
			if strings.ToLower(out.Headers[j].Name) < strings.ToLower(out.Headers[i].Name) {
				out.Headers[i], out.Headers[j] = out.Headers[j], out.Headers[i]
			}
		}
	}

	mediaType, params, _ := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if mediaType == "" {
		mediaType = "text/plain"
	}
	// ReadMessage consumed the headers; the body bytes follow them.
	rawBody := messageBodyBytes(msg.Raw)
	if strings.HasPrefix(mediaType, "multipart/") {
		if params["boundary"] == "" {
			return postmarkSendRequest{}, fmt.Errorf("multipart message without a boundary")
		}
		if err := collectParts(&out, multipart.NewReader(bytes.NewReader(rawBody), params["boundary"])); err != nil {
			return postmarkSendRequest{}, err
		}
	} else {
		decoded, err := decodeBytes(rawBody, parsed.Header.Get("Content-Transfer-Encoding"))
		if err != nil {
			return postmarkSendRequest{}, err
		}
		setTextPart(&out, mediaType, params, "", string(decoded), nil)
	}
	return out, nil
}

func messageBodyBytes(raw []byte) []byte {
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		return raw[i+4:]
	}
	if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		return raw[i+2:]
	}
	return raw
}

func collectParts(out *postmarkSendRequest, reader *multipart.Reader) error {
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parse multipart for postmark: %w", err)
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
			if err := collectParts(out, multipart.NewReader(part, params["boundary"])); err != nil {
				return err
			}
			continue
		}
		raw, err := io.ReadAll(part)
		if err != nil {
			return fmt.Errorf("read part for postmark: %w", err)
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
		setTextPart(out, mediaType, params, filename, string(decoded), &partInfo{disposition: disposition, contentID: strings.Trim(part.Header.Get("Content-ID"), "<>")})
		_ = part.Close()
	}
}

type partInfo struct {
	disposition string
	contentID   string
}

func setTextPart(out *postmarkSendRequest, mediaType string, params map[string]string, filename, body string, info *partInfo) {
	isAttachment := filename != "" || (info != nil && info.disposition == "attachment")
	switch {
	case !isAttachment && mediaType == "text/html" && out.HtmlBody == "":
		out.HtmlBody = body
	case !isAttachment && mediaType == "text/plain" && out.TextBody == "":
		out.TextBody = body
	case isAttachment || filename != "":
		name := filename
		if name == "" {
			name = "attachment"
		}
		att := postmarkAttachment{Name: name, ContentType: mediaType, Content: base64.StdEncoding.EncodeToString([]byte(body))}
		if info != nil {
			att.ContentID = info.contentID
		}
		out.Attachments = append(out.Attachments, att)
	default:
		// Inline non-text parts without a filename (for example a nested
		// report) are not representable as Postmark attachments here.
		if info != nil && info.contentID != "" {
			out.Attachments = append(out.Attachments, postmarkAttachment{
				Name: "attachment", ContentType: mediaType,
				Content: base64.StdEncoding.EncodeToString([]byte(body)), ContentID: info.contentID,
			})
		}
	}
}

func decodeBytes(raw []byte, encoding string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		cleaned := strings.Join(strings.Fields(string(raw)), "")
		out := make([]byte, base64.StdEncoding.DecodedLen(len(cleaned)))
		n, err := base64.StdEncoding.Decode(out, []byte(cleaned))
		if err != nil {
			// Tolerate a truncated final group in forwarded mail by
			// falling back to the raw reader's best effort.
			dec := base64.NewDecoder(base64.StdEncoding, bytes.NewReader(raw))
			got, rerr := io.ReadAll(dec)
			if rerr != nil {
				return nil, fmt.Errorf("decode base64 part for postmark: %w", err)
			}
			return got, nil
		}
		return out[:n], nil
	case "quoted-printable":
		out, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(raw)))
		if err != nil {
			return nil, fmt.Errorf("decode quoted-printable part for postmark: %w", err)
		}
		return out, nil
	default:
		return raw, nil
	}
}

// Tester is implemented by providers that can probe their transport
// without sending mail (the providers screen test-connection action).
type Tester interface {
	TestConnection(ctx context.Context) error
}

var _ Tester = (*Postmark)(nil)
