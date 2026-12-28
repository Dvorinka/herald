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
	Project    string // optional Herald-Project slug; empty = the key's project
	HTTPClient *http.Client
}

// Option configures a Client built by NewWithOptions.
type Option func(*Client)

// WithProject selects the project slug sent as Herald-Project on every
// request (server-side, the key must have access to that project).
func WithProject(slug string) Option {
	return func(c *Client) { c.Project = slug }
}

func New(baseURL, apiKey string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey, HTTPClient: http.DefaultClient}
}

func NewWithOptions(baseURL, apiKey string, opts ...Option) *Client {
	c := New(baseURL, apiKey)
	for _, o := range opts {
		o(c)
	}
	return c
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

type Attachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
	Content     string `json:"content,omitempty"`
	URL         string `json:"url,omitempty"`
}

type SendEmailRequest struct {
	From            string            `json:"from"`
	To              []string          `json:"to"`
	Subject         string            `json:"subject,omitempty"`
	HTML            string            `json:"html,omitempty"`
	Text            string            `json:"text,omitempty"`
	ReplyTo         string            `json:"reply_to,omitempty"`
	MessageID       string            `json:"message_id,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	Tags            map[string]string `json:"tags,omitempty"`
	CC              []string          `json:"cc,omitempty"`
	BCC             []string          `json:"bcc,omitempty"`
	ScheduledAt     *time.Time        `json:"scheduled_at,omitempty"`
	Attachments     []Attachment      `json:"attachments,omitempty"`
	TopicID         string            `json:"topic_id,omitempty"`
	TemplateID      string            `json:"template_id,omitempty"`
	TemplateVersion *int              `json:"template_version,omitempty"`
	Variables       map[string]any    `json:"variables,omitempty"`
}

type SendEmailResponse struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Mode      string `json:"mode,omitempty"`
	MessageID string `json:"message_id,omitempty"`
}

type EmailHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Email struct {
	ID        string            `json:"id"`
	MessageID string            `json:"message_id,omitempty"`
	Status    string            `json:"status"`
	From      string            `json:"from"`
	To        []string          `json:"to"`
	Subject   string            `json:"subject"`
	Headers   []EmailHeader     `json:"headers,omitempty"`
	Tags      map[string]string `json:"tags,omitempty"`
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
	if c.Project != "" {
		req.Header.Set("Herald-Project", c.Project)
	}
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
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var wrap struct {
			Error Error `json:"error"`
		}
		_ = json.Unmarshal(data, &wrap)
		wrap.Error.Status = resp.StatusCode
		if wrap.Error.Code == "" {
			wrap.Error.Code = "unknown"
			wrap.Error.Message = strings.TrimSpace(string(data))
		}
		return &wrap.Error
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func query(params url.Values) string {
	if len(params) > 0 {
		return "?" + params.Encode()
	}
	return ""
}

func idemExtra(key string) map[string]string {
	if key != "" {
		return map[string]string{"Idempotency-Key": key}
	}
	return nil
}

// SendEmail queues an email (POST /v1/emails). With a non-empty
// idempotencyKey the Idempotency-Key header is sent, so a retry with the
// same key and payload returns the original email instead of duplicating.
func (c *Client) SendEmail(ctx context.Context, req SendEmailRequest, idempotencyKey string) (SendEmailResponse, error) {
	var out SendEmailResponse
	err := c.do(ctx, http.MethodPost, "/v1/emails", req, idemExtra(idempotencyKey), &out)
	return out, err
}

func (c *Client) GetEmail(ctx context.Context, id string) (Email, error) {
	var out Email
	err := c.do(ctx, http.MethodGet, "/v1/emails/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

type ListEmailsResponse struct {
	Data       []Email `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

func (c *Client) ListEmails(ctx context.Context, params url.Values) (ListEmailsResponse, error) {
	var out ListEmailsResponse
	err := c.do(ctx, http.MethodGet, "/v1/emails"+query(params), nil, nil, &out)
	return out, err
}

// BatchEmailItem is one entry of POST /v1/emails/batch: a send plus its
// per-item idempotency key.
type BatchEmailItem struct {
	SendEmailRequest
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// BatchSend queues many emails (POST /v1/emails/batch).
func (c *Client) BatchSend(ctx context.Context, emails []BatchEmailItem) (BatchSendResponse, error) {
	var out BatchSendResponse
	err := c.do(ctx, http.MethodPost, "/v1/emails/batch", map[string]any{"emails": emails}, nil, &out)
	return out, err
}

// CancelEmail cancels a scheduled email (POST /v1/emails/{id}/cancel).
func (c *Client) CancelEmail(ctx context.Context, id string) (SendEmailResponse, error) {
	var out SendEmailResponse
	err := c.do(ctx, http.MethodPost, "/v1/emails/"+url.PathEscape(id)+"/cancel", nil, nil, &out)
	return out, err
}

// ResendEmail re-queues a copy of an email (POST /v1/emails/{id}/resend).
func (c *Client) ResendEmail(ctx context.Context, id string) (SendEmailResponse, error) {
	var out SendEmailResponse
	err := c.do(ctx, http.MethodPost, "/v1/emails/"+url.PathEscape(id)+"/resend", nil, nil, &out)
	return out, err
}

type Event struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	SubjectID string         `json:"subject_id"`
	Data      map[string]any `json:"data,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

type ListEventsResponse struct {
	Data       []Event `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

func (c *Client) ListEvents(ctx context.Context, params url.Values) (ListEventsResponse, error) {
	var out ListEventsResponse
	err := c.do(ctx, http.MethodGet, "/v1/events"+query(params), nil, nil, &out)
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

type PostureSummary struct {
	SelfHosted     int `json:"self_hosted"`
	External       int `json:"external"`
	Hybrid         int `json:"hybrid"`
	Disabled       int `json:"disabled"`
	TotalActive    int `json:"total_active"`
	SovereigntyPct int `json:"sovereignty_pct"`
}

type PostureSubsystem struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Status           string   `json:"status"`
	Active           []string `json:"active"`
	ExternalServices []string `json:"external_services"`
	SelfHostedOption string   `json:"self_hosted_option"`
	ManagePath       string   `json:"manage_path"`
}

type InstancePosture struct {
	Summary    PostureSummary     `json:"summary"`
	Subsystems []PostureSubsystem `json:"subsystems"`
}

func (c *Client) InstancePosture(ctx context.Context) (InstancePosture, error) {
	var out InstancePosture
	err := c.do(ctx, http.MethodGet, "/v1/instance/posture", nil, nil, &out)
	return out, err
}
