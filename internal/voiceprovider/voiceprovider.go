// Package voiceprovider implements clean-room outbound voice call adapters
// (twilio, telnyx, plivo, and generic self-hosted HTTP SIP bridges) using only
// the Go standard library.
package voiceprovider

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Twilio webhook signatures use HMAC-SHA1 per Twilio docs.
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// MaxRecordingBytes bounds proxied call recordings to protect server memory.
const MaxRecordingBytes = 25 << 20

// Credentials holds decrypted per-sender provider secrets.
type Credentials struct {
	AccountSID     string `json:"account_sid,omitempty"`
	AuthToken      string `json:"auth_token,omitempty"`
	APIKey         string `json:"api_key,omitempty"`
	AuthID         string `json:"auth_id,omitempty"`
	ConnectionID   string `json:"connection_id,omitempty"`
	PublicKey      string `json:"public_key,omitempty"`
	Username       string `json:"username,omitempty"`
	Password       string `json:"password,omitempty"`
	CallbackSecret string `json:"callback_secret,omitempty"`
}

// Config holds non-secret per-sender provider settings.
type Config struct {
	BaseURL   string `json:"base_url,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
	AuthStyle string `json:"auth_style,omitempty"` // "bearer" | "basic" | "none"
	AnswerURL string `json:"answer_url,omitempty"`
}

// DialRequest describes one outbound programmable voice call.
type DialRequest struct {
	ID                string
	From              string
	To                string
	TTSText           string
	TTSVoice          string
	TTSLanguage       string
	AudioURL          string
	Record            bool
	StatusCallbackURL string
}

// DialResult is returned after a provider accepts a dial request.
type DialResult struct {
	ProviderCallID string
	Status         string
}

// Sender dials outbound calls and optionally fetches call recordings.
type Sender interface {
	Name() string
	Dial(ctx context.Context, req DialRequest) (DialResult, error)
	FetchRecording(ctx context.Context, recordingURL string) (body []byte, contentType string, err error)
}

// Error classifies a dial failure for worker retry decisions.
type Error struct {
	Transient bool
	Err       error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func Transient(err error) error { return &Error{Transient: true, Err: err} }
func Permanent(err error) error { return &Error{Transient: false, Err: err} }

func IsTransient(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Transient
}

func IsPermanent(err error) bool {
	var e *Error
	return errors.As(err, &e) && !e.Transient
}

func defaultClient(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// sameOrigin reports whether two URLs share scheme and host (including port).
func sameOrigin(a, b string) bool {
	ua, errA := url.Parse(strings.TrimSpace(a))
	ub, errB := url.Parse(strings.TrimSpace(b))
	if errA != nil || errB != nil || ua.Host == "" || ua.Scheme == "" || ub.Scheme == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// providerHostAllowed reports whether rawURL points at the configured API
// base origin or an official HTTPS provider domain. Recording fetches only
// carry provider credentials to those origins: a callback-controlled or
// compromised recording URL on any other host gets an unauthenticated GET.
func providerHostAllowed(rawURL, baseURL string, officialDomains ...string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	if baseURL != "" && sameOrigin(rawURL, baseURL) {
		return true
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, domain := range officialDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func readRecordingBody(resp *http.Response) ([]byte, string, error) {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("recording HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxRecordingBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > MaxRecordingBytes {
		return nil, "", fmt.Errorf("recording exceeds %d bytes", MaxRecordingBytes)
	}
	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if ct == "" {
		ct = "audio/mpeg"
	}
	return data, ct, nil
}

// New builds a voice Sender for kind in {twilio, telnyx, plivo, http}.
func New(kind string, creds Credentials, cfg Config, from string, client *http.Client) (Sender, error) {
	switch kind {
	case "twilio":
		return NewTwilio(TwilioConfig{
			AccountSID: creds.AccountSID,
			AuthToken:  creds.AuthToken,
			BaseURL:    cfg.BaseURL,
			From:       from,
			HTTPClient: client,
		})
	case "telnyx":
		return NewTelnyx(TelnyxConfig{
			APIKey:       creds.APIKey,
			ConnectionID: creds.ConnectionID,
			BaseURL:      cfg.BaseURL,
			From:         from,
			HTTPClient:   client,
		})
	case "plivo":
		return NewPlivo(PlivoConfig{
			AuthID:     creds.AuthID,
			AuthToken:  creds.AuthToken,
			BaseURL:    cfg.BaseURL,
			AnswerURL:  cfg.AnswerURL,
			From:       from,
			HTTPClient: client,
		})
	case "http":
		return NewHTTP(HTTPConfig{
			Endpoint:   cfg.Endpoint,
			AuthStyle:  cfg.AuthStyle,
			APIKey:     creds.APIKey,
			Username:   creds.Username,
			Password:   creds.Password,
			From:       from,
			HTTPClient: client,
		})
	default:
		return nil, fmt.Errorf("unknown voice sender kind %q", kind)
	}
}

// VerifyTwilioSignature verifies X-Twilio-Signature (base64 HMAC-SHA1 over
// fullURL + sorted POST form key/value pairs) in constant time.
func VerifyTwilioSignature(authToken, fullURL string, params url.Values, sigHeader string) bool {
	if authToken == "" || strings.TrimSpace(sigHeader) == "" {
		return false
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(fullURL)
	for _, k := range keys {
		vals := append([]string{}, params[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(b.String()))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(sigHeader)))
}

// VerifyHTTPSignature checks X-Herald-Signature (hex HMAC-SHA256, optional
// "sha256=" prefix) over raw request body bytes in constant time.
func VerifyHTTPSignature(secret string, body []byte, sigHeader string) bool {
	if secret == "" {
		return false
	}
	got := strings.TrimSpace(sigHeader)
	got = strings.TrimPrefix(got, "sha256=")
	if got == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(got)), []byte(expected))
}
