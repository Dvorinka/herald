// Package herald is the Go client for the herald API (api/openapi.yaml).
// Stdlib only; no fake endpoints — every method maps to a spec operation.
package herald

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

// Client talks to one herald instance with one API key.
type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

func New(baseURL, apiKey string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey, HTTPClient: http.DefaultClient}
}

// Error is the spec's error shape: {"error":{"code","message","request_id"}}.
type Error struct {
	Status    int    `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("herald: %s (%s) status=%d request_id=%s", e.Message, e.Code, e.Status, e.RequestID)
}

type SendEmailRequest struct {
	From        string            `json:"from"`
	To          []string          `json:"to"`
	Subject     string            `json:"subject"`
	HTML        string            `json:"html,omitempty"`
	Text        string            `json:"text,omitempty"`
	ReplyTo     string            `json:"reply_to,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	CC          []string          `json:"cc,omitempty"`
	BCC         []string          `json:"bcc,omitempty"`
	ScheduledAt *time.Time        `json:"scheduled_at,omitempty"`
}

type SendEmailResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type Email struct {
	ID      string   `json:"id"`
	Status  string   `json:"status"`
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
}

func (c *Client) do(ctx context.Context, method, path string, body any, extra map[string]string, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var wrap struct {
			Error Error `json:"error"`
		}
		_ = json.Unmarshal(data, &wrap)
		wrap.Error.Status = resp.StatusCode
		return &wrap.Error
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// SendEmail queues an email (POST /v1/emails). With a non-empty
// idempotencyKey the Idempotency-Key header is sent, so a retry with the
// same key and payload returns the original email instead of duplicating.
func (c *Client) SendEmail(ctx context.Context, req SendEmailRequest, idempotencyKey string) (SendEmailResponse, error) {
	var out SendEmailResponse
	extra := map[string]string{}
	if idempotencyKey != "" {
		extra["Idempotency-Key"] = idempotencyKey
	}
	err := c.do(ctx, http.MethodPost, "/v1/emails", req, extra, &out)
	return out, err
}

func (c *Client) GetEmail(ctx context.Context, id string) (Email, error) {
	var out Email
	err := c.do(ctx, http.MethodGet, "/v1/emails/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

type ListEmailsResponse struct {
	Data []Email `json:"data"`
}

func (c *Client) ListEmails(ctx context.Context, params url.Values) (ListEmailsResponse, error) {
	var out ListEmailsResponse
	p := ""
	if len(params) > 0 {
		p = "?" + params.Encode()
	}
	err := c.do(ctx, http.MethodGet, "/v1/emails"+p, nil, nil, &out)
	return out, err
}

type Event struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
}

type ListEventsResponse struct {
	Data []Event `json:"data"`
}

func (c *Client) ListEvents(ctx context.Context, params url.Values) (ListEventsResponse, error) {
	var out ListEventsResponse
	p := ""
	if len(params) > 0 {
		p = "?" + params.Encode()
	}
	err := c.do(ctx, http.MethodGet, "/v1/events"+p, nil, nil, &out)
	return out, err
}

type InstanceHealth struct {
	Status  string `json:"status"`
	Version string `json:"version"`
}

func (c *Client) InstanceHealth(ctx context.Context) (InstanceHealth, error) {
	var out InstanceHealth
	err := c.do(ctx, http.MethodGet, "/v1/instance/health", nil, nil, &out)
	return out, err
}
