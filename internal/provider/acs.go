package provider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	netmail "net/mail"
	"strings"
	"time"
)

// ACSConfig configures the Azure Communication Services email adapter.
// Auth is HMAC-SHA256 signing with the account access key (base64),
// per the ACS REST API: POST {BaseURL}/emails:send?api-version=...
// BaseURL defaults to https://<resource>.communication.azure.com
// shape required by the caller; tests point it at a fake server.
type ACSConfig struct {
	// AccessKey is the account key (base64-encoded). A non-base64 value
	// is used as the raw key bytes.
	AccessKey string
	// SenderAddress overrides the From address (must be a verified ACS
	// sender). Empty derives it from the message From header.
	SenderAddress string
	BaseURL       string
	APIVersion    string // default 2023-03-31
	HTTPClient    *http.Client
	Now           func() time.Time // tests
}

type ACS struct {
	cfg    ACSConfig
	client *http.Client
	key    []byte
}

const defaultACSAPIVersion = "2023-03-31"

func NewACS(cfg ACSConfig) (*ACS, error) {
	if strings.TrimSpace(cfg.AccessKey) == "" {
		return nil, fmt.Errorf("acs needs an access key")
	}
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("acs needs a base URL (the communication resource endpoint)")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.APIVersion == "" {
		cfg.APIVersion = defaultACSAPIVersion
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.AccessKey))
	if err != nil {
		key = []byte(cfg.AccessKey)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &ACS{cfg: cfg, client: client, key: key}, nil
}

func (p *ACS) Name() string { return "acs" }

type acsContact struct {
	Address string `json:"address"`
}

type acsSendRequest struct {
	SenderAddress string `json:"senderAddress"`
	Recipients    struct {
		To  []acsContact `json:"to"`
		Cc  []acsContact `json:"cc,omitempty"`
		Bcc []acsContact `json:"bcc,omitempty"`
	} `json:"recipients"`
	Content struct {
		Subject   string `json:"subject"`
		PlainText string `json:"plainText,omitempty"`
		HTML      string `json:"html,omitempty"`
	} `json:"content"`
}

// acsRequest converts the shared MIME parse into the ACS send shape.
func acsRequest(msg Message, senderOverride string) (acsSendRequest, error) {
	pm, err := postmarkRequest("", msg)
	if err != nil {
		return acsSendRequest{}, err
	}
	parseOne := func(v string) (string, error) {
		addrs, err := netmail.ParseAddressList(strings.TrimSpace(v))
		if err != nil || len(addrs) != 1 {
			return "", fmt.Errorf("need exactly one address in %q", v)
		}
		return addrs[0].Address, nil
	}
	sender := senderOverride
	if sender == "" {
		s, err := parseOne(pm.From)
		if err != nil {
			return acsSendRequest{}, fmt.Errorf("acs sender: %w", err)
		}
		sender = s
	}
	collect := func(v string) ([]acsContact, error) {
		if strings.TrimSpace(v) == "" {
			return nil, nil
		}
		addrs, err := netmail.ParseAddressList(v)
		if err != nil {
			return nil, err
		}
		out := make([]acsContact, 0, len(addrs))
		for _, a := range addrs {
			out = append(out, acsContact{Address: a.Address})
		}
		return out, nil
	}
	// Recipients come strictly from the envelope; never fall back to
	// raw MIME To/Cc headers (postmarkRequest's pm.To/pm.Cc do fall
	// back, so they must not be used here).
	collectEnvelope := func(addrsList []string) ([]acsContact, error) {
		var out []acsContact
		for _, v := range addrsList {
			got, err := collect(v)
			if err != nil {
				return nil, err
			}
			out = append(out, got...)
		}
		return out, nil
	}
	to, err := collectEnvelope(msg.To)
	if err != nil {
		return acsSendRequest{}, err
	}
	cc, err := collectEnvelope(msg.CC)
	if err != nil {
		return acsSendRequest{}, err
	}
	bcc, err := collectEnvelope(msg.BCC)
	if err != nil {
		return acsSendRequest{}, err
	}
	if len(to)+len(cc)+len(bcc) == 0 {
		return acsSendRequest{}, fmt.Errorf("acs needs at least one recipient")
	}
	var req acsSendRequest
	req.SenderAddress = sender
	req.Recipients.To = to
	req.Recipients.Cc = cc
	req.Recipients.Bcc = bcc
	req.Content.Subject = pm.Subject
	req.Content.PlainText = pm.TextBody
	req.Content.HTML = pm.HtmlBody
	return req, nil
}

// signACS computes the HMAC-SHA256 Authorization value for one request.
// stringToSign = METHOD "\n" pathAndQuery "\n" date ";" host ";" contentHashBase64
func (p *ACS) signACS(method, pathAndQuery, host, date string, body []byte) string {
	sum := sha256.Sum256(body)
	contentHash := base64.StdEncoding.EncodeToString(sum[:])
	stringToSign := strings.Join([]string{method, pathAndQuery, date + ";" + host + ";" + contentHash}, "\n")
	mac := hmac.New(sha256.New, p.key)
	mac.Write([]byte(stringToSign))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return "HMAC-SHA256 SignedHeaders=x-ms-date;host;x-ms-content-sha256&Signature=" + sig
}

// Send posts the message to the ACS emails:send endpoint and returns
// the operation id (body id, else the operation-location header).
func (p *ACS) Send(ctx context.Context, msg Message) (string, error) {
	reqBody, err := acsRequest(msg, p.cfg.SenderAddress)
	if err != nil {
		return "", Permanent(err)
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", Permanent(fmt.Errorf("acs encode request: %w", err))
	}
	pathAndQuery := "/emails:send?api-version=" + p.cfg.APIVersion
	fullURL := p.cfg.BaseURL + pathAndQuery
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("acs build request: %w", err))
	}
	date := p.cfg.Now().UTC().Format(http.TimeFormat)
	sum := sha256.Sum256(raw)
	httpReq.Header.Set("x-ms-date", date)
	httpReq.Header.Set("x-ms-content-sha256", base64.StdEncoding.EncodeToString(sum[:]))
	httpReq.Header.Set("Authorization", p.signACS(http.MethodPost, pathAndQuery, httpReq.URL.Host, date, raw))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("acs send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", classifyHTTPError("acs", resp.StatusCode, strings.TrimSpace(string(body)), msg)
	}
	var out struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &out)
	if out.ID != "" {
		return out.ID, nil
	}
	if loc := resp.Header.Get("operation-location"); loc != "" {
		parts := strings.Split(strings.TrimRight(loc, "/"), "/")
		return parts[len(parts)-1], nil
	}
	return "", Transient(fmt.Errorf("acs response carries no operation id"))
}

// No Tester: ACS has no free probe endpoint that authenticates with
// the data-plane key, so reachability is proven at first send rather
// than faked here.
