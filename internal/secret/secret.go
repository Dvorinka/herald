// Package secret encrypts values herald must read back but never expose:
// webhook signing secrets and DKIM private keys. The key comes only from
// HERALD_SECRET_KEY / HERALD_SECRET_KEYS; losing it makes stored secrets
// unreadable.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
)

type Key [32]byte

// ParseKey reads a base64-encoded 32-byte key.
func ParseKey(encoded string) (Key, error) {
	var k Key
	if encoded == "" {
		return k, errors.New("HERALD_SECRET_KEY is not set; use a base64-encoded 32-byte key")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(raw) != len(k) {
		return k, errors.New("HERALD_SECRET_KEY must be base64 for exactly 32 bytes")
	}
	copy(k[:], raw)
	return k, nil
}

var aeadCache sync.Map // Key -> cipher.AEAD (concurrency-safe)

func (k Key) aead() (cipher.AEAD, error) {
	if v, ok := aeadCache.Load(k); ok {
		return v.(cipher.AEAD), nil
	}
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	actual, _ := aeadCache.LoadOrStore(k, aead)
	return actual.(cipher.AEAD), nil
}

// LegacyKeyID names ciphertexts sealed before keyrings existed.
const LegacyKeyID = "legacy"

const (
	versionPrefix   = "v1:"
	versionV2Prefix = "v2:"
)

// Seal encrypts plaintext with the legacy (unprefixed) format. Kept
// 100% backwards-compatible for existing callers.
func Seal(k Key, plaintext []byte) ([]byte, error) {
	aead, err := k.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("seal nonce: %w", err)
	}
	return aead.Seal(nonce, nonce, plaintext, nil), nil
}

// Open decrypts a value from Seal (legacy format).
func Open(k Key, ciphertext []byte) ([]byte, error) {
	aead, err := k.aead()
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < aead.NonceSize() {
		return nil, errors.New("encrypted value is too short")
	}
	nonce, body := ciphertext[:aead.NonceSize()], ciphertext[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, body, nil)
	if err != nil {
		return nil, errors.New("encrypted value cannot be opened with this HERALD_SECRET_KEY")
	}
	return plain, nil
}

// Keyring is a set of keys: the first (active) seals, all open.
// Format: entries "id=<b64>," in HERALD_SECRET_KEYS, first is writer.
type Keyring struct {
	activeID string
	keys     map[string]Key
	order    []string
}

func validKeyID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, c := range id {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// ParseKeyring builds a Keyring from the legacy single key
// (primaryKeyEnv, the value of HERALD_SECRET_KEY) and/or the multi-key
// env (keysEnv, the value of HERALD_SECRET_KEYS, "k2=<b64>,k1=<b64>").
// When keysEnv is set its first entry is the active writer and the
// legacy key (if also set and not already present) is retained as a
// decrypt-only "legacy" key. When only the legacy key is set, it is
// both writer (as "legacy") and opener. Keys are never logged.
func ParseKeyring(primaryKeyEnv, keysEnv string) (*Keyring, error) {
	kr := &Keyring{keys: map[string]Key{}}
	seenB64 := map[string]bool{}
	add := func(id, b64 string) error {
		if !validKeyID(id) {
			return fmt.Errorf("HERALD_SECRET_KEYS key id %q is invalid (use lowercase letters, digits, '-' or '_', up to 32 chars)", id)
		}
		if _, dup := kr.keys[id]; dup {
			return fmt.Errorf("HERALD_SECRET_KEYS has duplicate key id %q", id)
		}
		k, err := ParseKey(b64)
		if err != nil {
			return fmt.Errorf("HERALD_SECRET_KEYS entry %q: must be base64 for exactly 32 bytes", id)
		}
		kr.keys[id] = k
		kr.order = append(kr.order, id)
		seenB64[b64] = true
		return nil
	}
	if strings.TrimSpace(keysEnv) != "" {
		for _, item := range strings.Split(keysEnv, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				return nil, errors.New("HERALD_SECRET_KEYS contains an empty entry")
			}
			id, b64, ok := strings.Cut(item, "=")
			if !ok {
				return nil, errors.New("HERALD_SECRET_KEYS entries must look like <id>=<base64>")
			}
			normID := strings.TrimSpace(strings.ToLower(id))
			if normID == LegacyKeyID {
				return nil, errors.New("HERALD_SECRET_KEYS cannot use reserved key id \"legacy\"")
			}
			if err := add(normID, strings.TrimSpace(b64)); err != nil {
				return nil, err
			}
		}
		kr.activeID = kr.order[0]
	}
	if strings.TrimSpace(primaryKeyEnv) != "" {
		leg, err := ParseKey(primaryKeyEnv)
		if err != nil {
			return nil, err
		}
		if kr.activeID == "" {
			kr.keys[LegacyKeyID] = leg
			kr.order = append(kr.order, LegacyKeyID)
			kr.activeID = LegacyKeyID
		} else if _, exists := kr.keys[LegacyKeyID]; !exists && !seenB64[strings.TrimSpace(primaryKeyEnv)] {
			// Retained decrypt-only so pre-keyring ciphertexts still open.
			kr.keys[LegacyKeyID] = leg
			kr.order = append(kr.order, LegacyKeyID)
		}
	}
	if kr.activeID == "" {
		return nil, errors.New("HERALD_SECRET_KEY is not set; use a base64-encoded 32-byte key (or set HERALD_SECRET_KEYS)")
	}
	return kr, nil
}

