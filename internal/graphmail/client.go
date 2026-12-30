// Package graphmail is a clean-room Microsoft Graph mail pull
// client: messages/delta enumeration and raw MIME ($value)
// download. Stdlib only. It mirrors the sender adapter's auth
// shape (static bearer token or TokenSource) for the pull side.
package graphmail

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Config configures a Client. BaseURL defaults to
// https://graph.microsoft.com; tests point it at a fake server.
type Config struct {
	BaseURL     string
	AccessToken string
	// TokenSource, when set, wins over AccessToken.
	TokenSource func(ctx context.Context) (string, error)
	HTTPClient  *http.Client
	// AllowInsecureHTTP permits http:// endpoints (local test
	// servers only); production requires https.
	AllowInsecureHTTP bool
}

const defaultBaseURL = "https://graph.microsoft.com"

type Client struct {
	cfg    Config
	client *http.Client
	base   *url.URL
}

func New(cfg Config) (*Client, error) {
	if cfg.TokenSource == nil && strings.TrimSpace(cfg.AccessToken) == "" {
		return nil, fmt.Errorf("graphmail needs an access token or token source")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURL
	}
	base, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("graphmail base URL: %w", err)
	}
	if base.Scheme != "https" && !(cfg.AllowInsecureHTTP && base.Scheme == "http") {
		return nil, fmt.Errorf("graphmail base URL %q must be https", cfg.BaseURL)
	}
	if base.Host == "" {
		return nil, fmt.Errorf("graphmail base URL %q has no host", cfg.BaseURL)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	if client.CheckRedirect == nil {
		cloned := *client
		cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &cloned
	}
	return &Client{cfg: cfg, client: client, base: base}, nil
}

func (c *Client) token(ctx context.Context) (string, error) {
	if c.cfg.TokenSource != nil {
		return c.cfg.TokenSource(ctx)
	}
	return c.cfg.AccessToken, nil
}

// validate reports whether u is same-origin with the configured
// base (scheme + host). Delta/next links must pass this before
// they are followed: a hostile or compromised endpoint must not be
// able to bounce the poller (and its bearer token) off-origin.
func (c *Client) validate(u *url.URL) error {
	if u.User != nil || u.Scheme != c.base.Scheme || u.Host != c.base.Host {
		return fmt.Errorf("graphmail: refusing off-origin URL %q (want %s://%s)", u.Redacted(), c.base.Scheme, c.base.Host)
	}
	return nil
}

func (c *Client) pathURL(parts ...string) *url.URL {
	escaped := strings.TrimRight(c.base.EscapedPath(), "/")
	for _, part := range parts {
		escaped += "/" + url.PathEscape(part)
	}
	if escaped == "" {
		escaped = "/"
	}
	u := *c.base
	u.RawQuery = ""
	u.Fragment = ""
	if decoded, err := url.PathUnescape(escaped); err == nil {
		u.Path = decoded
		u.RawPath = escaped
	} else {
		u.Path = escaped
		u.RawPath = ""
	}
	return &u
}

func (c *Client) get(ctx context.Context, u *url.URL) ([]byte, error) {
	if err := c.validate(u); err != nil {
		return nil, err
	}
	token, err := c.token(ctx)
	if err != nil {
		return nil, fmt.Errorf("graphmail token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("graphmail GET %s: HTTP %d: %s", u.Redacted(), resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

// Page is one delta page: message ids (new/changed), plus either
// NextLink (more pages in this pass) or DeltaLink (pass complete).
type Page struct {
	IDs       []string
	NextLink  string
	DeltaLink string
}

type deltaResponse struct {
	Value []struct {
		ID string `json:"id"`
	} `json:"value"`
	NextLink  string `json:"@odata.nextLink"`
	DeltaLink string `json:"@odata.deltaLink"`
}

// DeltaPage fetches one messages/delta page. With an empty token
// it starts an initial enumeration; otherwise it continues from
// the saved delta token. NextLink from a previous page is passed
// via nextURL instead (validated same-origin before following).
func (c *Client) DeltaPage(ctx context.Context, user, deltaToken, nextURL string) (Page, error) {
	var u *url.URL
	if nextURL != "" {
		parsed, err := url.Parse(nextURL)
		if err != nil {
			return Page{}, fmt.Errorf("graphmail next link: %w", err)
		}
		u = parsed
	} else {
		u = c.pathURL("v1.0", "users", user, "messages", "delta")
		q := u.Query()
		if deltaToken != "" {
			q.Set("$deltatoken", deltaToken)
		} else {
			q.Set("$select", "id,receivedDateTime")
			q.Set("$top", "100")
		}
		u.RawQuery = q.Encode()
	}
	body, err := c.get(ctx, u)
	if err != nil {
		return Page{}, err
	}
	var wire deltaResponse
	if err := json.Unmarshal(body, &wire); err != nil {
		return Page{}, fmt.Errorf("graphmail delta decode: %w", err)
	}
	page := Page{NextLink: wire.NextLink, DeltaLink: wire.DeltaLink}
	for _, m := range wire.Value {
		if m.ID != "" {
			page.IDs = append(page.IDs, m.ID)
		}
	}
	return page, nil
}

// DeltaToken extracts the storable cursor from a deltaLink: the
// $deltatoken query value. The full link is never persisted (it
// embeds the token alongside other params).
func DeltaToken(deltaLink string) (string, error) {
	u, err := url.Parse(deltaLink)
	if err != nil {
		return "", fmt.Errorf("graphmail delta link: %w", err)
	}
	if tok := u.Query().Get("$deltatoken"); tok != "" {
		return tok, nil
	}
	return "", fmt.Errorf("graphmail delta link carries no $deltatoken")
}

// defaultMaxDownloadBytes bounds DownloadRaw when maxBytes <= 0.
const defaultMaxDownloadBytes int64 = 64 << 20

// DownloadRaw fetches one message's raw MIME via $value. Oversized
// blobs are an error, never a silent truncation.
func (c *Client) DownloadRaw(ctx context.Context, user, id string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxDownloadBytes
	}
	u := c.pathURL("v1.0", "users", user, "messages", id, "$value")
	token, err := c.token(ctx)
	if err != nil {
		return nil, fmt.Errorf("graphmail token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("graphmail download %s: HTTP %d: %s", id, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("graphmail message %s exceeds %d bytes", id, maxBytes)
	}
	return raw, nil
}
