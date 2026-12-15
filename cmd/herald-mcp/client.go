package main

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

// maxResponseBytes caps one JSON herald API response body.
// defaultMaxRawBytes caps raw MIME downloads (GET /v1/inbound/{id}/raw),
// matching Herald's default 40 MiB inbound limit unless overridden via
// HERALD_MCP_MAX_RAW_BYTES.
const (
	maxResponseBytes   = 10 << 20
	defaultMaxRawBytes = 40 << 20
)

// heraldClient is a thin HTTP client for the public herald API. It never
// imports herald internals: auth, project selection and scopes all happen
// server-side, exactly as for curl. The API key is only ever sent as a
// Bearer header and never printed.
type heraldClient struct {
	baseURL     string
	apiKey      string
	project     string // optional Herald-Project header; empty = the key's project
	maxRawBytes int64
	hc          *http.Client
}

func newHeraldClient(cfg config) heraldClient {
	rawLimit := cfg.maxRawBytes
	if rawLimit <= 0 {
		rawLimit = defaultMaxRawBytes
	}
	return heraldClient{
		baseURL:     cfg.baseURL,
		apiKey:      cfg.apiKey,
		project:     cfg.project,
		maxRawBytes: rawLimit,
		hc:          &http.Client{Timeout: 30 * time.Second},
	}
}

// do performs one API call and returns the body and status. A transport
// failure is returned as err with a hint naming the base URL (never the
// key); an HTTP error status is not an err — the caller surfaces it as a
// tool error so the API's own code and message reach the caller verbatim.
func (c heraldClient) do(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	return c.doWithLimit(ctx, method, path, query, body, extra, maxResponseBytes)
}

func (c heraldClient) doRaw(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	limit := c.maxRawBytes
	if limit <= 0 {
		limit = defaultMaxRawBytes
	}
	return c.doWithLimit(ctx, method, path, query, body, extra, limit)
}

func (c heraldClient) doWithLimit(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string, limit int64) (int, []byte, error) {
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
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		req.Header.Set(k, v)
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

// newIdempotencyKey mints the per-call Idempotency-Key send_email sends.
// A fresh key per call means a retried tools/call never collides with an
// earlier, different send under the server's 24-hour idempotency window.
func newIdempotencyKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on supported platforms; fall back to
		// a timestamp so a send is never blocked on entropy trouble.
		return fmt.Sprintf("mcp-%d", time.Now().UnixNano())
	}
	return "mcp-" + hex.EncodeToString(b[:])
}

// truncate caps s at n runes (plus an ellipsis) for error text.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// apiErrorText renders a non-2xx herald body in the API's own error shape
// ({"error":{"code":...,"message":...,"request_id":...}}; see
// api/openapi.yaml #/components/schemas/Error). A body that is not that
// shape is quoted, truncated.
func apiErrorText(status int, body []byte) string {
	var e struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error.Code != "" {
		text := fmt.Sprintf("herald API error %d %s: %s", status, e.Error.Code, e.Error.Message)
		if e.Error.RequestID != "" {
			text += " (request_id " + e.Error.RequestID + ")"
		}
		return text
	}
	text := truncate(strings.TrimSpace(string(body)), 500)
	if text == "" {
		return fmt.Sprintf("herald API error %d (empty response)", status)
	}
	return fmt.Sprintf("herald API error %d: %s", status, text)
}