// ActiveID is the key id used for new seals.
func (kr *Keyring) ActiveID() string { return kr.activeID }

// PrimaryKey returns the active writer key.
func (kr *Keyring) PrimaryKey() Key { return kr.keys[kr.activeID] }

// KeyIDs lists key ids in configured order.
func (kr *Keyring) KeyIDs() []string { return append([]string(nil), kr.order...) }

// ParseVersionedID extracts the key id from a v1: ciphertext.
func parseVersioned(ciphertext []byte) (id string, aad, rest []byte, ok bool) {
	s := string(ciphertext)
	if !strings.HasPrefix(s, versionPrefix) {
		return "", nil, nil, false
	}
	restStr := s[len(versionPrefix):]
	id, body, found := strings.Cut(restStr, ":")
	if !found || !validKeyID(id) {
		return "", nil, nil, false
	}
	return id, []byte(versionPrefix + id + ":"), []byte(body), true
}

func sealVersioned(k Key, id string, plaintext []byte) ([]byte, error) {
	aead, err := k.aead()
	if err != nil {
		return nil, err
	}
	aad := []byte(versionPrefix + id + ":")
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("seal nonce: %w", err)
	}
	out := append([]byte(nil), aad...)
	out = aead.Seal(append(out, nonce...), nonce, plaintext, aad)
	return out, nil
}

// Seal encrypts with the active key in versioned format.
func (kr *Keyring) Seal(plaintext []byte) ([]byte, error) {
	return sealVersioned(kr.keys[kr.activeID], kr.activeID, plaintext)
}

// SealWith encrypts with a named key (tests / tooling).
func (kr *Keyring) SealWith(id string, plaintext []byte) ([]byte, error) {
	k, ok := kr.keys[id]
	if !ok {
		return nil, fmt.Errorf("unknown secret key id %q", id)
	}
	return sealVersioned(k, id, plaintext)
}

