package provider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"

	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// SESv2Config configures the Amazon SES v2 HTTP adapter. Unlike the
// `ses` type (the SES SMTP interface), this calls the SES v2
// SendEmail API directly with SigV4-signed requests and the raw MIME
// message, so no SMTP credential derivation is involved. BaseURL is
// an optional override (test fake); the default is the regional SES
// endpoint.
type SESv2Config struct {
	Region          string
	AccessKeyID     string
	SecretAccessKey string
	BaseURL         string
	HTTPClient      *http.Client
	Now             func() time.Time
}

type SESv2 struct {
	cfg    SESv2Config
	client *http.Client
}

func NewSESv2(cfg SESv2Config) (*SESv2, error) {
	if strings.TrimSpace(cfg.Region) == "" || strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return nil, fmt.Errorf("sesv2 needs region, access_key_id and secret_access_key")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://email." + cfg.Region + ".amazonaws.com"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &SESv2{cfg: cfg, client: client}, nil
}

func (p *SESv2) Name() string { return "sesv2" }

type sesv2SendRequest struct {
	FromEmailAddress string `json:"FromEmailAddress"`
	Destination      struct {
		ToAddresses  []string `json:"ToAddresses,omitempty"`
		CcAddresses  []string `json:"CcAddresses,omitempty"`
		BccAddresses []string `json:"BccAddresses,omitempty"`
	} `json:"Destination"`
	Content struct {
		Raw struct {
			Data string `json:"Data"`
		} `json:"Raw"`
	} `json:"Content"`
	EmailTags []struct {
		Name  string `json:"Name"`
		Value string `json:"Value"`
	} `json:"EmailTags,omitempty"`
}

type sesv2Error struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
	Code    string `json:"code"`
}

func (p *SESv2) Send(ctx context.Context, msg Message) (string, error) {
	if len(msg.Raw) == 0 {
		return "", Permanent(fmt.Errorf("sesv2 needs the raw MIME message"))
	}
	if strings.TrimSpace(msg.From) == "" {
		return "", Permanent(fmt.Errorf("sesv2 needs a sender address"))
	}
	var req sesv2SendRequest
	req.FromEmailAddress = msg.From
	req.Destination.ToAddresses = msg.To
	req.Destination.CcAddresses = msg.CC
	req.Destination.BccAddresses = msg.BCC
	req.Content.Raw.Data = base64.StdEncoding.EncodeToString(msg.Raw)
	if msg.ID != "" {
		req.EmailTags = []struct {
			Name  string `json:"Name"`
			Value string `json:"Value"`
		}{{Name: "herald-email-id", Value: msg.ID}}
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return "", Permanent(fmt.Errorf("sesv2 encode request: %w", err))
	}
	body, status, err := p.do(ctx, http.MethodPost, "/v2/email/outbound-emails", raw)
	if err != nil {
		return "", err
	}
	var out struct {
		MessageID string `json:"MessageId"`
	}
	_ = json.Unmarshal(body, &out)
	if status < 200 || status >= 300 {
		return "", p.classifyError(status, body, msg)
	}
	if out.MessageID == "" {
		return "", Transient(fmt.Errorf("sesv2 response carries no MessageId"))
	}
	return out.MessageID, nil
}

func (p *SESv2) TestConnection(ctx context.Context) error {
	body, status, err := p.do(ctx, http.MethodGet, "/v2/email/account-sending-enabled", nil)
	if err != nil {
		return err
	}
	if status >= 200 && status < 300 {
		return nil
	}
	return p.classifyError(status, body, Message{})
}

func (p *SESv2) do(ctx context.Context, method, path string, payload []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, p.cfg.BaseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, Permanent(fmt.Errorf("sesv2 build request: %w", err))
	}
	p.sign(req, payload)
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, Transient(fmt.Errorf("sesv2 send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return body, resp.StatusCode, nil
}

// sign applies SigV4 (service "ses") over host, x-amz-content-sha256
// and x-amz-date.
func (p *SESv2) sign(req *http.Request, payload []byte) {
	p.signAWS(req, payload, "ses", "application/json")
}

// signAWS signs a request with SigV4 for one service. CloudWatch monitoring
// reuses the provider's IAM principal with service "monitoring".
func (p *SESv2) signAWS(req *http.Request, payload []byte, service, contentType string) {
	now := p.cfg.Now().UTC()
	payloadHash := sha256.Sum256(payload)
	payloadHashHex := hex.EncodeToString(payloadHash[:])
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	req.Header.Set("X-Amz-Content-Sha256", payloadHashHex)

	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHashHex,
		"x-amz-date":           req.Header.Get("X-Amz-Date"),
	}
	names := make([]string, 0, len(headers))
	for n := range headers {
		names = append(names, n)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, n := range names {
		fmt.Fprintf(&canonHeaders, "%s:%s\n", n, strings.TrimSpace(headers[n]))
	}
	signedHeaders := strings.Join(names, ";")
	canonURI := req.URL.EscapedPath()
	if canonURI == "" {
		canonURI = "/"
	}
	canonical := strings.Join([]string{methodOr(req), canonURI, req.URL.RawQuery, canonHeaders.String(), signedHeaders, payloadHashHex}, "\n")
	dateStamp := now.Format("20060102")
	scope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, p.cfg.Region, service)
	canonHash := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + now.Format("20060102T150405Z") + "\n" + scope + "\n" + hex.EncodeToString(canonHash[:])
	signature := hex.EncodeToString(hmacChainForService(p.cfg.SecretAccessKey, dateStamp, p.cfg.Region, service, toSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", p.cfg.AccessKeyID, scope, signedHeaders, signature))
}

func methodOr(req *http.Request) string {
	if req.Method == "" {
		return http.MethodGet
	}
	return req.Method
}

func hmacChainForService(secret, date, region, service, toSign string) []byte {
	h := func(key []byte, data string) []byte {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(data))
		return m.Sum(nil)
	}
	kDate := h([]byte("AWS4"+secret), date)
	kRegion := h(kDate, region)
	kService := h(kRegion, service)
	kSigning := h(kService, "aws4_request")
	return h(kSigning, toSign)
}

func (p *SESv2) classifyError(status int, body []byte, msg Message) error {
	var e sesv2Error
	_ = json.Unmarshal(body, &e)
	detail := e.Message
	if detail == "" {
		detail = strings.TrimSpace(string(body))
	}
	if e.Type != "" {
		parts := strings.Split(e.Type, "#")
		detail = parts[len(parts)-1] + ": " + detail
	}
	err := fmt.Errorf("sesv2 %d %s", status, detail)
	lower := strings.ToLower(detail)
	if status == http.StatusTooManyRequests || status >= 500 || strings.Contains(lower, "throttl") {
		return Transient(err)
	}
	for _, rcpt := range append(append(append([]string{}, msg.To...), msg.CC...), msg.BCC...) {
		if rcpt != "" && strings.Contains(detail, rcpt) {
			return withRecipient(Permanent(err), rcpt)
		}
	}
	return Permanent(err)
}

var _ Tester = (*SESv2)(nil)
