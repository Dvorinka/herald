// Package pushprovider is the WebPush sender (RFC 8292 VAPID + RFC 8291
// aes128gcm payload encryption), stdlib crypto only plus golang.org/x/crypto
// HKDF (already a direct dependency). It is the adapter behind which
// generic-HTTP/FCM/APNs senders can land later without changing the worker
// or the API: the worker depends on Sender, not on WebPush itself.
package pushprovider

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	gotime "time"

	"golang.org/x/crypto/hkdf"
)

// ErrNotConfigured: no (usable) VAPID keypair on this instance.
var ErrNotConfigured = errors.New("push is not configured: set HERALD_VAPID_PUBLIC_KEY and HERALD_VAPID_PRIVATE_KEY")

type Config struct {
	PublicKey  string // PEM, or raw base64url uncompressed P-256 point (65 bytes)
	PrivateKey string // PEM EC private key, or raw base64url 32-byte scalar
	Subject    string // mailto: or https URL for the VAPID `sub` claim
}

func (c Config) configured() bool { return c.PublicKey != "" && c.PrivateKey != "" }

// Sender delivers one encrypted payload to one subscription endpoint.
type Sender interface {
	Send(ctx context.Context, sub Subscription, payload []byte) (providerID string, err error)
}

type Subscription struct {
	Endpoint string
	P256DH   []byte // decoded 65-byte uncompressed P-256 point
	Auth     []byte // decoded auth secret (16 bytes typical)
}

// Message is one notification with optional delivery hints. All fields
// beyond Title/Body are additive: the zero value preserves the exact
// historical behaviour of every sender (WebPush TTL 86400/Urgency
// high, FCM HIGH/3600s, APNs priority 10, no extra payload keys).
type Message struct {
	Title     string
	Body      string
	URL       string
	MessageID string
	Token     string // FCM registration token / APNs device token

	TTLSeconds     int               // 0 = sender default
	Urgency        string            // very-low | low | normal | high; "" = default
	Topic          string            // WebPush Topic / APNs collapse-id / ntfy topic
	Icon           string            // WebPush/FCM icon URL
	Badge          string            // badge count (APNs) / badge URL (WebPush)
	Data           map[string]string // custom data keys
	Silent         bool              // content-available (APNs) / silent payload flag
	MutableContent bool              // APNs mutable-content
}

func validUrgency(u string) bool {
	switch u {
	case "very-low", "low", "normal", "high":
		return true
	}
	return false
}

func badgeInt(s string) (int, bool) {
	n := 0
	if s == "" {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// Outcome classification the worker needs.
type GoneError struct{ Status int }

func (e *GoneError) Error() string { return fmt.Sprintf("push subscription gone (HTTP %d)", e.Status) }
func IsGone(err error) bool {
	var g *GoneError
	return errors.As(err, &g)
}

type TransientError struct{ Err error }

func (e *TransientError) Error() string { return e.Err.Error() }
func (e *TransientError) Unwrap() error { return e.Err }
func IsTransient(err error) bool {
	var t *TransientError
	return errors.As(err, &t)
}

type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }
func IsPermanent(err error) bool {
	var p *PermanentError
	return errors.As(err, &p)
}

func b64decode(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

// ParsePrivate reads a P-256 private key from PEM or raw base64url scalar.
func ParsePrivate(raw string) (*ecdsa.PrivateKey, error) {
	if block, _ := pem.Decode([]byte(raw)); block != nil {
		if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
			return k, nil
		}
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return nil, errors.New("vapid private key is not an EC key")
		}
		return ec, nil
	}
	b, err := b64decode(raw)
	if err != nil {
		return nil, fmt.Errorf("vapid private key: %w", err)
	}
	if len(b) != 32 {
		return nil, errors.New("vapid private key must be a 32-byte scalar or a PEM EC key")
	}
	if _, err := ecdh.P256().NewPrivateKey(b); err != nil {
		return nil, err
	}
	ec := new(ecdsa.PrivateKey)
	ec.Curve = elliptic.P256()
	ec.D = new(big.Int).SetBytes(b)
	ec.PublicKey.X, ec.PublicKey.Y = elliptic.P256().ScalarBaseMult(b)
	return ec, nil
}

func publicBytes(pub *ecdsa.PublicKey) []byte {
	return elliptic.Marshal(pub.Curve, pub.X, pub.Y)
}

