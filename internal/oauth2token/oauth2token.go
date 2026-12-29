// Package oauth2token is a clean-room, stdlib-only OAuth2 refresh-token
// client for providers whose SMTP AUTH is XOAUTH2 (Google Workspace and
// Microsoft 365). It exchanges a refresh token for a short-lived access
// token at the provider's token endpoint and caches the result in memory
// until shortly before expiry (a 60s skew buffer absorbs clock drift and
// in-flight sends). No state leaves the process and no token is logged.
package oauth2token

import (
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

// skewBuffer is subtracted from the provider-reported expiry: a token
// with less than this much life left is refreshed instead of handed out.
const skewBuffer = 60 * time.Second

// defaultLifetime applies when the token endpoint omits expires_in.
const defaultLifetime = time.Hour

// Config describes one refresh-token grant. TokenURL overrides the
// provider endpoint (tests point it at a local server); when empty it is
// derived from Provider/TenantID.
type Config struct {
	Provider     string // "google" | "microsoft"
	TenantID     string // microsoft only: directory/tenant id (or "common"/"organizations")
	ClientID     string
	ClientSecret string
	RefreshToken string
	Scope        string // optional; microsoft endpoints usually need a scope such as https://outlook.office365.com/SMTP.Send
	TokenURL     string
	HTTPClient   *http.Client
	Now          func() time.Time
}

// Endpoint returns the token URL for a provider/tenant pair.
func Endpoint(provider, tenantID string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "microsoft", "microsoft365", "m365", "azure", "outlook":
		tenant := strings.TrimSpace(tenantID)
		if tenant == "" {
			tenant = "common"
		}
		return "https://login.microsoftonline.com/" + url.PathEscape(tenant) + "/oauth2/v2.0/token"
	default: // google
		return "https://oauth2.googleapis.com/token"
	}
}

// Source mints and caches access tokens for one Config. It is safe for
// concurrent use; concurrent refreshes collapse onto one HTTP exchange
// because the mutex is held across it (sends are infrequent relative to
// the token lifetime, and a duplicated exchange would still be correct).
type Source struct {
	cfg    Config
	client *http.Client
	now    func() time.Time

	mu     sync.Mutex
	token  string
	expiry time.Time
}

// New builds a Source from cfg.
func New(cfg Config) *Source {
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	// Token exchanges carry client_secret and refresh_token in the POST body;
	// following a redirect would re-send those credentials to another host.
	cloned := *client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Source{cfg: cfg, client: &cloned, now: now}
}

// NewGoogle is New prefilled for https://oauth2.googleapis.com/token.
func NewGoogle(clientID, clientSecret, refreshToken string) *Source {
	return New(Config{Provider: "google", ClientID: clientID, ClientSecret: clientSecret, RefreshToken: refreshToken})
}

// NewMicrosoft is New prefilled for a tenant's v2.0 token endpoint.
func NewMicrosoft(tenantID, clientID, clientSecret, refreshToken string) *Source {
	return New(Config{Provider: "microsoft", TenantID: tenantID, ClientID: clientID, ClientSecret: clientSecret, RefreshToken: refreshToken})
}

// Token returns a valid access token, refreshing when the cached one is
// expired or inside the skew buffer.
func (s *Source) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && s.now().Before(s.expiry.Add(-skewBuffer)) {
		return s.token, nil
	}
	tok, lifetime, err := s.exchange(ctx)
	if err != nil {
		return "", err
	}
	s.token = tok
	s.expiry = s.now().Add(lifetime)
	return tok, nil
}

// TokenSource matches the SMTP provider's OAuthTokenSource signature.
func (s *Source) TokenSource(ctx context.Context) (string, error) {
	return s.Token(ctx)
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
	TokenType   string `json:"token_type"`
}

func (s *Source) exchange(ctx context.Context) (string, time.Duration, error) {
	endpoint := strings.TrimSpace(s.cfg.TokenURL)
	if endpoint == "" {
		endpoint = Endpoint(s.cfg.Provider, s.cfg.TenantID)
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {s.cfg.RefreshToken},
		"client_id":     {s.cfg.ClientID},
		"client_secret": {s.cfg.ClientSecret},
	}
	if scope := strings.TrimSpace(s.cfg.Scope); scope != "" {
		form.Set("scope", scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, fmt.Errorf("oauth2 token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("oauth2 token exchange: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", 0, fmt.Errorf("oauth2 token exchange: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", 0, fmt.Errorf("oauth2 token exchange: %s", resp.Status)
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return "", 0, fmt.Errorf("oauth2 token exchange: parse response: %w", err)
	}
	if tr.AccessToken == "" {
		return "", 0, fmt.Errorf("oauth2 token exchange: response has no access_token")
	}
	lifetime := defaultLifetime
	if tr.ExpiresIn > 0 {
		lifetime = time.Duration(tr.ExpiresIn) * time.Second
	}
	return tr.AccessToken, lifetime, nil
}
