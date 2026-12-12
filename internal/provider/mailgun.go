package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	netmail "net/mail"
	"net/textproto"
	"net/url"
	"sort"
	"strings"
	"time"
)

// MailgunConfig configures the Mailgun HTTP adapter. BaseURL defaults to
// the US Mailgun API; EU accounts and tests set it to the API base
// (for example https://api.eu.mailgun.net) without a trailing path.
// Domain is the Mailgun sending domain in the /v3/{domain}/messages
// path; empty derives it from the sender address, which is the domain
// Mailgun verifies and signs for.
type MailgunConfig struct {
	APIKey     string
	Domain     string
	BaseURL    string
	HTTPClient *http.Client
}

type Mailgun struct {
	cfg    MailgunConfig
	client *http.Client
}

const defaultMailgunBaseURL = "https://api.mailgun.net"

// NewMailgun builds the adapter. DKIM signing is Mailgun-side: herald
// never adds a signature for Mailgun domains (the SES/Postmark rule).
func NewMailgun(cfg MailgunConfig) (*Mailgun, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("mailgun needs an api key")
	}
	cfg.Domain = strings.TrimSpace(cfg.Domain)
	if strings.ContainsAny(cfg.Domain, " \t\r\n/") {
		return nil, fmt.Errorf("mailgun domain %q is not a domain name", cfg.Domain)
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultMailgunBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Mailgun{cfg: cfg, client: client}, nil
}

func (m *Mailgun) Name() string { return "mailgun" }

type mailgunAttachment struct {
	name        string
	contentType string
	body        []byte
	contentID   string
	inline      bool
}

type mailgunRequest struct {
	from        string
	subject     string
	replyTo     string
	text        string
	html        string
	headers     [][2]string
	attachments []mailgunAttachment
}

