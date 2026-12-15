package provider

import (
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

// MSGraphConfig configures the Microsoft Graph adapter. Auth is a
// Bearer token from TokenSource (preferred: the caller owns the OAuth
// refresh flow) or a static AccessToken. BaseURL defaults to
// https://graph.microsoft.com; tests point it at a fake server.
type MSGraphConfig struct {
	User        string // mailbox/user id; default "me"
	AccessToken string
	TokenSource func(ctx context.Context) (string, error)
	BaseURL     string
	HTTPClient  *http.Client
}

type MSGraph struct {
	cfg    MSGraphConfig
	client *http.Client
}

const defaultMSGraphBaseURL = "https://graph.microsoft.com"

func NewMSGraph(cfg MSGraphConfig) (*MSGraph, error) {
	if cfg.TokenSource == nil && strings.TrimSpace(cfg.AccessToken) == "" {
		return nil, fmt.Errorf("msgraph needs an access token or token source")
	}
	if cfg.User == "" {
		cfg.User = "me"
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultMSGraphBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &MSGraph{cfg: cfg, client: client}, nil
}

func (p *MSGraph) Name() string { return "msgraph" }

func (p *MSGraph) token(ctx context.Context) (string, error) {
	if p.cfg.TokenSource != nil {
		return p.cfg.TokenSource(ctx)
	}
	return p.cfg.AccessToken, nil
}

func (p *MSGraph) sendURL() string {
	return p.cfg.BaseURL + "/v1.0/users/" + url.PathEscape(p.cfg.User) + "/sendMail"
}

// Send uploads the envelope-rewritten RFC822 message base64-encoded
// with Content-Type text/plain, per Graph's MIME sendMail mode. Graph
// answers 202 with no message id, so the returned id is the id field
// when present, else the herald correlation id.
func (p *MSGraph) Send(ctx context.Context, msg Message) (string, error) {
	rewritten, err := rewriteEnvelopeMIME(msg)
	if err != nil {
		return "", Permanent(err)
	}
	token, err := p.token(ctx)
	if err != nil {
		return "", Permanent(fmt.Errorf("msgraph token: %w", err))
	}
	body := base64.StdEncoding.EncodeToString(rewritten)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.sendURL(), strings.NewReader(body))
	if err != nil {
		return "", Permanent(fmt.Errorf("msgraph build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Content-Type", "text/plain")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("msgraph send: %w", err))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", classifyHTTPError("msgraph", resp.StatusCode, strings.TrimSpace(string(raw)), msg)
	}
	var out struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &out)
	if out.ID != "" {
		return out.ID, nil
	}
	if id := resp.Header.Get("request-id"); id != "" {
		return id, nil
	}
	return msg.ID, nil
}

// TestConnection probes the user resource; no mail is sent.
func (p *MSGraph) TestConnection(ctx context.Context) error {
	token, err := p.token(ctx)
	if err != nil {
		return Permanent(fmt.Errorf("msgraph token: %w", err))
	}
	u := p.cfg.BaseURL + "/v1.0/users/" + url.PathEscape(p.cfg.User)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Permanent(fmt.Errorf("msgraph build request: %w", err))
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("msgraph connect: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return classifyHTTPError("msgraph", resp.StatusCode, strings.TrimSpace(string(body)), Message{})
}

func classifyHTTPError(name string, status int, detail string, msg Message) error {
	err := fmt.Errorf("%s %d %s", name, status, detail)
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

var _ Tester = (*MSGraph)(nil)
