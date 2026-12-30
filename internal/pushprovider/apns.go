package pushprovider

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	gotime "time"
)

// APNSConfig configures one Apple Push Notification service sender.
// Auth is a locally signed ES256 JWT (the .p8 key); Apple requires
// HTTP/2, which the stdlib transport negotiates automatically over
// TLS (ALPN) for https URLs.
type APNSConfig struct {
	TeamID     string
	KeyID      string
	BundleID   string
	Production bool
	// PrivateKeyPEM is the .p8 EC private key (PEM).
	PrivateKeyPEM string
	// BaseURL overrides the API base (tests); empty derives
	// api.push.apple.com (production) or api.sandbox.push.apple.com.
	BaseURL string
}

func (c APNSConfig) baseURL() string {
	if c.BaseURL != "" {
		return strings.TrimSuffix(c.BaseURL, "/")
	}
	if c.Production {
		return "https://api.push.apple.com"
	}
	return "https://api.sandbox.push.apple.com"
}

// ParseAPNSKey reads a PEM EC private key (.p8 is PKCS#8).
func ParseAPNSKey(raw string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	der := []byte(raw)
	if block != nil {
		der = block.Bytes
	}
	if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return nil, errors.New("apns private key is not an EC key")
		}
		return ec, nil
	}
	k, err := x509.ParseECPrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("apns private key: %w", err)
	}
	return k, nil
}

// APNSSender delivers to APNs device tokens over HTTP/2.
type APNSSender struct {
	cfg        APNSConfig
	key        *ecdsa.PrivateKey
	httpClient *http.Client
	now        func() gotime.Time

	mu     sync.Mutex
	jwt    string
	jwtExp gotime.Time
}

func NewAPNSSender(cfg APNSConfig, client *http.Client) (*APNSSender, error) {
	if strings.TrimSpace(cfg.TeamID) == "" {
		return nil, errors.New("apns sender needs config.team_id")
	}
	if strings.TrimSpace(cfg.KeyID) == "" {
		return nil, errors.New("apns sender needs config.key_id")
	}
	if strings.TrimSpace(cfg.BundleID) == "" {
		return nil, errors.New("apns sender needs config.bundle_id")
	}
	if strings.TrimSpace(cfg.PrivateKeyPEM) == "" {
		return nil, errors.New("apns sender needs credentials.private_key")
	}
	key, err := ParseAPNSKey(cfg.PrivateKeyPEM)
	if err != nil {
		return nil, err
	}
	if key.Curve != elliptic.P256() {
		return nil, errors.New("apns private key must be P-256")
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * gotime.Second}
	}
	return &APNSSender{cfg: cfg, key: key, httpClient: client, now: gotime.Now}, nil
}