// Open decrypts versioned ciphertexts (header authenticated as AAD)
// and falls back transparently to legacy unprefixed ciphertexts opened
// with the legacy/any matching key.
func (kr *Keyring) Open(ciphertext []byte) ([]byte, error) {
	// A legacy nonce can, by chance or construction, start with the
	// bytes "v1:" (even "v1:<activeID>:"): versioned parsing then
	// fails (unknown/malformed header or GCM auth), but the value is
	// still a perfectly good legacy ciphertext. Remember the
	// versioned failure, fall through to the legacy attempt over the
	// ENTIRE original bytes, and only surface the versioned error if
	// legacy decryption fails too.
	var versionedErr error
	if id, aad, rest, ok := parseVersioned(ciphertext); ok {
		k, exists := kr.keys[id]
		if !exists {
			versionedErr = fmt.Errorf("encrypted value uses unknown key id %q", id)
		} else if aead, err := k.aead(); err != nil {
			versionedErr = err
		} else if len(rest) < aead.NonceSize() {
			versionedErr = errors.New("encrypted value is too short")
		} else if plain, err := aead.Open(nil, rest[:aead.NonceSize()], rest[aead.NonceSize():], aad); err == nil {
			return plain, nil
		} else {
			versionedErr = errors.New("encrypted value cannot be opened (wrong key or tampered header)")
		}
	} else if strings.HasPrefix(string(ciphertext), versionPrefix) {
		versionedErr = errors.New("encrypted value has a malformed version header")
	}
	// Legacy fallback: try legacy key first, then others in order.
	order := []string{}
	if _, ok := kr.keys[LegacyKeyID]; ok {
		order = append(order, LegacyKeyID)
	}
	for _, id := range kr.order {
		if id != LegacyKeyID {
			order = append(order, id)
		}
	}
	var lastErr error
	for _, id := range order {
		if plain, err := Open(kr.keys[id], ciphertext); err == nil {
			return plain, nil
		} else {
			lastErr = err
		}
	}
	if versionedErr != nil {
		return nil, versionedErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("encrypted value cannot be opened with this HERALD_SECRET_KEY")
}

// OpenAny is Open (alias for call sites favouring that name).
func (kr *Keyring) OpenAny(ciphertext []byte) ([]byte, error) { return kr.Open(ciphertext) }

// VerificationKeys includes retired signing keys while their tokens remain valid.
// Only the active key may be used for issuing new tokens.
func (kr *Keyring) VerificationKeys(fallback Key) []Key {
	if kr == nil {
		return []Key{fallback}
	}
	keys := make([]Key, 0, len(kr.order))
	for _, id := range kr.order {
		keys = append(keys, kr.keys[id])
	}
	return keys
}

// OpenWith decrypts using kr when non-nil, falling back to legacy Open(k, ciphertext).
func OpenWith(kr *Keyring, k Key, ciphertext []byte) ([]byte, error) {
	if kr != nil {
		return kr.Open(ciphertext)
	}
	return Open(k, ciphertext)
}

// SealWith encrypts using kr's active key when kr is configured with a
// non-legacy active key id, keeping legacy Seal(k, plaintext) format otherwise.
func SealWith(kr *Keyring, k Key, plaintext []byte) ([]byte, error) {
	if kr != nil {
		if kr.ActiveID() != LegacyKeyID {
			return kr.Seal(plaintext)
		}
		return Seal(kr.PrimaryKey(), plaintext)
	}
	return Seal(k, plaintext)
}

// NeedsRotation reports whether ciphertext is not sealed with the
// active key (legacy format, or a retired key id).
func (kr *Keyring) NeedsRotation(ciphertext []byte) bool {
	if len(ciphertext) == 0 {
		return false
	}
	id, aad, rest, ok := parseVersioned(ciphertext)
	if !ok || id != kr.activeID {
		return true
	}
	// A legacy blob whose random nonce starts "v1:<activeID>:" parses
	// as versioned under the active key but is not one: only a
	// successful versioned GCM open with the active key proves the
	// value is already current.
	k, exists := kr.keys[kr.activeID]
	if !exists {
		return true
	}
	aead, err := k.aead()
	if err != nil || len(rest) < aead.NonceSize() {
		return true
	}
	_, err = aead.Open(nil, rest[:aead.NonceSize()], rest[aead.NonceSize():], aad)
	return err != nil
}

// DeriveScopedKey derives a tenant- and purpose-separated 32-byte key via
// RFC 5869 HKDF-SHA256. Different projectIDs or purposes always yield
// cryptographically independent keys.
func DeriveScopedKey(k Key, projectID, purpose string) Key {
	info := "herald-v2:" + purpose + ":" + projectID
	salt := []byte("herald-scoped-salt-v2")
	derived, err := hkdf.Key(sha256.New, k[:], salt, info, len(k))
	if err != nil {
		// Fall back only if SHA-256 HKDF somehow reports invalid length (unreachable).
		return deriveSubkey(k, purpose+":"+projectID)
	}
	var out Key
	copy(out[:], derived)
	return out
}

// DeriveScopedKey derives a tenant- and purpose-separated key from the active key.
func (kr *Keyring) DeriveScopedKey(projectID, purpose string) Key {
	return DeriveScopedKey(kr.keys[kr.activeID], projectID, purpose)
}

func scopedAAD(keyID, projectID, purpose string) []byte {
	return []byte(versionV2Prefix + keyID + ":" + projectID + ":" + purpose)
}

// parseVersionedV2 extracts the key id and ciphertext body from a v2: blob.
func parseVersionedV2(ciphertext []byte) (id string, body []byte, ok bool) {
	s := string(ciphertext)
	if !strings.HasPrefix(s, versionV2Prefix) {
		return "", nil, false
	}
	restStr := s[len(versionV2Prefix):]
	id, rest, found := strings.Cut(restStr, ":")
	if !found || !validKeyID(id) {
		return "", nil, false
	}
	return id, []byte(rest), true
}

// SealScoped encrypts plaintext under an HKDF key derived for (projectID, purpose),
// authenticating keyID, projectID, and purpose as AAD so ciphertexts cannot be
// swapped across tenants or purposes.
func (kr *Keyring) SealScoped(projectID, purpose string, plaintext []byte) ([]byte, error) {
	if projectID == "" || purpose == "" {
		return nil, errors.New("scoped seal requires non-empty projectID and purpose")
	}
	derived := DeriveScopedKey(kr.keys[kr.activeID], projectID, purpose)
	aead, err := derived.aead()
	if err != nil {
		return nil, err
	}
	prefix := []byte(versionV2Prefix + kr.activeID + ":")
	aad := scopedAAD(kr.activeID, projectID, purpose)
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("seal scoped nonce: %w", err)
	}
	out := append([]byte(nil), prefix...)
	out = aead.Seal(append(out, nonce...), nonce, plaintext, aad)
	return out, nil
}

