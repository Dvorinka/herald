// Package apikey makes and checks herald API keys.
//
// A key is "hk_live_" followed by 32 random bytes in lowercase base32. Herald
// stores only its SHA-256 and a short display prefix; the key itself is shown
// once, when it is created. Keys carry 256 bits of entropy, so a fast hash is
// the right tool here (slow hashes are for passwords).
package apikey

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"slices"
	"strings"
)

// Scope limits what a key may do. Admin allows everything.
type Scope string

const (
	Send    Scope = "send"
	Read    Scope = "read"
	Inbound Scope = "inbound"
	Admin   Scope = "admin"
)

const live = "hk_live_"

var enc = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// New returns a fresh key, the prefix that is safe to show again, and the
// hash to store.
func New() (key, prefix string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails on supported platforms (crypto/rand panics instead)
	key = live + enc.EncodeToString(b)
	return key, key[:len(live)+4], Hash(key)
}

// Hash is what herald stores and looks keys up by.
func Hash(key string) []byte {
	h := sha256.Sum256([]byte(key))
	return h[:]
}

// Plausible rejects tokens that cannot be herald keys before any lookup.
func Plausible(token string) bool {
	return strings.HasPrefix(token, "hk_") && len(token) <= 128
}

const sourceTokenLive = "ins_"

// NewSourceToken returns a fresh push inbound-source token, the prefix that
// is safe to show again, and the hash to store. Same shape and entropy as
// an API key; only the credential it unlocks differs.
func NewSourceToken() (token, prefix string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token = sourceTokenLive + enc.EncodeToString(b)
	return token, token[:len(sourceTokenLive)+4], Hash(token)
}

// PlausibleSourceToken rejects tokens that cannot be source tokens before
// any lookup.
func PlausibleSourceToken(token string) bool {
	return strings.HasPrefix(token, sourceTokenLive) && len(token) <= 128
}

// Allows reports whether a key with these scopes may act with scope s.
func Allows(scopes []string, s Scope) bool {
	return slices.Contains(scopes, string(s)) || slices.Contains(scopes, string(Admin))
}
