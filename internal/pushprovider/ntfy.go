package pushprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// validNtfyTopic keeps the topic a single safe path segment. ntfy topics
// allow letters, digits, underscore and hyphen (up to 64 chars); rejecting
// path/query characters stops a caller-supplied topic from rewriting the
// request target or steering the bearer token at another endpoint.
func validNtfyTopic(topic string) bool {
	if len(topic) == 0 || len(topic) > 64 {
		return false
	}
	for i := 0; i < len(topic); i++ {
		c := topic[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// NtfyConfig configures the self-hosted ntfy adapter. Auth is an
// optional Bearer token or Basic credentials.
type NtfyConfig struct {
	ServerURL  string // e.g. https://ntfy.sh or a self-hosted origin
	Topic      string // default topic; Message.Topic wins per send
	Token      string
	Username   string
	Password   string
	HTTPClient *http.Client
}

type NtfySender struct {
	cfg    NtfyConfig
	client *http.Client
}

func NewNtfySender(cfg NtfyConfig) (*NtfySender, error) {
	if strings.TrimSpace(cfg.ServerURL) == "" {
		return nil, fmt.Errorf("ntfy needs a server URL")
	}
	cfg.ServerURL = strings.TrimRight(cfg.ServerURL, "/")
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &NtfySender{cfg: cfg, client: client}, nil
}

func (s *NtfySender) authorize(req *http.Request) {
	if s.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.Token)
		return
	}
	if s.cfg.Username != "" {
		req.SetBasicAuth(s.cfg.Username, s.cfg.Password)
	}
}

func ntfyPriority(urgency string) string {
	switch urgency {
	case "very-low":
		return "1"
	case "low":
		return "2"
	case "normal":
		return "3"
	case "high":
		return "5"
	}
	return "3"
}

// Send publishes m.Body to POST <ServerURL>/<Topic> with Title,
// Priority, Tags, Click and Icon headers when set.
func (s *NtfySender) Send(ctx context.Context, m Message) (string, error) {
	topic := m.Topic
	if topic == "" {
		topic = s.cfg.Topic
	}
	if topic == "" {
		return "", &PermanentError{Err: fmt.Errorf("ntfy needs a topic")}
	}
	if !validNtfyTopic(topic) {
		return "", &PermanentError{Err: fmt.Errorf("ntfy topic must be 1-64 chars of letters, digits, underscore or hyphen")}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.ServerURL+"/"+topic, strings.NewReader(m.Body))
	if err != nil {
		return "", &PermanentError{Err: err}
	}
	s.authorize(req)
	if m.Title != "" {
		req.Header.Set("Title", m.Title)
	}
	req.Header.Set("Priority", ntfyPriority(m.Urgency))
	if m.Icon != "" {
		req.Header.Set("Icon", m.Icon)
	}
	if m.URL != "" {
		req.Header.Set("Click", m.URL)
	}
	if len(m.Data) > 0 {
		if tags, ok := m.Data["tags"]; ok && tags != "" {
			req.Header.Set("Tags", tags)
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", &TransientError{Err: fmt.Errorf("ntfy send: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var out struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(body, &out)
		if out.ID != "" {
			return out.ID, nil
		}
		return "ntfy-accepted", nil
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", &TransientError{Err: fmt.Errorf("ntfy HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))}
	}
	return "", &PermanentError{Err: fmt.Errorf("ntfy HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))}
}

// TestConnection probes the server root; no topic is required.
func (s *NtfySender) TestConnection(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.ServerURL+"/", nil)
	if err != nil {
		return &PermanentError{Err: err}
	}
	s.authorize(req)
	resp, err := s.client.Do(req)
	if err != nil {
		return &TransientError{Err: fmt.Errorf("ntfy connect: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return &TransientError{Err: fmt.Errorf("ntfy probe HTTP %d", resp.StatusCode)}
	default:
		return &PermanentError{Err: fmt.Errorf("ntfy probe HTTP %d", resp.StatusCode)}
	}
}
