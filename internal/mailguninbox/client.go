// Package mailguninbox runs Mailgun Inbox Placement tests and stores their
// aggregate seed-placement results as deliverability snapshots. It never
// touches recipient data: seed mailboxes are operator-controlled addresses.
package mailguninbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultBaseURL = "https://api.mailgun.net"

// Client is a minimal Mailgun Inbox Placement API client (Basic auth with
// the account private API key).
type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

// Option customizes a Client.
type Option func(*Client)

func WithHTTPClient(c *http.Client) Option {
	return func(cl *Client) {
		if c != nil {
			cl.httpClient = c
		}
	}
}

func WithBaseURL(u string) Option {
	return func(cl *Client) {
		if v := strings.TrimRight(strings.TrimSpace(u), "/"); v != "" {
			cl.baseURL = v
		}
	}
}

// NewClient builds a Mailgun Inbox Placement client. An empty API key is
// rejected when a request runs; worker setup validates configuration first.
func NewClient(apiKey, baseURL string, opts ...Option) *Client {
	c := &Client{
		apiKey:     strings.TrimSpace(apiKey),
		baseURL:    defaultBaseURL,
		httpClient: &http.Client{Timeout: 60 * time.Second},
	}
	if v := strings.TrimRight(strings.TrimSpace(baseURL), "/"); v != "" {
		c.baseURL = v
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *Client) call(ctx context.Context, method, path string, body any) ([]byte, error) {
	if c.apiKey == "" {
		return nil, fmt.Errorf("mailgun inbox API key is not configured")
	}
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode mailgun inbox request: %w", err)
		}
	}
	var rdr io.Reader
	if payload != nil {
		rdr = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return nil, fmt.Errorf("mailgun inbox request: %w", err)
	}
	req.SetBasicAuth("api", c.apiKey)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mailgun inbox API %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if readErr != nil {
		return nil, fmt.Errorf("read mailgun inbox response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &msg)
		detail := strings.TrimSpace(msg.Message)
		if detail == "" {
			detail = truncate(string(data))
		}
		return nil, fmt.Errorf("mailgun inbox API %s %s: %s: %s", method, path, resp.Status, detail)
	}
	return data, nil
}

func truncate(s string) string {
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

// RunTestRequest is the body of POST /v4/inbox/tests.
type RunTestRequest struct {
	From     string `json:"from"`
	Subject  string `json:"subject"`
	HTML     string `json:"html,omitempty"`
	SeedList string `json:"seed_list,omitempty"`
}

// RunTest starts one inbox placement test and returns its result id.
func (c *Client) RunTest(ctx context.Context, in RunTestRequest) (string, error) {
	if strings.TrimSpace(in.From) == "" || strings.TrimSpace(in.Subject) == "" {
		return "", fmt.Errorf("mailgun inbox test requires from and subject")
	}
	data, err := c.call(ctx, http.MethodPost, "/v4/inbox/tests", in)
	if err != nil {
		return "", err
	}
	var out struct {
		ResultID string `json:"result_id"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("decode mailgun inbox test response: %w", err)
	}
	if strings.TrimSpace(out.ResultID) == "" {
		return "", fmt.Errorf("mailgun inbox test response returned no result_id")
	}
	return strings.TrimSpace(out.ResultID), nil
}

// ProviderStats is one provider's placement breakdown from a result.
type ProviderStats struct {
	Provider  string `json:"provider,omitempty"`
	Inbox     int    `json:"inbox"`
	Spam      int    `json:"spam"`
	Missing   int    `json:"missing"`
	Pending   int    `json:"pending"`
	Delivered int    `json:"delivered"`
	Total     int    `json:"total"`
}

// SeedResult is one seed mailbox outcome from a result.
type SeedResult struct {
	Email       string `json:"email,omitempty"`
	Provider    string `json:"provider,omitempty"`
	State       string `json:"state,omitempty"`
	Destination string `json:"destination,omitempty"`
	DKIM        string `json:"dkim,omitempty"`
	SPF         string `json:"spf,omitempty"`
	DMARC       string `json:"dmarc,omitempty"`
}

// Result is the subset of GET /v4/inbox/results/{result_id} herald stores.
type Result struct {
	ResultID      string                   `json:"result_id"`
	Status        string                   `json:"status"`
	Sender        string                   `json:"sender"`
	Subject       string                   `json:"subject"`
	CreatedAt     string                   `json:"created_at"`
	UpdatedAt     string                   `json:"updated_at"`
	SeedResults   []SeedResult             `json:"seed_results"`
	DeliveryStats map[string]ProviderStats `json:"delivery_stats"`
}

// Complete reports whether the result is terminal and successful.
func (r Result) Complete() bool {
	switch strings.ToLower(strings.TrimSpace(r.Status)) {
	case "completed", "complete", "done", "finished", "success":
		return true
	case "failed", "error", "canceled", "cancelled":
		return false
	}
	if len(r.DeliveryStats) == 0 {
		return false
	}
	pending := 0
	total := 0
	for _, s := range r.DeliveryStats {
		pending += s.Pending
		total += s.Total
	}
	return pending == 0 && total > 0
}

// Failed reports whether the test terminated in an error state.
func (r Result) Failed() bool {
	switch strings.ToLower(strings.TrimSpace(r.Status)) {
	case "failed", "error", "canceled", "cancelled":
		return true
	}
	return false
}

// Result fetches one inbox placement test result.
func (c *Client) Result(ctx context.Context, resultID string) (Result, error) {
	resultID = strings.TrimSpace(resultID)
	if resultID == "" {
		return Result{}, fmt.Errorf("mailgun inbox result id is required")
	}
	data, err := c.call(ctx, http.MethodGet, "/v4/inbox/results/"+url.PathEscape(resultID), nil)
	if err != nil {
		return Result{}, err
	}
	var wrapped struct {
		Result json.RawMessage `json:"result"`
	}
	raw := data
	if err := json.Unmarshal(data, &wrapped); err == nil && len(wrapped.Result) > 0 && string(wrapped.Result) != "null" {
		raw = wrapped.Result
	}
	var out Result
	if err := json.Unmarshal(raw, &out); err != nil {
		return Result{}, fmt.Errorf("decode mailgun inbox result: %w", err)
	}
	if strings.TrimSpace(out.ResultID) == "" {
		out.ResultID = resultID
	}
	return out, nil
}
