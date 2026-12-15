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

type Client struct {
	cfg     Config
	client  *http.Client
	mu      sync.Mutex
	session *Session
}

func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" && cfg.SessionURL == "" {
		return nil, fmt.Errorf("jmap needs a base URL or session URL")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{cfg: cfg, client: client}, nil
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
	if c.cfg.BaseURL == "" {
		return raw, nil
	}
	base, err := url.Parse(c.cfg.BaseURL)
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
	if s.DownloadURL != "" {
		dl, err := c.resolve(s.DownloadURL)
		if err != nil {
			return Session{}, err
		}
		s.DownloadURL = dl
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
		"sort":      []string{"-receivedAt"},
		"limit":     limit,
	}
	if mailboxID != "" {
		params["filter"] = map[string]string{"mailboxId": mailboxID}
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
	ID         string `json:"id"`
	BlobID     string `json:"blobId"`
	Size       int64  `json:"size"`
	ReceivedAt string `json:"receivedAt"`
	MessageID  string `json:"messageId"`
}

// GetMeta fetches metadata for ids via Email/get.
func (c *Client) GetMeta(ctx context.Context, accountID string, ids []string) ([]EmailMeta, error) {
	raw, err := c.doCall(ctx, "Email/get", map[string]any{
		"accountId":  accountID,
		"ids":        ids,
		"properties": []string{"id", "blobId", "size", "receivedAt", "messageId"},
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		List []EmailMeta `json:"list"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.List, nil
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
