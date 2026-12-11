package apikey

import (
	"bytes"
	"regexp"
	"testing"
)

func TestNew(t *testing.T) {
	key, prefix, hash := New(Live)
	if !regexp.MustCompile(`^hk_live_[a-z2-7]{52}$`).MatchString(key) {
		t.Fatalf("key %q has the wrong shape", key)
	}
	if prefix != key[:12] {
		t.Fatalf("prefix %q, want the first 12 characters of the key", prefix)
	}
	if !bytes.Equal(hash, Hash(key)) || len(hash) != 32 {
		t.Fatalf("hash is not the SHA-256 of the key")
	}
	other, _, _ := New(Live)
	if other == key {
		t.Fatal("two keys collided")
	}

	testKey, testPrefix, testHash := New(Test)
	if !regexp.MustCompile(`^hk_test_[a-z2-7]{52}$`).MatchString(testKey) {
		t.Fatalf("test key %q has the wrong shape", testKey)
	}
	if testPrefix != testKey[:12] || !bytes.Equal(testHash, Hash(testKey)) {
		t.Fatalf("test prefix/hash mismatch: %q", testPrefix)
	}
	if got, _, _ := New("bogus"); got[:len("hk_live_")] != "hk_live_" {
		t.Fatalf("unknown mode minted %q, want a live key", got)
	}
}

func TestNewSourceToken(t *testing.T) {
	token, prefix, hash := NewSourceToken()
	if !regexp.MustCompile(`^ins_[a-z2-7]{52}$`).MatchString(token) {
		t.Fatalf("token %q has the wrong shape", token)
	}
	if prefix != token[:8] {
		t.Fatalf("prefix %q, want the first 8 characters of the token", prefix)
	}
	if !bytes.Equal(hash, Hash(token)) || len(hash) != 32 {
		t.Fatalf("hash is not the SHA-256 of the token")
	}
	if Plausible(token) || !PlausibleSourceToken(token) {
		t.Fatal("a source token must not pass as an API key")
	}
	other, _, _ := NewSourceToken()
	if other == token {
		t.Fatal("two source tokens collided")
	}
}

func TestPlausible(t *testing.T) {
	for token, want := range map[string]bool{
		"hk_live_abc":                     true,
		"hk_test_abc":                     true,
		"":                                false,
		"Bearer hk_live_abc":              false,
		"sk_live_abc":                     false,
		"hk_" + string(make([]byte, 126)): false,
	} {
		if got := Plausible(token); got != want {
			t.Errorf("Plausible(%.20q) = %v, want %v", token, got, want)
		}
	}
}

func TestAllows(t *testing.T) {
	cases := []struct {
		scopes []string
		need   Scope
		want   bool
	}{
		{[]string{"send"}, Send, true},
		{[]string{"send"}, Read, false},
		{[]string{"read", "inbound"}, Inbound, true},
		{[]string{"admin"}, Send, true},
		{nil, Read, false},
	}
	for _, c := range cases {
		if got := Allows(c.scopes, c.need); got != c.want {
			t.Errorf("Allows(%v, %s) = %v, want %v", c.scopes, c.need, got, c.want)
		}
	}
}
