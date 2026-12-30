// Package gmailapi is a clean-room Gmail API pull client:
// profile/historyId bootstrap, messages.list pagination, history
// delta sync, and raw message download. Stdlib only. It mirrors
// the sender adapter's auth shape (static bearer token or
// TokenSource) for the pull side.
package gmailapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config configures a Client. BaseURL defaults to
// https://gmail.googleapis.com; tests point it at a fake server.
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

const defaultBaseURL = "https://gmail.googleapis.com"

type Client struct {
	cfg    Config
	client *http.Client
	base   *url.URL
}

func New(cfg Config) (*Client, error) {
	if cfg.TokenSource == nil && strings.TrimSpace(cfg.AccessToken) == "" {
		return nil, fmt.Errorf("gmailapi needs an access token or token source")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURL
	}
	base, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("gmailapi base URL: %w", err)
	}
	if base.Scheme != "https" && !(cfg.AllowInsecureHTTP && base.Scheme == "http") {
		return nil, fmt.Errorf("gmailapi base URL %q must be https", cfg.BaseURL)
	}
	if base.Host == "" {
		return nil, fmt.Errorf("gmailapi base URL %q has no host", cfg.BaseURL)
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

func (c *Client) getJSON(ctx context.Context, u *url.URL, out any) error {
	token, err := c.token(ctx)
	if err != nil {
		return fmt.Errorf("gmailapi token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(body)), URL: u.Redacted()}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("gmailapi decode %s: %w", u.Redacted(), err)
	}
	return nil
}

// HTTPError is a non-2xx Gmail API response. StatusCode 404 on a
// history.list call means the startHistoryId expired — the poller
// treats it as a re-bootstrap signal.
type HTTPError struct {
	StatusCode int
	Body       string
	URL        string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("gmailapi GET %s: HTTP %d: %s", e.URL, e.StatusCode, e.Body)
}

func (c *Client) userPath(user string, parts ...string) *url.URL {
	// Build the escaped path explicitly: url.JoinPath treats "/" in a
	// segment as a separator and cleans "..", which would let a caller or
	// server-supplied user/message id escape the intended API path.
	escaped := strings.TrimRight(c.base.EscapedPath(), "/") + "/gmail/v1/users/" + url.PathEscape(user)
	for _, part := range parts {
		escaped += "/" + url.PathEscape(part)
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

// ProfileHistoryID reads users.getProfile's current historyId.
func (c *Client) ProfileHistoryID(ctx context.Context, user string) (uint64, error) {
	var wire struct {
		HistoryID uint64 `json:"historyId"`
	}
	if err := c.getJSON(ctx, c.userPath(user, "profile"), &wire); err != nil {
		return 0, err
	}
	return wire.HistoryID, nil
}

type messageListWire struct {
	Messages []struct {
		ID string `json:"id"`
	} `json:"messages"`
	NextPageToken string `json:"nextPageToken"`
}

// ListPage fetches one messages.list page (at most maxResults ids).
func (c *Client) ListPage(ctx context.Context, user, pageToken string, maxResults int) (ids []string, next string, err error) {
	u := c.userPath(user, "messages")
	q := u.Query()
	q.Set("maxResults", strconv.Itoa(maxResults))
	if pageToken != "" {
		q.Set("pageToken", pageToken)
	}
	u.RawQuery = q.Encode()
	var wire messageListWire
	if err := c.getJSON(ctx, u, &wire); err != nil {
		return nil, "", err
	}
	for _, m := range wire.Messages {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, wire.NextPageToken, nil
}

type historyWire struct {
	History []struct {
		MessagesAdded []struct {
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
		} `json:"messagesAdded"`
	} `json:"history"`
	HistoryID     uint64 `json:"historyId"`
	NextPageToken string `json:"nextPageToken"`
}

// HistoryPage fetches one users.history.list page from
// startHistoryID. A 404 HTTPError means the cursor expired.
func (c *Client) HistoryPage(ctx context.Context, user string, startHistoryID uint64, pageToken string, maxResults int) (ids []string, historyID uint64, next string, err error) {
	u := c.userPath(user, "history")
	q := u.Query()
	q.Set("startHistoryId", strconv.FormatUint(startHistoryID, 10))
	q.Set("maxResults", strconv.Itoa(maxResults))
	if pageToken != "" {
		q.Set("pageToken", pageToken)
	}
	u.RawQuery = q.Encode()
	var wire historyWire
	if err := c.getJSON(ctx, u, &wire); err != nil {
		return nil, 0, "", err
	}
	for _, h := range wire.History {
		for _, added := range h.MessagesAdded {
			if added.Message.ID != "" {
				ids = append(ids, added.Message.ID)
			}
		}
	}
	return ids, wire.HistoryID, wire.NextPageToken, nil
}

// defaultMaxDownloadBytes bounds DownloadRaw when maxBytes <= 0.
const defaultMaxDownloadBytes int64 = 64 << 20

// DownloadRaw fetches one message with format=raw and decodes the
// base64url RFC822 payload. Oversized messages are an error, never
// a silent truncation.
func (c *Client) DownloadRaw(ctx context.Context, user, id string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxDownloadBytes
	}
	u := c.userPath(user, "messages", id)
	q := u.Query()
	q.Set("format", "raw")
	u.RawQuery = q.Encode()
	var wire struct {
		Raw string `json:"raw"`
	}
	if err := c.getJSON(ctx, u, &wire); err != nil {
		return nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(wire.Raw)
	if err != nil {
		// Gmail sometimes pads; tolerate the padded alphabet too.
		raw, err = base64.URLEncoding.DecodeString(wire.Raw)
		if err != nil {
			return nil, fmt.Errorf("gmailapi message %s raw decode: %w", id, err)
		}
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("gmailapi message %s exceeds %d bytes", id, maxBytes)
	}
	return raw, nil
}