// OpenScoped decrypts a v2: tenant/purpose-scoped ciphertext. For non-v2 blobs
// (v1: or legacy unprefixed), it falls back transparently to Open so existing
// rows continue reading cleanly until rotated.
func (kr *Keyring) OpenScoped(projectID, purpose string, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) >= len(versionV2Prefix) && string(ciphertext[:len(versionV2Prefix)]) == versionV2Prefix {
		id, rest, ok := parseVersionedV2(ciphertext)
		if !ok {
			return nil, errors.New("encrypted value has a malformed v2 header")
		}
		k, exists := kr.keys[id]
		if !exists {
			return nil, fmt.Errorf("encrypted value uses unknown key id %q", id)
		}
		derived := DeriveScopedKey(k, projectID, purpose)
		aead, err := derived.aead()
		if err != nil {
			return nil, err
		}
		if len(rest) < aead.NonceSize() {
			return nil, errors.New("encrypted value is too short")
		}
		aad := scopedAAD(id, projectID, purpose)
		plain, err := aead.Open(nil, rest[:aead.NonceSize()], rest[aead.NonceSize():], aad)
		if err != nil {
			return nil, errors.New("scoped encrypted value cannot be opened (wrong key, tenant, or purpose)")
		}
		return plain, nil
	}
	return kr.Open(ciphertext)
}

// DeriveSubkey derives a purpose-separated key via HMAC-SHA256 domain
// separation over the active key (stdlib-only HKDF-style expansion).
func (kr *Keyring) DeriveSubkey(purpose string) Key {
	return deriveSubkey(kr.keys[kr.activeID], purpose)
}

// DeriveSubkey derives a purpose-separated key from k.
func DeriveSubkey(k Key, purpose string) Key { return deriveSubkey(k, purpose) }

func deriveSubkey(k Key, purpose string) Key {
	mac := hmac.New(sha256.New, k[:])
	_, _ = mac.Write([]byte("herald-subkey:" + purpose))
	sum := mac.Sum(nil)
	var out Key
	copy(out[:], sum)
	return out
}
