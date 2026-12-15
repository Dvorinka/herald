// Package jmap is a clean-room JMAP (RFC 8620/8621) inbound pull client:
// session discovery, Email/changes delta sync, Email/query bootstrap,
// Email/get metadata and raw blob download. Stdlib only.
package jmap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Dvorinka/herald/internal/netguard"
)

// Config configures a Client. BaseURL is the server origin (used for
// /.well-known/jmap discovery and resolving relative session URLs);
// SessionURL overrides discovery entirely. Auth is an AccessToken
// (Bearer) or Username/Password (Basic).
type Config struct {
	BaseURL     string
	SessionURL  string
	AccessToken string
	Username    string
	Password    string
	HTTPClient  *http.Client
	// AllowedOrigins lists extra origins (e.g. https://api.fastmail.com)
	// session URLs may point at. Empty means strict same-origin with
	// the configured SessionURL/BaseURL.
	AllowedOrigins []string
}

// Session is the discovered JMAP session object (subset).
type Session struct {
	Username        string            `json:"username"`
	APIURL          string            `json:"apiUrl"`
	DownloadURL     string            `json:"downloadUrl"`
	UploadURL       string            `json:"uploadUrl"`
	EventSourceURL  string            `json:"eventSourceUrl"`
	PrimaryAccounts map[string]string `json:"primaryAccounts"`
	State           string            `json:"state"`
}

// MailAccountID returns the primary mail account id, or "".
func (s Session) MailAccountID() string {
	if s.PrimaryAccounts == nil {
		return ""
	}
	return s.PrimaryAccounts["urn:ietf:params:jmap:mail"]
}

type originKey struct {
	scheme string
	host   string
	port   string
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

func originKeyFor(u *url.URL) originKey {
	return originKey{
		scheme: strings.ToLower(u.Scheme),
		host:   strings.ToLower(u.Hostname()),
		port:   effectivePort(u),
	}
}

func parseAllowedOrigin(raw string) (originKey, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return originKey{}, fmt.Errorf("jmap allowed origin %q must be an http(s) URL with a host", raw)
	}
	return originKeyFor(u), nil
}

type Client struct {
	cfg           Config
	client        *http.Client
	mu            sync.Mutex
	session       *Session
	allowed       []originKey
	primaryScheme string
}

func (c *Client) validateURL(u *url.URL) error {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("jmap URL %q must be http or https with a host", uString(u))
	}
	if c.primaryScheme == "https" && u.Scheme == "http" {
		return fmt.Errorf("jmap URL %s downgrades https to http", u.String())
	}
	if len(c.allowed) == 0 {
		return nil
	}
	key := originKeyFor(u)
	for _, a := range c.allowed {
		if a == key {
			return nil
		}
	}
	return fmt.Errorf("jmap URL origin %s is not allowed", u.Scheme+"://"+u.Host)
}

func uString(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.String()
}

func (c *Client) validateRawURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("jmap URL %q: %w", raw, err)
	}
	return c.validateURL(u)
}

func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 0 && via[len(via)-1].URL != nil && via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme == "http" {
		req.Header.Del("Authorization")
		return fmt.Errorf("jmap redirect downgrades https to http: %s", req.URL)
	}
	if err := c.validateURL(req.URL); err != nil {
		req.Header.Del("Authorization")
		return err
	}
	return nil
}

func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" && cfg.SessionURL == "" {
		return nil, fmt.Errorf("jmap needs a base URL or session URL")
	}
	c := &Client{cfg: cfg}
	primaryRaw := cfg.SessionURL
	if primaryRaw == "" {
		primaryRaw = cfg.BaseURL
	}
	if u, err := url.Parse(primaryRaw); err == nil {
		c.primaryScheme = strings.ToLower(u.Scheme)
	}
	addOrigin := func(raw string) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return
		}
		key := originKeyFor(u)
		for _, a := range c.allowed {
			if a == key {
				return
			}
		}
		c.allowed = append(c.allowed, key)
	}
	addOrigin(cfg.BaseURL)
	addOrigin(cfg.SessionURL)
	for _, raw := range cfg.AllowedOrigins {
		key, err := parseAllowedOrigin(raw)
		if err != nil {
			return nil, err
		}
		found := false
		for _, a := range c.allowed {
			if a == key {
				found = true
				break
			}
		}
		if !found {
			c.allowed = append(c.allowed, key)
		}
	}
	baseClient := cfg.HTTPClient
	if baseClient == nil {
		baseClient = netguard.NewDefault().HTTPClient(30 * time.Second)
	}
	cloned := *baseClient
	origRedirect := baseClient.CheckRedirect
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if origRedirect != nil {
			if err := origRedirect(req, via); err != nil {
				req.Header.Del("Authorization")
				return err
			}
		}
		return c.checkRedirect(req, via)
	}
	c.client = &cloned
	return c, nil
}

