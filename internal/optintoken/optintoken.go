// Package optintoken mints and verifies the signed, expiring tokens that
// carry a contact to public pages (double opt-in confirmation, the
// preference center, one-click unsubscribe) without an account. Tokens
// are HMAC-SHA256 over a small JSON payload; nothing is stored server-side.
package optintoken

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Purposes gate what a token may do: a confirmation token cannot open the
// preference center and vice versa.
const (
	PurposeConfirm = "confirm"
	PurposeContact = "contact"
	PurposeOpen    = "open"
	PurposeClick   = "click"
)

var ErrInvalid = errors.New("invalid token")

type Claims struct {
	Purpose   string `json:"p"`
	ProjectID string `json:"pr"`
	ContactID string `json:"c"`
	TopicID   string `json:"t,omitempty"`
	EmailID   string `json:"e,omitempty"`
	URL       string `json:"u,omitempty"`
	// Label is the optional author-provided label of a tracked link
	// (`data-herald-label`), recorded on the click event.
	Label string `json:"l,omitempty"`
	// LinkID names a server-side tracking_links row whose URL is the
	// authoritative target. Old tokens omit it and carry URL directly.
	LinkID string `json:"k,omitempty"`
	// Channel is "email" (default/empty), "sms" or "push".
	Channel string `json:"ch,omitempty"`
	// MessageID names the SMS or push message for non-email click events.
	MessageID string `json:"m,omitempty"`
	// BroadcastID names the campaign a consent link was sent in.
	BroadcastID string `json:"b,omitempty"`
	ExpiresAt   int64  `json:"x"`
}

// Mint returns payload.signature for the claims, with expiry set to now+ttl.
func Mint(key []byte, ttl time.Duration, c Claims) string {
	c.ExpiresAt = time.Now().Add(ttl).Unix()
	raw, _ := json.Marshal(c)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + sign(key, payload)
}

func sign(key []byte, payload string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Parse verifies the signature and expiry and returns the claims.
func Parse(key []byte, token string) (Claims, error) {
	var c Claims
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || payload == "" || sig == "" {
		return c, ErrInvalid
	}
	if !hmac.Equal([]byte(sign(key, payload)), []byte(sig)) {
		return c, ErrInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return c, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if c.ExpiresAt <= time.Now().Unix() {
		return c, ErrInvalid
	}
	return c, nil
}
