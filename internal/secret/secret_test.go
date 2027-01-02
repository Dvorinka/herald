package secret

import (
	"encoding/base64"
	"testing"
)

func testKey(t *testing.T) Key {
	t.Helper()
	k, err := ParseKey(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	k := testKey(t)
	sealed, err := Seal(k, []byte("webhook secret"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sealed) == "webhook secret" {
		t.Fatal("sealed value contains plaintext")
	}
	opened, err := Open(k, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if string(opened) != "webhook secret" {
		t.Fatalf("opened %q", opened)
	}
}

func TestOpenWrongKey(t *testing.T) {
	sealed, err := Seal(testKey(t), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	var other Key
	other[0] = 1
	if _, err := Open(other, sealed); err == nil {
		t.Fatal("opened with the wrong key")
	}
}

func otherKey(t *testing.T, fill byte) Key {
	t.Helper()
	b := make([]byte, 32)
	for i := range b {
		b[i] = fill
	}
	k, err := ParseKey(base64.StdEncoding.EncodeToString(b))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func b64(k Key) string { return base64.StdEncoding.EncodeToString(k[:]) }

func TestKeyringVersionedSealOpenAndLegacyFallback(t *testing.T) {
	k1, k2 := testKey(t), otherKey(t, 9)
	kr, err := ParseKeyring("", "k2="+b64(k2)+",k1="+b64(k1))
	if err != nil {
		t.Fatal(err)
	}
	if kr.ActiveID() != "k2" {
		t.Fatalf("active = %q, want k2 (first entry)", kr.ActiveID())
	}
	sealed, err := kr.Seal([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sealed[:3]) != "v1:" || !contains(string(sealed), "k2:") {
		t.Fatalf("sealed = %q, want v1:k2: prefix", sealed[:12])
	}
	if kr.NeedsRotation(sealed) {
		t.Fatal("freshly sealed value needs rotation")
	}
	opened, err := kr.Open(sealed)
	if err != nil || string(opened) != "secret" {
		t.Fatalf("open versioned: %q %v", opened, err)
	}
	// Retired-key ciphertext opens but needs rotation.
	old, err := kr.SealWith("k1", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if !kr.NeedsRotation(old) {
		t.Fatal("k1 ciphertext under k2-active ring must need rotation")
	}
	if p, err := kr.Open(old); err != nil || string(p) != "secret" {
		t.Fatalf("open k1: %q %v", p, err)
	}
	// Legacy ciphertext opens via fallback and needs rotation.
	legacy, err := Seal(k1, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if !kr.NeedsRotation(legacy) {
		t.Fatal("legacy ciphertext must need rotation")
	}
	if p, err := Open(k1, legacy); err != nil || string(p) != "secret" {
		t.Fatalf("legacy Open compat: %q %v", p, err)
	}
	if p, err := kr.Open(legacy); err != nil || string(p) != "secret" {
		t.Fatalf("keyring legacy fallback: %q %v", p, err)
	}
	// Legacy-only keyring.
	krLegacy, err := ParseKeyring(b64(k1), "")
	if err != nil {
		t.Fatal(err)
	}
	if krLegacy.ActiveID() != LegacyKeyID {
		t.Fatalf("legacy-only active = %q", krLegacy.ActiveID())
	}
	if p, err := krLegacy.Open(legacy); err != nil || string(p) != "secret" {
		t.Fatalf("legacy-only open: %q %v", p, err)
	}
	// Combined: keys env active, legacy retained decrypt-only.
	krBoth, err := ParseKeyring(b64(k1), "k2="+b64(k2))
	if err != nil {
		t.Fatal(err)
	}
	if p, err := krBoth.Open(legacy); err != nil || string(p) != "secret" {
		t.Fatalf("combined legacy open: %q %v", p, err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestKeyringTamperedHeaderRejected(t *testing.T) {
	k1, k2 := testKey(t), otherKey(t, 9)
	kr, err := ParseKeyring("", "k2="+b64(k2)+",k1="+b64(k1))
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := kr.Seal([]byte("secret"))
	// Swap key id k2 -> k1: header is AAD, must fail authentication.
	tampered := []byte("v1:k1:" + string(sealed[len("v1:k2:"):]))
	if _, err := kr.Open(tampered); err == nil {
		t.Fatal("tampered key-id header opened")
	}
	// Unknown key id.
	unknown := []byte("v1:nope:" + string(sealed[len("v1:k2:"):]))
	if _, err := kr.Open(unknown); err == nil {
		t.Fatal("unknown key id opened")
	}
	// Flip a ciphertext byte.
	flip := append([]byte(nil), sealed...)
	flip[len(flip)-1] ^= 1
	if _, err := kr.Open(flip); err == nil {
		t.Fatal("tampered ciphertext opened")
	}
}

func TestParseKeyringValidation(t *testing.T) {
	k1 := testKey(t)
	for _, tc := range []struct{ prim, keys string }{
		{"", ""},
		{"", "no-equals-sign"},
		{"", "k1=not-base64!!"},
		{"", "k1=" + b64(k1) + ",k1=" + b64(k1)},
		{"", "BAD ID=" + b64(k1)},
		{"", "k1=" + b64(k1) + ",,"},
		{"not-base64", "k1=" + b64(k1)},
	} {
		if _, err := ParseKeyring(tc.prim, tc.keys); err == nil {
			t.Errorf("ParseKeyring(%q, %q) accepted", tc.prim, tc.keys)
		}
	}
}

func TestDeriveSubkeySeparation(t *testing.T) {
	k := testKey(t)
	a := DeriveSubkey(k, "webhook")
	b := DeriveSubkey(k, "webhook")
	c := DeriveSubkey(k, "dkim")
	if a != b {
		t.Fatal("same purpose must derive same subkey")
	}
	if a == c || a == k {
		t.Fatal("different purposes (and the master key) must differ")
	}
	sealed, err := Seal(a, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(c, sealed); err == nil {
		t.Fatal("subkey opened another purpose's ciphertext")
	}
}

// sealLegacyWithNonce seals plaintext in the legacy format with a
// caller-chosen nonce, so a test can force the nonce bytes to spell a
// versioned-looking header.
func sealLegacyWithNonce(t *testing.T, k Key, nonce, plaintext []byte) []byte {
	t.Helper()
	aead, err := k.aead()
	if err != nil {
		t.Fatal(err)
	}
	if len(nonce) != aead.NonceSize() {
		t.Fatalf("nonce is %d bytes, want %d", len(nonce), aead.NonceSize())
	}
	out := append([]byte(nil), nonce...)
	return aead.Seal(out, nonce, plaintext, nil)
}

func legacyNonceWithPrefix(prefix string) []byte {
	nonce := make([]byte, 12)
	copy(nonce, prefix)
	for i := len(prefix); i < len(nonce); i++ {
		nonce[i] = byte('A' + i)
	}
	return nonce
}

// A legacy ciphertext whose random 12-byte nonce happens to start with
// "v1:" must not be mistaken for a versioned one: Open fell back to a
// malformed-header error, and NeedsRotation reported a "v1:<active>:"
// impostor as already current (so rotation skipped it forever). Both
// must instead open via the legacy fallback and report rotation.
func TestKeyringLegacyNonceWithVersionPrefix(t *testing.T) {
	k1, k2 := testKey(t), otherKey(t, 9)
	kr, err := ParseKeyring("", "k1="+b64(k1)+",k2="+b64(k2))
	if err != nil {
		t.Fatal(err)
	}
	if kr.ActiveID() != "k1" {
		t.Fatalf("active = %q, want k1", kr.ActiveID())
	}
	cases := []struct {
		name   string
		key    Key
		prefix string
	}{
		{"nonce spells the active key id", k1, "v1:k1:"},
		{"nonce spells a malformed header", k1, "v1:bad!!"},
		{"nonce spells active id, sealed under retired key", k2, "v1:k1:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			blob := sealLegacyWithNonce(t, tc.key, legacyNonceWithPrefix(tc.prefix), []byte("secret"))
			if string(blob[:len(tc.prefix)]) != tc.prefix {
				t.Fatalf("setup: blob nonce prefix = %q, want %q", blob[:len(tc.prefix)], tc.prefix)
			}
			plain, err := kr.Open(blob)
			if err != nil || string(plain) != "secret" {
				t.Fatalf("keyring open legacy impostor: %q %v", plain, err)
			}
			if !kr.NeedsRotation(blob) {
				t.Fatal("legacy impostor reported as current; rotation would skip it")
			}
			rotated, err := kr.Seal(plain)
			if err != nil {
				t.Fatal(err)
			}
			if kr.NeedsRotation(rotated) {
				t.Fatal("rotated value still needs rotation")
			}
			if p, err := kr.Open(rotated); err != nil || string(p) != "secret" {
				t.Fatalf("open rotated: %q %v", p, err)
			}
		})
	}
}

func TestKeyringScopedHKDFSeparationAndFallback(t *testing.T) {
	k1, k2 := testKey(t), otherKey(t, 7)
	kr, err := ParseKeyring("", "k2="+b64(k2)+",k1="+b64(k1))
	if err != nil {
		t.Fatal(err)
	}
	if DeriveScopedKey(k1, "prj_a", "body") == DeriveScopedKey(k1, "prj_b", "body") {
		t.Fatal("different projects derived identical HKDF key")
	}
	if DeriveScopedKey(k1, "prj_a", "body") == DeriveScopedKey(k1, "prj_a", "webhook") {
		t.Fatal("different purposes derived identical HKDF key")
	}
	sealed, err := kr.SealScoped("prj_a", "body", []byte("sensitive mail"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sealed[:3]) != "v2:" {
		t.Fatalf("expected v2: prefix, got %q", sealed[:3])
	}
	plain, err := kr.OpenScoped("prj_a", "body", sealed)
	if err != nil || string(plain) != "sensitive mail" {
		t.Fatalf("OpenScoped valid: %q %v", plain, err)
	}
	if _, err := kr.OpenScoped("prj_b", "body", sealed); err == nil {
		t.Fatal("cross-project ciphertext swap succeeded")
	}
	if _, err := kr.OpenScoped("prj_a", "webhook", sealed); err == nil {
		t.Fatal("cross-purpose ciphertext swap succeeded")
	}
	// Legacy v1 fallback through OpenScoped.
	v1, err := kr.SealWith("k1", []byte("old row"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := kr.OpenScoped("prj_a", "body", v1)
	if err != nil || string(got) != "old row" {
		t.Fatalf("OpenScoped v1 fallback failed: %q %v", got, err)
	}
	// Tampered header rejected.
	tampered := []byte("v2:k1:" + string(sealed[len("v2:k2:"):]))
	if _, err := kr.OpenScoped("prj_a", "body", tampered); err == nil {
		t.Fatal("tampered v2 header opened")
	}
}
