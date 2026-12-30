package pushprovider

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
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
	"regexp"
	"strings"
	"sync"
	gotime "time"
)

// FCMConfig configures one Firebase Cloud Messaging sender (HTTP v1
// API). Auth is the standard OAuth2 service-account flow done with the
// stdlib only: sign an RS256 JWT with the service-account RSA key,
// exchange it at TokenURI for a bearer token, cache it to expiry.
type FCMConfig struct {
	ProjectID string
	Email     string // service-account client_email
	// PrivateKeyPEM is the PEM-encoded RSA private key from the
	// service-account JSON.
	PrivateKeyPEM string
	// TokenURI overrides the OAuth2 token endpoint (tests).
	TokenURI string
	// SendURL overrides the full messages:send URL (tests). Empty
	// builds https://fcm.googleapis.com/v1/projects/{ProjectID}/messages:send.
	SendURL string
}

func (c FCMConfig) tokenURI() string {
	if c.TokenURI != "" {
		return c.TokenURI
	}
	return "https://oauth2.googleapis.com/token"
}

var fcmProjectID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func (c FCMConfig) sendURL() string {
	if c.SendURL != "" {
		return c.SendURL
	}
	return "https://fcm.googleapis.com/v1/projects/" + url.PathEscape(c.ProjectID) + "/messages:send"
}

// ParseRSAPrivateKey reads a PEM RSA private key (PKCS#8 or PKCS#1).
func ParseRSAPrivateKey(raw string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		// Bare base64 DER as a courtesy for pasted keys.
		der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
		if err != nil {
			return nil, errors.New("private key is not PEM")
		}
		if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
			rk, ok := k.(*rsa.PrivateKey)
			if !ok {
				return nil, errors.New("private key is not RSA")
			}
			return rk, nil
		}
		return x509.ParsePKCS1PrivateKey(der)
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("private key is not RSA")
		}
		return rk, nil
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

// FCMSender delivers to FCM registration tokens via HTTP v1.
type FCMSender struct {
	cfg        FCMConfig
	key        *rsa.PrivateKey
	httpClient *http.Client
	now        func() gotime.Time

	mu       sync.Mutex
	token    string
	tokenExp gotime.Time
}

func NewFCMSender(cfg FCMConfig, client *http.Client) (*FCMSender, error) {
	if strings.TrimSpace(cfg.ProjectID) == "" {
		return nil, errors.New("fcm sender needs config.project_id")
	}
	if !fcmProjectID.MatchString(cfg.ProjectID) {
		return nil, errors.New("fcm config.project_id has invalid characters")
	}
	if strings.TrimSpace(cfg.Email) == "" {
		return nil, errors.New("fcm sender needs credentials.service_account_email")
	}
	if strings.TrimSpace(cfg.PrivateKeyPEM) == "" {
		return nil, errors.New("fcm sender needs credentials.private_key")
	}
	key, err := ParseRSAPrivateKey(cfg.PrivateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("fcm private key: %w", err)
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * gotime.Second}
	}
	return &FCMSender{cfg: cfg, key: key, httpClient: client, now: gotime.Now}, nil
}

func rs256JWT(key *rsa.PrivateKey, header, claims []byte) (string, error) {
	h := base64.RawURLEncoding.EncodeToString(header)
	c := base64.RawURLEncoding.EncodeToString(claims)
	body := h + "." + c
	sum := sha256.Sum256([]byte(body))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return body + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// AccessToken returns a cached OAuth2 bearer token, minting a fresh
// service-account JWT exchange when the cache is expired/empty.
func (s *FCMSender) AccessToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	if s.token != "" && gotime.Now().Before(s.tokenExp.Add(-gotime.Minute)) {
		t := s.token
		s.mu.Unlock()
		return t, nil
	}
	s.mu.Unlock()
	return s.mintToken(ctx)
}

