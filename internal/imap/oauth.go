package imap

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OAuth2 token endpoints. Gmail and Microsoft 365 are the two provider
// shapes this slice supports; both take a standard OAuth2 refresh-token
// grant (grant_type=refresh_token) and answer JSON with access_token
// and, when the grant rotates, a new refresh_token.
const (
	GoogleTokenURL    = "https://oauth2.googleapis.com/token"
	MicrosoftTokenURL = "https://login.microsoftonline.com/common/oauth2/v2.0/token"

	// MicrosoftTokenScope is requested on the refresh grant for the
	// common endpoint: without it the v2.0 token endpoint cannot know
	// the IMAP access is wanted. Google's refresh grant carries the
	// scopes the original grant was issued for, so it sends none.
	MicrosoftTokenScope = "https://outlook.office365.com/IMAP.AccessAsUser.All offline_access"
)

// OAuthProvider names a token-endpoint shape.
type OAuthProvider string

const (
	OAuthGoogle    OAuthProvider = "google"
	OAuthMicrosoft OAuthProvider = "microsoft"
)

// Credential values for oauth_provider (stored in the sealed blob).
const (
	OAuthProviderGoogle    = "google"
	OAuthProviderMicrosoft = "microsoft"
)

// TokenURL returns the provider's refresh-token endpoint.
func (p OAuthProvider) TokenURL() string {
	if p == OAuthMicrosoft {
		return MicrosoftTokenURL
	}
	return GoogleTokenURL
}

// InferOAuthProvider guesses the provider from the IMAP host when the
// stored credentials do not name one. Empty means "cannot tell" — the
// caller must skip the source rather than guessing an endpoint.
func InferOAuthProvider(host string) OAuthProvider {
	h := strings.ToLower(host)
	switch {
	case strings.Contains(h, "gmail") || strings.Contains(h, "google"):
		return OAuthGoogle
	case strings.Contains(h, "outlook") || strings.Contains(h, "office365") ||
		strings.Contains(h, "microsoft") || strings.Contains(h, "live.com"):
		return OAuthMicrosoft
	}
	return ""
}

// ResolveOAuthProvider applies the stored provider name (if any) over
// host inference. An unrecognised stored value resolves to "".
func ResolveOAuthProvider(stored, host string) OAuthProvider {
	switch OAuthProvider(strings.ToLower(strings.TrimSpace(stored))) {
	case OAuthGoogle:
		return OAuthGoogle
	case OAuthMicrosoft:
		return OAuthMicrosoft
	case "":
		return InferOAuthProvider(host)
	}
	return ""
}

// TokenResult is one refresh-token exchange.
type TokenResult struct {
	AccessToken  string
	RefreshToken string // non-empty only when the provider rotated it
}

// ExchangeRefreshToken spends one refresh token at the provider's token
// endpoint. The HTTP client is the caller's (netguard-guarded in
// production, a test fake in tests); endpoint overrides it entirely,
// which is the test seam for httptest servers.
func ExchangeRefreshToken(ctx context.Context, client *http.Client, endpoint string, provider OAuthProvider, clientID, clientSecret, refreshToken string) (TokenResult, error) {
	if clientID == "" || clientSecret == "" || refreshToken == "" {
		return TokenResult{}, errors.New("imap oauth: client id, client secret and refresh token are required")
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	// Never follow redirects on the token endpoint: the POST body holds the
	// client secret and refresh token, which Go would re-send to the new host.
	cloned := *client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &cloned
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"refresh_token": {refreshToken},
	}
	if provider == OAuthMicrosoft {
		form.Set("scope", MicrosoftTokenScope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return TokenResult{}, fmt.Errorf("imap oauth token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return TokenResult{}, fmt.Errorf("imap oauth token exchange: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return TokenResult{}, fmt.Errorf("imap oauth token response: %w", err)
	}
	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		Error        string `json:"error"`
	}
	_ = json.Unmarshal(body, &payload)
	if resp.StatusCode != http.StatusOK {
		detail := payload.Error
		if detail == "" {
			detail = http.StatusText(resp.StatusCode)
		}
		return TokenResult{}, fmt.Errorf("imap oauth token endpoint refused the refresh (status %d, %s)", resp.StatusCode, detail)
	}
	if payload.AccessToken == "" {
		return TokenResult{}, errors.New("imap oauth token endpoint returned no access token")
	}
	return TokenResult{AccessToken: payload.AccessToken, RefreshToken: payload.RefreshToken}, nil
}

// XOAUTH2Payload builds the SASL initial-response payload:
// "user=<username>\x01auth=Bearer <access token>\x01\x01", base64-coded
// for the AUTHENTICATE line. The username must not contain the SASL
// separator or line breaks (it is the mailbox address).
func XOAUTH2Payload(username, accessToken string) (string, error) {
	if strings.ContainsAny(username, "\x01\r\n\x00") || strings.ContainsAny(accessToken, "\x01\r\n\x00") {
		return "", errors.New("imap: username or access token contains a separator or line break")
	}
	plain := "user=" + username + "\x01auth=Bearer " + accessToken + "\x01\x01"
	return base64.StdEncoding.EncodeToString([]byte(plain)), nil
}
