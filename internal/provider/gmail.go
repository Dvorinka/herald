package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// GmailConfig configures the Gmail API adapter. Auth is a Bearer token
// from TokenSource or a static AccessToken. BaseURL defaults to
// https://gmail.googleapis.com; tests point it at a fake server.
type GmailConfig struct {
	User        string // default "me"
	AccessToken string
	TokenSource func(ctx context.Context) (string, error)
	BaseURL     string
	HTTPClient  *http.Client
}

type Gmail struct {
	cfg    GmailConfig
	client *http.Client
}

const defaultGmailBaseURL = "https://gmail.googleapis.com"

func NewGmail(cfg GmailConfig) (*Gmail, error) {
	if cfg.TokenSource == nil && strings.TrimSpace(cfg.AccessToken) == "" {
		return nil, fmt.Errorf("gmail needs an access token or token source")
	}
	if cfg.User == "" {
		cfg.User = "me"
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultGmailBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Gmail{cfg: cfg, client: client}, nil
}

func (p *Gmail) Name() string { return "gmail" }

func (p *Gmail) token(ctx context.Context) (string, error) {
	if p.cfg.TokenSource != nil {
		return p.cfg.TokenSource(ctx)
	}
	return p.cfg.AccessToken, nil
}

type gmailSendRequest struct {
	Raw string `json:"raw"`
}

type gmailSendResponse struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// Send posts {"raw": base64url(envelope-rewritten MIME)} to the
// users.messages.send endpoint and returns the Gmail message id.
func (p *Gmail) Send(ctx context.Context, msg Message) (string, error) {
	rewritten, err := rewriteEnvelopeMIME(msg)
	if err != nil {
		return "", Permanent(err)
	}
	token, err := p.token(ctx)
	if err != nil {
		return "", Permanent(fmt.Errorf("gmail token: %w", err))
	}
	rawReq, _ := json.Marshal(gmailSendRequest{Raw: base64.RawURLEncoding.EncodeToString(rewritten)})
	u := p.cfg.BaseURL + "/gmail/v1/users/" + url.PathEscape(p.cfg.User) + "/messages/send"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(rawReq))
	if err != nil {
		return "", Permanent(fmt.Errorf("gmail build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("gmail send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", classifyHTTPError("gmail", resp.StatusCode, strings.TrimSpace(string(body)), msg)
	}
	var out gmailSendResponse
	_ = json.Unmarshal(body, &out)
	if out.ID == "" {
		return "", Transient(fmt.Errorf("gmail response carries no id"))
	}
	return out.ID, nil
}

// TestConnection probes the user profile; no mail is sent.
func (p *Gmail) TestConnection(ctx context.Context) error {
	token, err := p.token(ctx)
	if err != nil {
		return Permanent(fmt.Errorf("gmail token: %w", err))
	}
	u := p.cfg.BaseURL + "/gmail/v1/users/" + url.PathEscape(p.cfg.User) + "/profile"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Permanent(fmt.Errorf("gmail build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("gmail connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return classifyHTTPError("gmail", resp.StatusCode, strings.TrimSpace(string(body)), Message{})
}

var _ Tester = (*Gmail)(nil)