func (s *FCMSender) mintToken(ctx context.Context) (string, error) {
	now := s.now()
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss":   s.cfg.Email,
		"scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud":   s.cfg.tokenURI(),
		"iat":   now.Unix(),
		"exp":   now.Add(gotime.Hour).Unix(),
	})
	assertion, err := rs256JWT(s.key, header, claims)
	if err != nil {
		return "", &PermanentError{Err: fmt.Errorf("fcm sign token request: %w", err)}
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.tokenURI(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", &PermanentError{Err: err}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", &TransientError{Err: fmt.Errorf("fcm token exchange: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return "", &TransientError{Err: fmt.Errorf("fcm token exchange HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &PermanentError{Err: fmt.Errorf("fcm token exchange HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))}
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return "", &PermanentError{Err: fmt.Errorf("fcm token exchange: unreadable response")}
	}
	exp := s.now().Add(gotime.Duration(tok.ExpiresIn) * gotime.Second)
	if tok.ExpiresIn <= 0 {
		exp = s.now().Add(50 * gotime.Minute)
	}
	s.mu.Lock()
	s.token = tok.AccessToken
	s.tokenExp = exp
	s.mu.Unlock()
	return tok.AccessToken, nil
}

func (s *FCMSender) invalidateToken() {
	s.mu.Lock()
	s.token = ""
	s.tokenExp = gotime.Time{}
	s.mu.Unlock()
}

// TestConnection probes credentials by exchanging a token; no message
// is sent.
func (s *FCMSender) TestConnection(ctx context.Context) error {
	_, err := s.AccessToken(ctx)
	return err
}

// FCMMessage is one notification for one registration token.
// The hint fields mirror Message; zero values preserve prior behaviour.
type FCMMessage struct {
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

// webPushTopic normalises a collapse topic for the Web Push Topic
// header (RFC 8030 §5.4: at most 32 base64url characters). Topics
// already valid and within the limit pass through unchanged; anything
// else is replaced by the 32-char base64url encoding of the first 24
// bytes of its SHA-256.
func webPushTopic(topic string) string {
	if len(topic) <= 32 {
		valid := true
		for i := 0; i < len(topic); i++ {
			b := topic[i]
			if !(b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-' || b == '_') {
				valid = false
				break
			}
		}
		if valid {
			return topic
		}
	}
	sum := sha256.Sum256([]byte(topic))
	return base64.RawURLEncoding.EncodeToString(sum[:24])
}

// FCMMessageFrom builds an FCMMessage from the generic Message.
func FCMMessageFrom(m Message) FCMMessage {
	return FCMMessage{
		Token: m.Token, Title: m.Title, Body: m.Body, URL: m.URL, MessageID: m.MessageID,
		TTLSeconds: m.TTLSeconds, Urgency: m.Urgency, Topic: m.Topic, Icon: m.Icon,
		Badge: m.Badge, Data: m.Data, Silent: m.Silent, MutableContent: m.MutableContent,
	}
}

// Send delivers one message; the returned id is the FCM message name
// (projects/{project}/messages/{id}). Errors classify as GoneError /
// TransientError / PermanentError for the worker.
//
// Error mapping (FCM HTTP v1 returns google.rpc.Status JSON):
// UNREGISTERED (any HTTP status) -> gone; other 4xx incl.
// INVALID_ARGUMENT -> permanent; 429/5xx and network errors ->
// transient. A 401 retries once with a freshly minted token.
func (s *FCMSender) Send(ctx context.Context, msg FCMMessage) (string, error) {
	providerID, err := s.sendOnce(ctx, msg, false)
	if err != nil {
		var p *PermanentError
		if errors.As(err, &p) && strings.Contains(err.Error(), "HTTP 401") {
			// Stale cached token: mint fresh and retry exactly once.
			s.invalidateToken()
			return s.sendOnce(ctx, msg, true)
		}
	}
	return providerID, err
}

func (s *FCMSender) sendOnce(ctx context.Context, msg FCMMessage, _ bool) (string, error) {
	token, err := s.AccessToken(ctx)
	if err != nil {
		return "", err
	}
	data := map[string]string{}
	for k, v := range msg.Data {
		data[k] = v
	}
	data["herald_message_id"] = msg.MessageID
	if msg.URL != "" {
		data["url"] = msg.URL
	}
	ttl := "3600s"
	if msg.TTLSeconds > 0 {
		ttl = fmt.Sprintf("%ds", msg.TTLSeconds)
	}
	priority := "HIGH"
	if msg.Urgency == "normal" || msg.Urgency == "low" || msg.Urgency == "very-low" {
		priority = "NORMAL"
	}
	notification := map[string]string{"title": msg.Title, "body": msg.Body}
	if b, ok := badgeInt(msg.Badge); ok && b > 0 {
		_ = b // FCM notification has no badge field; carried in data below
		data["badge"] = msg.Badge
	} else if msg.Badge != "" {
		data["badge"] = msg.Badge
	}
	android := map[string]any{"priority": priority, "ttl": ttl}
	if msg.Topic != "" {
		android["collapse_key"] = msg.Topic
	}
	if msg.Icon != "" {
		android["notification"] = map[string]any{"icon": msg.Icon}
	}
	inner := map[string]any{
		"token":        msg.Token,
		"notification": notification,
		"android":      android,
		"data":         data,
	}
	aps := map[string]any{}
	if msg.MutableContent {
		aps["mutable-content"] = 1
	}
	if msg.Silent {
		aps["content-available"] = 1
	}
	apns := map[string]any{}
	if len(aps) > 0 {
		apns["payload"] = map[string]any{"aps": aps}
	}
	if msg.Topic != "" {
		apns["headers"] = map[string]any{"apns-collapse-id": msg.Topic}
	}
	if len(apns) > 0 {
		inner["apns"] = apns
	}
	if msg.Topic != "" || msg.Icon != "" {
		webpush := map[string]any{}
		if msg.Topic != "" {
			webpush["headers"] = map[string]any{"Topic": webPushTopic(msg.Topic)}
		}
		if msg.Icon != "" {
			webpush["notification"] = map[string]any{"icon": msg.Icon}
		}
		inner["webpush"] = webpush
	}
	payload := map[string]any{"message": inner}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.sendURL(), bytes.NewReader(raw))
	if err != nil {
		return "", &PermanentError{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", &TransientError{Err: fmt.Errorf("fcm send: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		var ok struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(body, &ok)
		return ok.Name, nil
	}
	// Best-effort status extraction from the google.rpc.Status shape:
	// {"error":{"code":404,"status":"UNREGISTERED","message":"..."}}
	// plus ErrorInfo details with reason UNREGISTERED.
	var rpcErr struct {
		Error struct {
			Code    int    `json:"code"`
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &rpcErr)
	detail := rpcErr.Error.Message
	if detail == "" {
		detail = truncate(string(body), 200)
	}
	if resp.StatusCode == http.StatusNotFound || rpcErr.Error.Status == "UNREGISTERED" || strings.Contains(string(body), "UNREGISTERED") {
		return "", &GoneError{Status: resp.StatusCode}
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return "", &TransientError{Err: fmt.Errorf("fcm HTTP %d %s: %s", resp.StatusCode, rpcErr.Error.Status, detail)}
	default:
		return "", &PermanentError{Err: fmt.Errorf("fcm HTTP %d %s: %s", resp.StatusCode, rpcErr.Error.Status, detail)}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