// PublicKeyString returns the configured public key as base64url (the form
// browsers' PushManager.subscribe wants), deriving it from the private key
// when the configured public value is a PEM.
func (c Config) PublicKeyString() (string, error) {
	if !c.configured() {
		return "", ErrNotConfigured
	}
	priv, err := ParsePrivate(c.PrivateKey)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNotConfigured, err)
	}
	_ = priv
	if block, _ := pem.Decode([]byte(c.PublicKey)); block != nil {
		pubAny, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrNotConfigured, err)
		}
		ec, ok := pubAny.(*ecdsa.PublicKey)
		if !ok {
			return "", fmt.Errorf("%w: public key is not EC", ErrNotConfigured)
		}
		return base64.RawURLEncoding.EncodeToString(publicBytes(ec)), nil
	}
	b, err := b64decode(c.PublicKey)
	if err != nil || len(b) != 65 {
		return "", fmt.Errorf("%w: public key must be a 65-byte uncompressed point or PEM", ErrNotConfigured)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (c Config) subject() string {
	if c.Subject != "" {
		return c.Subject
	}
	return "mailto:herald@localhost"
}

// ValidateSubscriptionKeys checks browser-supplied keys decode to a P-256
// point and a plausible auth secret.
func ValidateSubscriptionKeys(p256dhB64, authB64 string) (Subscription, error) {
	p256dh, err := b64decode(p256dhB64)
	if err != nil || len(p256dh) != 65 || p256dh[0] != 0x04 {
		return Subscription{}, errors.New("keys.p256dh must be a base64url 65-byte uncompressed P-256 point")
	}
	if _, err := ecdh.P256().NewPublicKey(p256dh); err != nil {
		return Subscription{}, fmt.Errorf("keys.p256dh: %w", err)
	}
	auth, err := b64decode(authB64)
	if err != nil || len(auth) < 16 {
		return Subscription{}, errors.New("keys.auth must be base64url of at least 16 bytes")
	}
	return Subscription{P256DH: p256dh, Auth: auth}, nil
}

func hkdfSHA256(secret, salt, info []byte, length int) ([]byte, error) {
	r := hkdf.New(sha256.New, secret, salt, info)
	out := make([]byte, length)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

// EncryptPayload encrypts payload for a subscription per RFC 8291
// (aes128gcm). Exported for tests (the decryptor there mirrors it).
func EncryptPayload(sub Subscription, payload []byte) ([]byte, error) {
	uaPub, err := ecdh.P256().NewPublicKey(sub.P256DH)
	if err != nil {
		return nil, err
	}
	eph, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := eph.ECDH(uaPub)
	if err != nil {
		return nil, err
	}
	asPub := eph.PublicKey().Bytes()
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	// RFC 8291 §3.3: IKM = HKDF(salt=auth_secret, IKM=ECDH secret,
	// info="WebPushInfo\0" || ua_public || as_public, L=32)
	ikmInfo := append([]byte("WebPushInfo\x00"), sub.P256DH...)
	ikmInfo = append(ikmInfo, asPub...)
	ikm, err := hkdfSHA256(shared, sub.Auth, ikmInfo, 32)
	if err != nil {
		return nil, err
	}
	// CEK/NONCE via HKDF(salt=salt, IKM=ikm)
	cek, err := hkdfSHA256(ikm, salt, []byte("Content-Encoding: aes128gcm\x00"), 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdfSHA256(ikm, salt, []byte("Content-Encoding: nonce\x00"), 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// Single record: payload || 0x02 (final-record delimiter).
	plain := append(append([]byte{}, payload...), 0x02)
	ciphertext := gcm.Seal(nil, nonce, plain, nil)
	out := make([]byte, 0, 16+4+1+65+len(ciphertext))
	out = append(out, salt...)
	var rs [4]byte
	binary.BigEndian.PutUint32(rs[:], 4096)
	out = append(out, rs[:]...)
	out = append(out, 65)
	out = append(out, asPub...)
	out = append(out, ciphertext...)
	return out, nil
}

func vapidJWT(priv *ecdsa.PrivateKey, subject, audience string) (string, error) {
	now := gotime.Now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, _ := json.Marshal(map[string]any{"aud": audience, "exp": now.Add(12 * gotime.Hour).Unix(), "sub": subject})
	body := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	sum := sha256.Sum256([]byte(body))
	r, s, err := ecdsa.Sign(rand.Reader, priv, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 0, 64)
	sig = append(sig, pad32(r.Bytes())...)
	sig = append(sig, pad32(s.Bytes())...)
	return body + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func pad32(b []byte) []byte {
	if len(b) >= 32 {
		return b[len(b)-32:]
	}
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

type WebPushSender struct {
	cfg        Config
	priv       *ecdsa.PrivateKey
	publicB64  string
	httpClient *http.Client
	now        func() gotime.Time
}

func NewWebPushSender(cfg Config, client *http.Client) (*WebPushSender, error) {
	if !cfg.configured() {
		return nil, ErrNotConfigured
	}
	priv, err := ParsePrivate(cfg.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotConfigured, err)
	}
	if priv.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: vapid key must be P-256", ErrNotConfigured)
	}
	pubStr, err := cfg.PublicKeyString()
	if err != nil {
		return nil, err
	}
	// Cross-check configured public against private when PEM-derived mismatch.
	derived := base64.RawURLEncoding.EncodeToString(publicBytes(&priv.PublicKey))
	if derived != pubStr {
		return nil, fmt.Errorf("%w: public key does not match private key", ErrNotConfigured)
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * gotime.Second}
	}
	return &WebPushSender{cfg: cfg, priv: priv, publicB64: pubStr, httpClient: client, now: gotime.Now}, nil
}

// SendMessage delivers a structured Message over WebPush: TTL/Urgency/
// Topic go out as HTTP headers and Icon/Badge/Data/Silent ride in the
// encrypted JSON payload. Zero-value hints keep the historic defaults.
func (s *WebPushSender) SendMessage(ctx context.Context, sub Subscription, m Message) (string, error) {
	payload := map[string]any{"title": m.Title, "body": m.Body}
	if m.URL != "" {
		payload["url"] = m.URL
	}
	if m.Icon != "" {
		payload["icon"] = m.Icon
	}
	if m.Badge != "" {
		payload["badge"] = m.Badge
	}
	if len(m.Data) > 0 {
		payload["data"] = m.Data
	}
	if m.Silent {
		payload["silent"] = true
	}
	if m.MutableContent {
		payload["mutable-content"] = true
	}
	raw, _ := json.Marshal(payload)
	ttl := "86400"
	if m.TTLSeconds > 0 {
		ttl = fmt.Sprintf("%d", m.TTLSeconds)
	}
	urgency := "high"
	if validUrgency(m.Urgency) {
		urgency = m.Urgency
	}
	return s.send(ctx, sub, raw, ttl, urgency, m.Topic)
}

func (s *WebPushSender) Send(ctx context.Context, sub Subscription, payload []byte) (string, error) {
	return s.send(ctx, sub, payload, "86400", "high", "")
}

func (s *WebPushSender) send(ctx context.Context, sub Subscription, payload []byte, ttl, urgency, topic string) (string, error) {
	u, err := url.Parse(sub.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", &PermanentError{Err: fmt.Errorf("push endpoint is not a valid URL")}
	}
	ciphertext, err := EncryptPayload(sub, payload)
	if err != nil {
		return "", &PermanentError{Err: fmt.Errorf("encrypt push payload: %w", err)}
	}
	aud := u.Scheme + "://" + u.Host
	// vapidJWT uses time.Now internally via gotime.Now in claims; keep simple.
	token, err := vapidJWT(s.priv, s.cfg.subject(), aud)
	if err != nil {
		return "", &TransientError{Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(ciphertext))
	if err != nil {
		return "", &PermanentError{Err: err}
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("TTL", ttl)
	req.Header.Set("Urgency", urgency)
	if topic != "" {
		req.Header.Set("Topic", topic)
	}
	req.Header.Set("Authorization", "vapid t="+token+", k="+s.publicB64)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", &TransientError{Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return resp.Header.Get("Location"), nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return "", &GoneError{Status: resp.StatusCode}
	case resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return "", &TransientError{Err: fmt.Errorf("push service HTTP %d", resp.StatusCode)}
	default:
		return "", &PermanentError{Err: fmt.Errorf("push service HTTP %d", resp.StatusCode)}
	}
}