func (c *Client) authorize(req *http.Request) {
	if c.cfg.AccessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.AccessToken)
		return
	}
	if c.cfg.Username != "" {
		req.SetBasicAuth(c.cfg.Username, c.cfg.Password)
	}
}

func (c *Client) resolve(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.IsAbs() {
		return raw, nil
	}
	baseRaw := c.cfg.BaseURL
	if baseRaw == "" {
		baseRaw = c.cfg.SessionURL
	}
	if baseRaw == "" {
		return raw, nil
	}
	base, err := url.Parse(baseRaw)
	if err != nil {
		return "", err
	}
	return base.ResolveReference(u).String(), nil
}

// DiscoverSession fetches the session object (well-known discovery or
// the explicit session URL) and caches it.
func (c *Client) DiscoverSession(ctx context.Context) (Session, error) {
	c.mu.Lock()
	if c.session != nil {
		s := *c.session
		c.mu.Unlock()
		return s, nil
	}
	c.mu.Unlock()
	u := c.cfg.SessionURL
	if u == "" {
		u = strings.TrimRight(c.cfg.BaseURL, "/") + "/.well-known/jmap"
	}
	if err := c.validateRawURL(u); err != nil {
		return Session{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Session{}, err
	}
	c.authorize(req)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return Session{}, fmt.Errorf("jmap discovery: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Session{}, fmt.Errorf("jmap discovery HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var s Session
	if err := json.Unmarshal(body, &s); err != nil {
		return Session{}, fmt.Errorf("jmap discovery: %w", err)
	}
	if s.APIURL == "" {
		return Session{}, fmt.Errorf("jmap discovery: session has no apiUrl")
	}
	apiURL, err := c.resolve(s.APIURL)
	if err != nil {
		return Session{}, err
	}
	s.APIURL = apiURL
	if err := c.validateRawURL(s.APIURL); err != nil {
		return Session{}, err
	}
	if s.DownloadURL != "" {
		dl, err := c.resolve(s.DownloadURL)
		if err != nil {
			return Session{}, err
		}
		s.DownloadURL = dl
		if err := c.validateRawURL(s.DownloadURL); err != nil {
			return Session{}, err
		}
	}
	c.mu.Lock()
	c.session = &s
	c.mu.Unlock()
	return s, nil
}

func (c *Client) sessionNow(ctx context.Context) (Session, error) {
	return c.DiscoverSession(ctx)
}

type methodCall struct {
	Method string `json:"0"`
}

type jmapRequest struct {
	Using       []string          `json:"using"`
	MethodCalls []json.RawMessage `json:"methodCalls"`
	CreatedIDs  map[string]string `json:"createdIds,omitempty"`
}

func call(method string, params any) json.RawMessage {
	p, _ := json.Marshal(params)
	raw, _ := json.Marshal([]any{method, json.RawMessage(p), "0"})
	return raw
}

// doCall performs one JMAP method call and returns its response object.
func (c *Client) doCall(ctx context.Context, method string, params any) (json.RawMessage, error) {
	sess, err := c.sessionNow(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.validateRawURL(sess.APIURL); err != nil {
		return nil, err
	}
	reqBody := jmapRequest{
		Using:       []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:mail"},
		MethodCalls: []json.RawMessage{call(method, params)},
	}
	raw, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sess.APIURL, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	c.authorize(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jmap %s: %w", method, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("jmap %s HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		MethodResponses []json.RawMessage `json:"methodResponses"`
	}
	if err := json.Unmarshal(body, &out); err != nil || len(out.MethodResponses) == 0 {
		return nil, fmt.Errorf("jmap %s: unreadable response", method)
	}
	var respCall []json.RawMessage
	if err := json.Unmarshal(out.MethodResponses[0], &respCall); err != nil || len(respCall) < 2 {
		return nil, fmt.Errorf("jmap %s: malformed method response", method)
	}
	var name string
	_ = json.Unmarshal(respCall[0], &name)
	if name == "error" {
		var e struct {
			Type        string `json:"type"`
			Description string `json:"description"`
		}
		_ = json.Unmarshal(respCall[1], &e)
		return nil, &CallError{Method: method, Type: e.Type, Description: e.Description}
	}
	return respCall[1], nil
}

// CallError is a JMAP error method response (e.g. cannotCalculateChanges).
type CallError struct {
	Method      string
	Type        string
	Description string
}

func (e *CallError) Error() string {
	return fmt.Sprintf("jmap %s %s: %s", e.Method, e.Type, e.Description)
}

// IsCannotCalculateChanges reports whether err is that specific JMAP error.
func IsCannotCalculateChanges(err error) bool {
	ce, ok := err.(*CallError)
	return ok && ce.Type == "cannotCalculateChanges"
}

// ChangesResult is one Email/changes response.
type ChangesResult struct {
	AccountID      string   `json:"accountId"`
	OldState       string   `json:"oldState"`
	NewState       string   `json:"newState"`
	Created        []string `json:"created"`
	Updated        []string `json:"updated"`
	Destroyed      []string `json:"destroyed"`
	HasMoreChanges bool     `json:"hasMoreChanges"`
}

// Changes fetches the delta since sinceState via Email/changes. A
// cannotCalculateChanges error is returned as a *CallError so callers
// can fall back to QueryRecent.
func (c *Client) Changes(ctx context.Context, accountID, sinceState string, maxChanges int) (ChangesResult, error) {
	if maxChanges <= 0 {
		maxChanges = 100
	}
	raw, err := c.doCall(ctx, "Email/changes", map[string]any{
		"accountId":  accountID,
		"sinceState": sinceState,
		"maxChanges": maxChanges,
	})
	if err != nil {
		return ChangesResult{}, err
	}
	var out ChangesResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return ChangesResult{}, err
	}
	return out, nil
}

// QueryRecent bootstraps via Email/query (newest first in mailboxID,
// or all mail when mailboxID is empty) and returns the email ids.
func (c *Client) QueryRecent(ctx context.Context, accountID, mailboxID string, limit int) ([]string, string, error) {
	if limit <= 0 {
		limit = 50
	}
	params := map[string]any{
		"accountId": accountID,
		"sort":      []map[string]any{{"property": "receivedAt", "isAscending": false}},
		"limit":     limit,
	}
	if mailboxID != "" {
		params["filter"] = map[string]any{"inMailbox": mailboxID}
	}
	raw, err := c.doCall(ctx, "Email/query", params)
	if err != nil {
		return nil, "", err
	}
	var out struct {
		IDs        []string `json:"ids"`
		QueryState string   `json:"queryState"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, "", err
	}
	return out.IDs, out.QueryState, nil
}

// EmailMeta is the Email/get subset the puller needs.
type EmailMeta struct {
	ID         string   `json:"id"`
	BlobID     string   `json:"blobId"`
	Size       int64    `json:"size"`
	ReceivedAt string   `json:"receivedAt"`
	MessageID  []string `json:"messageId"`
}

// GetMeta fetches metadata for ids via Email/get.
func (c *Client) GetMeta(ctx context.Context, accountID string, ids []string) ([]EmailMeta, error) {
	metas, _, err := c.GetMetaWithState(ctx, accountID, ids)
	return metas, err
}

// GetMetaWithState is GetMeta plus the top-level RFC 8621 Email/get
// "state" token, which bootstrap sync must save as its cursor so the
// next Email/changes starts from exactly that state.
func (c *Client) GetMetaWithState(ctx context.Context, accountID string, ids []string) ([]EmailMeta, string, error) {
	if ids == nil {
		ids = []string{}
	}
	raw, err := c.doCall(ctx, "Email/get", map[string]any{
		"accountId":  accountID,
		"ids":        ids,
		"properties": []string{"id", "blobId", "size", "receivedAt", "messageId"},
	})
	if err != nil {
		return nil, "", err
	}
	var out struct {
		List  []EmailMeta `json:"list"`
		State string      `json:"state"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, "", err
	}
	return out.List, out.State, nil
}

// DownloadRaw downloads a blob via the session downloadUrl template,
// substituting {accountId}, {blobId}, {name} and {type}. It enforces
// maxBytes strictly: a larger blob is an error, never a truncation.
func (c *Client) DownloadRaw(ctx context.Context, accountID, blobID string, maxBytes int64) ([]byte, error) {
	sess, err := c.sessionNow(ctx)
	if err != nil {
		return nil, err
	}
	if sess.DownloadURL == "" {
		return nil, fmt.Errorf("jmap session has no downloadUrl")
	}
	u := sess.DownloadURL
	// Session resolution percent-encodes template braces (%7B/%7D);
	// normalize them back so substitution matches either form.
	for _, esc := range []string{"%7B", "%7b"} {
		u = strings.ReplaceAll(u, esc, "{")
	}
	for _, esc := range []string{"%7D", "%7d"} {
		u = strings.ReplaceAll(u, esc, "}")
	}
	u = strings.ReplaceAll(u, "{accountId}", url.PathEscape(accountID))
	u = strings.ReplaceAll(u, "{blobId}", url.PathEscape(blobID))
	u = strings.ReplaceAll(u, "{name}", url.PathEscape(blobID+".eml"))
	u = strings.ReplaceAll(u, "{type}", url.QueryEscape("application/octet-stream"))
	if err := c.validateRawURL(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.authorize(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jmap download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("jmap download HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if maxBytes > 0 {
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("jmap download exceeds maxBytes %d", maxBytes)
		}
		return data, nil
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}