// Send parses the MIME handed down by the outbox (the one seam every
// provider implements carries Raw, not structured fields) and posts it
// to Mailgun's /v3/{domain}/messages endpoint with HTTP Basic auth
// ("api" user, API key password). o:tag and the herald_email_id user
// variable both carry the herald email id so the event webhook can
// correlate events back to the row.
func (m *Mailgun) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, domain, err := mailgunRequestFor(m.cfg.Domain, msg)
	if err != nil {
		return "", Permanent(err)
	}
	// Attachments are multipart-only; everything else is a plain form.
	var body io.Reader
	var contentType string
	if len(reqBody.attachments) == 0 {
		form := m.formValues(msg, reqBody)
		body = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	} else {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		writeFormFields(mw, m.formValues(msg, reqBody))
		for _, att := range reqBody.attachments {
			field := "attachment"
			if att.inline {
				field = "inline"
			}
			header := textproto.MIMEHeader{}
			header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, field, strings.ReplaceAll(att.name, `"`, "")))
			if att.contentType != "" {
				header.Set("Content-Type", att.contentType)
			}
			part, err := mw.CreatePart(header)
			if err != nil {
				return "", Permanent(fmt.Errorf("mailgun encode request: %w", err))
			}
			if _, err := part.Write(att.body); err != nil {
				return "", Permanent(fmt.Errorf("mailgun encode request: %w", err))
			}
		}
		if err := mw.Close(); err != nil {
			return "", Permanent(fmt.Errorf("mailgun encode request: %w", err))
		}
		body = &buf
		contentType = mw.FormDataContentType()
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, m.cfg.BaseURL+"/v3/"+url.PathEscape(domain)+"/messages", body)
	if err != nil {
		return "", Permanent(fmt.Errorf("mailgun build request: %w", err))
	}
	httpReq.SetBasicAuth("api", m.cfg.APIKey)
	httpReq.Header.Set("Content-Type", contentType)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := m.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("mailgun send: %w", err))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		ID      string `json:"id"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &out)
	detail := out.Message
	if detail == "" {
		detail = strings.TrimSpace(string(raw))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", m.classifyError(resp.StatusCode, detail, msg)
	}
	id := strings.TrimSpace(out.ID)
	id = strings.TrimSuffix(strings.TrimPrefix(id, "<"), ">")
	if id == "" {
		return "", Transient(fmt.Errorf("mailgun response carries no id"))
	}
	return id, nil
}

func (m *Mailgun) formValues(msg Message, req mailgunRequest) url.Values {
	form := url.Values{}
	form.Set("from", req.from)
	if to := strings.Join(msg.To, ", "); to != "" {
		form.Set("to", to)
	}
	if cc := strings.Join(msg.CC, ", "); cc != "" {
		form.Set("cc", cc)
	}
	if bcc := strings.Join(msg.BCC, ", "); bcc != "" {
		form.Set("bcc", bcc)
	}
	form.Set("subject", req.subject)
	if req.text != "" {
		form.Set("text", req.text)
	}
	if req.html != "" {
		form.Set("html", req.html)
	}
	if req.replyTo != "" {
		form.Set("reply-to", req.replyTo)
	}
	form.Set("o:tag", msg.ID)
	form.Set("v:herald_email_id", msg.ID)
	for _, h := range req.headers {
		form.Add("h:"+h[0], h[1])
	}
	return form
}

func writeFormFields(mw *multipart.Writer, form url.Values) {
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range form[k] {
			_ = mw.WriteField(k, v)
		}
	}
}

// TestConnection probes the domains endpoint with the stored API key
// (the configured domain's record, or the domain list when none is
// configured); no mail is sent.
func (m *Mailgun) TestConnection(ctx context.Context) error {
	path := "/v3/domains"
	if m.cfg.Domain != "" {
		path += "/" + url.PathEscape(m.cfg.Domain)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, m.cfg.BaseURL+path, nil)
	if err != nil {
		return Permanent(fmt.Errorf("mailgun build request: %w", err))
	}
	httpReq.SetBasicAuth("api", m.cfg.APIKey)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := m.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("mailgun connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var out struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &out)
	detail := out.Message
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	return m.classifyError(resp.StatusCode, detail, Message{})
}

func (m *Mailgun) classifyError(status int, detail string, msg Message) error {
	err := fmt.Errorf("mailgun %d %s", status, detail)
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

// mailgunRequestFor parses the MIME as the Postmark adapter does and
// resolves the sending domain: the configured domain when set, else
// the From address's domain (the Mailgun-verified domain herald sends
// from).
func mailgunRequestFor(configuredDomain string, msg Message) (mailgunRequest, string, error) {
	if len(msg.Raw) == 0 {
		return mailgunRequest{}, "", fmt.Errorf("mailgun needs a message body")
	}
	parsed, err := netmail.ReadMessage(bytes.NewReader(msg.Raw))
	if err != nil {
		return mailgunRequest{}, "", fmt.Errorf("parse message for mailgun: %w", err)
	}
	out := mailgunRequest{
		from:    strings.TrimSpace(parsed.Header.Get("From")),
		subject: parsed.Header.Get("Subject"),
		replyTo: strings.TrimSpace(parsed.Header.Get("Reply-To")),
	}
	if out.from == "" {
		out.from = msg.From
	}
	if len(msg.To)+len(msg.CC)+len(msg.BCC) == 0 {
		return mailgunRequest{}, "", fmt.Errorf("mailgun needs at least one recipient")
	}
	if out.from == "" {
		return mailgunRequest{}, "", fmt.Errorf("mailgun needs a sender")
	}
	domain := strings.TrimSpace(configuredDomain)
	if domain == "" {
		domain = senderDomain(out.from)
	}
	if domain == "" {
		domain = senderDomain(msg.From)
	}
	if domain == "" {
		return mailgunRequest{}, "", fmt.Errorf("mailgun needs a sending domain (set the provider domain or a sender address with one)")
	}
	// Custom headers ride as h: fields; controlled headers are the
	// form fields above (same drop set as Postmark).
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
	for _, p := range pairs {
		out.headers = append(out.headers, [2]string{p.k, p.v})
	}

	mediaType, params, _ := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if mediaType == "" {
		mediaType = "text/plain"
	}
	rawBody := messageBodyBytes(msg.Raw)
	if strings.HasPrefix(mediaType, "multipart/") {
		if params["boundary"] == "" {
			return mailgunRequest{}, "", fmt.Errorf("multipart message without a boundary")
		}
		if err := collectMailgunParts(&out, multipart.NewReader(bytes.NewReader(rawBody), params["boundary"])); err != nil {
			return mailgunRequest{}, "", err
		}
	} else {
		decoded, err := decodeBytes(rawBody, parsed.Header.Get("Content-Transfer-Encoding"))
		if err != nil {
			return mailgunRequest{}, "", err
		}
		setMailgunPart(&out, mediaType, "", string(decoded), nil)
	}
	return out, domain, nil
}

func senderDomain(from string) string {
	addr := from
	if parsed, err := netmail.ParseAddress(from); err == nil {
		addr = parsed.Address
	}
	at := strings.LastIndex(addr, "@")
	if at < 0 || at == len(addr)-1 {
		return ""
	}
	return strings.TrimSpace(strings.Trim(addr[at+1:], "> "))
}

func collectMailgunParts(out *mailgunRequest, reader *multipart.Reader) error {
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parse multipart for mailgun: %w", err)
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
			if err := collectMailgunParts(out, multipart.NewReader(part, params["boundary"])); err != nil {
				return err
			}
			continue
		}
		raw, err := io.ReadAll(part)
		if err != nil {
			return fmt.Errorf("read part for mailgun: %w", err)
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
		setMailgunPart(out, mediaType, filename, string(decoded), &partInfo{disposition: disposition, contentID: strings.Trim(part.Header.Get("Content-ID"), "<>")})
		_ = part.Close()
	}
}

func setMailgunPart(out *mailgunRequest, mediaType, filename, body string, info *partInfo) {
	isAttachment := filename != "" || (info != nil && info.disposition == "attachment")
	switch {
	case !isAttachment && mediaType == "text/html" && out.html == "":
		out.html = body
	case !isAttachment && mediaType == "text/plain" && out.text == "":
		out.text = body
	case isAttachment || filename != "":
		name := filename
		if name == "" {
			name = "attachment"
		}
		out.attachments = append(out.attachments, mailgunAttachment{name: name, contentType: mediaType, body: []byte(body)})
	default:
		// Inline non-text parts without a filename (for example a
		// nested report) ride as Mailgun inline parts when they
		// carry a Content-ID, as with Postmark attachments.
		if info != nil && info.contentID != "" {
			out.attachments = append(out.attachments, mailgunAttachment{name: "attachment", contentType: mediaType, body: []byte(body), contentID: info.contentID, inline: true})
		}
	}
}

var _ Tester = (*Mailgun)(nil)
