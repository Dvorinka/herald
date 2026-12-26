package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxResponseBytes = 10 << 20
	// DefaultMaxRawBytes caps raw MIME downloads, matching herald's 40 MiB default.
	DefaultMaxRawBytes = 40 << 20
	defaultMaxRawBytes = DefaultMaxRawBytes
)

// Client is the minimal herald API transport the MCP server needs. The stdio
// binary uses HTTPClient against a running server; the API server's
// streamable HTTP endpoint uses an in-process router client that forwards the
// caller's own Authorization/Herald-Project headers through the real API
// middleware, so scopes, tenancy and audit are identical for both transports.
type Client interface {
	Do(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error)
	DoRaw(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error)
	UIBase() string
}

// Config configures the stdio MCP HTTP client. The key is never logged.
type Config struct {
	BaseURL     string
	APIKey      string
	Project     string
	MaxRawBytes int64
	UIBaseURL   string
	ClientName  string
}

// HTTPClient is a thin HTTP client for the public herald API.
type HTTPClient struct {
	baseURL     string
	apiKey      string
	project     string
	maxRawBytes int64
	uiBaseURL   string
	clientName  string
	hc          *http.Client
}

// NewClient builds the HTTP MCP client from validated config.
func NewClient(cfg Config) *HTTPClient {
	rawLimit := cfg.MaxRawBytes
	if rawLimit <= 0 {
		rawLimit = defaultMaxRawBytes
	}
	ui := strings.TrimRight(strings.TrimSpace(cfg.UIBaseURL), "/")
	if ui == "" {
		ui = strings.TrimRight(cfg.BaseURL, "/")
	}
	name := strings.TrimSpace(cfg.ClientName)
	if name == "" {
		name = "herald-mcp/stdio"
	}
	return &HTTPClient{
		baseURL:     strings.TrimRight(cfg.BaseURL, "/"),
		apiKey:      cfg.APIKey,
		project:     cfg.Project,
		maxRawBytes: rawLimit,
		uiBaseURL:   ui,
		clientName:  name,
		hc:          &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *HTTPClient) UIBase() string { return c.uiBaseURL }

func (c *HTTPClient) Do(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	return c.doWithLimit(ctx, method, path, query, body, extra, maxResponseBytes)
}

func (c *HTTPClient) DoRaw(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	limit := c.maxRawBytes
	if limit <= 0 {
		limit = defaultMaxRawBytes
	}
	return c.doWithLimit(ctx, method, path, query, body, extra, limit)
}

func (c *HTTPClient) doWithLimit(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string, limit int64) (int, []byte, error) {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	if c.project != "" {
		req.Header.Set("Herald-Project", c.project)
	}
	if c.clientName != "" {
		req.Header.Set("X-Herald-Client", c.clientName)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	if req.Header.Get("Idempotency-Key") == "" && extra != nil && extra["Idempotency-Key"] != "" {
		req.Header.Set("Idempotency-Key", extra["Idempotency-Key"])
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s: %w (is herald serving at %s?)", method, path, err, c.baseURL)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return resp.StatusCode, b, err
	}
	if int64(len(b)) > limit {
		return resp.StatusCode, b, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return resp.StatusCode, b, nil
}

// MaxResponseBytesForLimit returns the standard JSON response cap.
func MaxResponseBytesForLimit() int64 { return maxResponseBytes }

// NewIdempotencyKey mints a fresh per-call Idempotency-Key for sends.
func NewIdempotencyKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("mcp-%d", time.Now().UnixNano())
	}
	return "mcp-" + hex.EncodeToString(b[:])
}

func decodeJSONUseNumber(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

func truncate(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	return s[:n] + "...(truncated)"
}