// signJWT mints (or reuses a cached) ES256 provider JWT. Apple asks
// clients to refresh between 20 and 60 minutes; we cache ~50.
func (s *APNSSender) signJWT(force bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !force && s.jwt != "" && s.now().Before(s.jwtExp) {
		return s.jwt, nil
	}
	header, _ := json.Marshal(map[string]any{"alg": "ES256", "kid": s.cfg.KeyID, "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{"iss": s.cfg.TeamID, "iat": s.now().Unix()})
	h := base64.RawURLEncoding.EncodeToString(header)
	c := base64.RawURLEncoding.EncodeToString(claims)
	body := h + "." + c
	sum := sha256.Sum256([]byte(body))
	r, sv, err := ecdsa.Sign(rand.Reader, s.key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 0, 64)
	sig = append(sig, pad32(r.Bytes())...)
	sig = append(sig, pad32(sv.Bytes())...)
	s.jwt = body + "." + base64.RawURLEncoding.EncodeToString(sig)
	s.jwtExp = s.now().Add(50 * gotime.Minute)
	return s.jwt, nil
}

// TestConnection is a local-only probe: it parses the key and signs a
// JWT. Apple is not contacted, so a pass proves key/ids, not
// reachability.
func (s *APNSSender) TestConnection(_ context.Context) error {
	_, err := s.signJWT(true)
	return err
}

// APNSMessage is one alert notification for one device token.
// The hint fields mirror Message; zero values preserve prior behaviour.
type APNSMessage struct {
	Token     string
	Title     string
	Body      string
	URL       string
	MessageID string

	TTLSeconds     int
	Urgency        string
	Topic          string
	Icon           string
	Badge          string
	Data           map[string]string
	Silent         bool
	MutableContent bool
}

// APNSMessageFrom builds an APNSMessage from the generic Message.
func APNSMessageFrom(m Message) APNSMessage {
	return APNSMessage{
		Token: m.Token, Title: m.Title, Body: m.Body, URL: m.URL, MessageID: m.MessageID,
		TTLSeconds: m.TTLSeconds, Urgency: m.Urgency, Topic: m.Topic, Icon: m.Icon,
		Badge: m.Badge, Data: m.Data, Silent: m.Silent, MutableContent: m.MutableContent,
	}
}

// Send delivers one message; the returned id is the apns-id response
// header. Error mapping: 410 (and 400 with reason BadDeviceToken) ->
// gone; ExpiredProviderToken/InvalidProviderToken retried once with a
// fresh JWT, then permanent; other 4xx -> permanent; 429/5xx and
// network errors -> transient.
func (s *APNSSender) Send(ctx context.Context, msg APNSMessage) (string, error) {
	id, err := s.sendOnce(ctx, msg, false)
	if err == nil {
		return id, nil
	}
	if strings.Contains(err.Error(), "ExpiredProviderToken") || strings.Contains(err.Error(), "InvalidProviderToken") {
		return s.sendOnce(ctx, msg, true)
	}
	return "", err
}

func (s *APNSSender) sendOnce(ctx context.Context, msg APNSMessage, forceJWT bool) (string, error) {
	token, err := s.signJWT(forceJWT)
	if err != nil {
		return "", &PermanentError{Err: fmt.Errorf("apns sign jwt: %w", err)}
	}
	aps := map[string]any{
		"alert": map[string]string{"title": msg.Title, "body": msg.Body},
		"sound": "default",
	}
	if b, ok := badgeInt(msg.Badge); ok {
		aps["badge"] = b
	}
	if msg.MutableContent {
		aps["mutable-content"] = 1
	}
	if msg.Silent {
		aps["content-available"] = 1
	}
	payload := map[string]any{"aps": aps, "herald_message_id": msg.MessageID}
	if msg.URL != "" {
		payload["url"] = msg.URL
	}
	for k, v := range msg.Data {
		payload[k] = v
	}
	raw, _ := json.Marshal(payload)
	if strings.TrimSpace(msg.Token) == "" {
		return "", &PermanentError{Err: errors.New("apns device token is empty")}
	}
	endpoint := s.cfg.baseURL() + "/3/device/" + url.PathEscape(msg.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", &PermanentError{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("apns-topic", s.cfg.BundleID)
	req.Header.Set("apns-push-type", "alert")
	priority := "10"
	if msg.Urgency == "low" || msg.Urgency == "very-low" {
		priority = "5"
	}
	req.Header.Set("apns-priority", priority)
	if msg.TTLSeconds > 0 {
		req.Header.Set("apns-expiration", fmt.Sprintf("%d", s.now().Add(gotime.Duration(msg.TTLSeconds)*gotime.Second).Unix()))
	}
	if msg.Topic != "" {
		req.Header.Set("apns-collapse-id", msg.Topic)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", &TransientError{Err: fmt.Errorf("apns send: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusOK {
		return resp.Header.Get("apns-id"), nil
	}
	var apnsErr struct {
		Reason      string `json:"reason"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(body, &apnsErr)
	reason := apnsErr.Reason
	if reason == "" {
		reason = truncate(string(body), 200)
	}
	switch {
	case resp.StatusCode == http.StatusGone:
		return "", &GoneError{Status: resp.StatusCode}
	case resp.StatusCode == http.StatusBadRequest && apnsErr.Reason == "BadDeviceToken":
		// Apple answers BadDeviceToken with 400 in some cases and 410
		// in others; both mean the token will never deliver again.
		return "", &GoneError{Status: resp.StatusCode}
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return "", &TransientError{Err: fmt.Errorf("apns HTTP %d %s: %s", resp.StatusCode, reason, apnsErr.Description)}
	default:
		return "", &PermanentError{Err: fmt.Errorf("apns HTTP %d %s: %s", resp.StatusCode, reason, apnsErr.Description)}
	}
}
