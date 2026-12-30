// Package postmaster polls the Google Postmaster Tools API v2 for daily
// aggregate domain metrics (spam rate, authentication, delivery errors and
// TLS encryption) and stores them as deliverability snapshots. It never
// reads message content or recipient data.
package postmaster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultBaseURL  = "https://gmailpostmastertools.googleapis.com"
	defaultTokenURL = "https://oauth2.googleapis.com/token"
)

// Client is a minimal OAuth2 client for the Postmaster Tools API v2.
type Client struct {
	clientID     string
	clientSecret string
	refreshToken string
	baseURL      string
	tokenURL     string
	httpClient   *http.Client
	now          func() time.Time

	mu           sync.Mutex
	accessToken  string
	tokenExpires time.Time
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
		if u = strings.TrimRight(strings.TrimSpace(u), "/"); u != "" {
			cl.baseURL = u
		}
	}
}

func WithTokenURL(u string) Option {
	return func(cl *Client) {
		if u = strings.TrimSpace(u); u != "" {
			cl.tokenURL = u
		}
	}
}

func WithClientClock(now func() time.Time) Option {
	return func(cl *Client) {
		if now != nil {
			cl.now = now
		}
	}
}

// NewClient builds a Postmaster Tools client. Empty credentials are rejected
// by the worker setup rather than here so tests can construct fakes freely.
func NewClient(clientID, clientSecret, refreshToken string, opts ...Option) *Client {
	c := &Client{
		clientID:     strings.TrimSpace(clientID),
		clientSecret: strings.TrimSpace(clientSecret),
		refreshToken: strings.TrimSpace(refreshToken),
		baseURL:      defaultBaseURL,
		tokenURL:     defaultTokenURL,
		httpClient:   &http.Client{Timeout: 30 * time.Second},
		now:          time.Now,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func (c *Client) token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accessToken != "" && c.tokenExpires.After(c.now().Add(time.Minute)) {
		return c.accessToken, nil
	}
	form := url.Values{
		"client_id":     {c.clientID},
		"client_secret": {c.clientSecret},
		"refresh_token": {c.refreshToken},
		"grant_type":    {"refresh_token"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("postmaster token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("postmaster token exchange: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read postmaster token response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("postmaster token exchange: %s: %s", resp.Status, truncate(string(body)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode postmaster token response: %w", err)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("postmaster token exchange returned no access_token")
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	c.accessToken = out.AccessToken
	c.tokenExpires = c.now().Add(ttl)
	return c.accessToken, nil
}

func (c *Client) call(ctx context.Context, method, path string, body any) ([]byte, error) {
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode postmaster request: %w", err)
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := c.token(ctx)
		if err != nil {
			return nil, err
		}
		var rdr io.Reader
		if payload != nil {
			rdr = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
		if err != nil {
			return nil, fmt.Errorf("postmaster request: %w", err)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("postmaster API %s %s: %w", method, path, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read postmaster response: %w", readErr)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			c.mu.Lock()
			c.accessToken = ""
			c.tokenExpires = time.Time{}
			c.mu.Unlock()
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("postmaster API %s %s: %s: %s", method, path, resp.Status, truncate(string(data)))
		}
		return data, nil
	}
	return nil, fmt.Errorf("postmaster API %s %s: unauthorized after refresh", method, path)
}

func truncate(s string) string {
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

// Domains returns the domains registered in Postmaster Tools by this Google
// account, normalized to lower-case DNS names.
func (c *Client) Domains(ctx context.Context) ([]string, error) {
	var out []string
	pageToken := ""
	for {
		q := url.Values{"pageSize": {"200"}}
		if pageToken != "" {
			q.Set("pageToken", pageToken)
		}
		data, err := c.call(ctx, http.MethodGet, "/v2/domains?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Domains []struct {
				Name string `json:"name"`
			} `json:"domains"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, fmt.Errorf("decode postmaster domains: %w", err)
		}
		for _, d := range resp.Domains {
			name := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(d.Name, "domains/"), "."))
			if name != "" {
				out = append(out, name)
			}
		}
		if resp.NextPageToken == "" || resp.NextPageToken == pageToken {
			break
		}
		pageToken = resp.NextPageToken
	}
	sort.Strings(out)
	return out, nil
}

// DailyStats is the aggregate Postmaster metric map for one UTC day.
type DailyStats struct {
	Date   time.Time
	Values map[string]any
}

func apiDate(t time.Time) map[string]int {
	return map[string]int{"year": t.Year(), "month": int(t.Month()), "day": t.Day()}
}

func metricDefinitions() []map[string]any {
	return []map[string]any{
		{"name": "spam_rate", "baseMetric": map[string]any{"standardMetric": "SPAM_RATE"}},
		{"name": "auth_spf", "baseMetric": map[string]any{"standardMetric": "AUTH_SUCCESS_RATE"}, "filter": `auth_type = "spf"`},
		{"name": "auth_dkim", "baseMetric": map[string]any{"standardMetric": "AUTH_SUCCESS_RATE"}, "filter": `auth_type = "dkim"`},
		{"name": "auth_dmarc", "baseMetric": map[string]any{"standardMetric": "AUTH_SUCCESS_RATE"}, "filter": `auth_type = "dmarc"`},
		{"name": "delivery_error_rate", "baseMetric": map[string]any{"standardMetric": "DELIVERY_ERROR_RATE"}},
		{"name": "tls_encryption_rate_outbound", "baseMetric": map[string]any{"standardMetric": "TLS_ENCRYPTION_RATE"}, "filter": `traffic_direction = "outbound"`},
	}
}

func statValue(v map[string]any) any {
	for _, key := range []string{"doubleValue", "floatValue"} {
		if f, ok := v[key].(float64); ok {
			return f
		}
	}
	if s, ok := v["intValue"].(string); ok {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n
		}
		return s
	}
	if s, ok := v["stringValue"].(string); ok {
		return s
	}
	if sl, ok := v["stringList"].(map[string]any); ok {
		return sl["values"]
	}
	return nil
}

// QueryDailyStats queries daily metrics for one domain over an inclusive UTC
// date range. Days with no returned rows are omitted.
func (c *Client) QueryDailyStats(ctx context.Context, domain string, start, end time.Time) ([]DailyStats, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	byDay := map[string]*DailyStats{}
	pageToken := ""
	for {
		body := map[string]any{
			"metricDefinitions": metricDefinitions(),
			"timeQuery": map[string]any{
				"dateRanges": map[string]any{
					"dateRanges": []map[string]any{{
						"start": apiDate(start),
						"end":   apiDate(end),
					}},
				},
			},
			"aggregationGranularity": "DAILY",
			"pageSize":               200,
		}
		if pageToken != "" {
			body["pageToken"] = pageToken
		}
		path := "/v2/domains/" + url.PathEscape(domain) + "/domainStats:query"
		data, err := c.call(ctx, http.MethodPost, path, body)
		if err != nil {
			return nil, err
		}
		var resp struct {
			DomainStats []struct {
				Metric string         `json:"metric"`
				Value  map[string]any `json:"value"`
				Date   struct {
					Year  int `json:"year"`
					Month int `json:"month"`
					Day   int `json:"day"`
				} `json:"date"`
			} `json:"domainStats"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, fmt.Errorf("decode postmaster stats: %w", err)
		}
		for _, row := range resp.DomainStats {
			if row.Date.Year == 0 || row.Date.Month == 0 || row.Date.Day == 0 {
				continue
			}
			day := time.Date(row.Date.Year, time.Month(row.Date.Month), row.Date.Day, 0, 0, 0, 0, time.UTC)
			key := day.Format("2006-01-02")
			ds := byDay[key]
			if ds == nil {
				ds = &DailyStats{Date: day, Values: map[string]any{}}
				byDay[key] = ds
			}
			if v := statValue(row.Value); v != nil {
				ds.Values[row.Metric] = v
			}
		}
		if resp.NextPageToken == "" || resp.NextPageToken == pageToken {
			break
		}
		pageToken = resp.NextPageToken
	}
	out := make([]DailyStats, 0, len(byDay))
	for _, ds := range byDay {
		out = append(out, *ds)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date.Before(out[j].Date) })
	return out, nil
}
