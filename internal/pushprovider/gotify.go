package pushprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// GotifyConfig configures the self-hosted Gotify adapter.
type GotifyConfig struct {
	ServerURL  string // e.g. https://gotify.example.com
	Token      string // X-Gotify-Key application token
	HTTPClient *http.Client
}

type GotifySender struct {
	cfg    GotifyConfig
	client *http.Client
}

func NewGotifySender(cfg GotifyConfig) (*GotifySender, error) {
	if strings.TrimSpace(cfg.ServerURL) == "" {
		return nil, fmt.Errorf("gotify needs a server URL")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, fmt.Errorf("gotify needs a token")
	}
	cfg.ServerURL = strings.TrimRight(cfg.ServerURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &GotifySender{cfg: cfg, client: client}, nil
}

func gotifyPriority(urgency string) int {
	switch urgency {
	case "very-low":
		return 1
	case "low":
		return 3
	case "normal":
		return 5
	case "high":
		return 9
	}
	return 5
}

type gotifySendRequest struct {
	Title    string         `json:"title"`
	Message  string         `json:"message"`
	Priority int            `json:"priority,omitempty"`
	Extras   map[string]any `json:"extras,omitempty"`
}

// Send posts {title, message, priority, extras} to
// <ServerURL>/message with the X-Gotify-Key header.
func (s *GotifySender) Send(ctx context.Context, m Message) (string, error) {
	reqBody := gotifySendRequest{
		Title: m.Title, Message: m.Body, Priority: gotifyPriority(m.Urgency),
	}
	if m.URL != "" || m.Icon != "" || m.Badge != "" || len(m.Data) > 0 || m.MessageID != "" {
		extras := map[string]any{}
		herald := map[string]any{}
		if m.URL != "" {
			herald["url"] = m.URL
		}
		if m.Icon != "" {
			herald["icon"] = m.Icon
		}
		if m.Badge != "" {
			herald["badge"] = m.Badge
		}
		if m.MessageID != "" {
			herald["message_id"] = m.MessageID
		}
		for k, v := range m.Data {
			herald[k] = v
		}
		extras["herald"] = herald
		reqBody.Extras = extras
	}
	raw, _ := json.Marshal(reqBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.ServerURL+"/message", bytes.NewReader(raw))
	if err != nil {
		return "", &PermanentError{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gotify-Key", s.cfg.Token)
	resp, err := s.client.Do(req)
	if err != nil {
		return "", &TransientError{Err: fmt.Errorf("gotify send: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var out struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(body, &out)
		if out.ID != 0 {
			return fmt.Sprintf("%d", out.ID), nil
		}
		return "gotify-accepted", nil
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", &TransientError{Err: fmt.Errorf("gotify HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))}
	}
	return "", &PermanentError{Err: fmt.Errorf("gotify HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))}
}

// TestConnection probes GET /version without sending.
func (s *GotifySender) TestConnection(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.ServerURL+"/version", nil)
	if err != nil {
		return &PermanentError{Err: err}
	}
	req.Header.Set("X-Gotify-Key", s.cfg.Token)
	resp, err := s.client.Do(req)
	if err != nil {
		return &TransientError{Err: fmt.Errorf("gotify connect: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return &TransientError{Err: fmt.Errorf("gotify probe HTTP %d", resp.StatusCode)}
	default:
		return &PermanentError{Err: fmt.Errorf("gotify probe HTTP %d", resp.StatusCode)}
	}
}
