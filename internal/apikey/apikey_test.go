package apikey

import (
	"bytes"
	"regexp"
	"strings"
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

func TestValidScope(t *testing.T) {
	for _, s := range AllScopes() {
		if !ValidScope(string(s)) {
			t.Errorf("AllScopes contains %q but ValidScope rejects it", s)
		}
	}
	for _, s := range []string{"send", "read", "inbound", "admin", "emails:read", "emails:send", "apikeys:admin"} {
		if !ValidScope(s) {
			t.Errorf("ValidScope(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "*", "emails:*", "emails:write", "bogus", "owner", "EMAILS:READ", " emails:read"} {
		if ValidScope(s) {
			t.Errorf("ValidScope(%q) = true, want false", s)
		}
	}
	// No duplicates in the vocabulary.
	seen := map[Scope]bool{}
	for _, s := range AllScopes() {
		if seen[s] {
			t.Errorf("scope %q listed twice", s)
		}
		seen[s] = true
	}
}

// TestAllowsLegacyEquivalence pins the pre-v1.0 rights of every legacy
// bundle against the granular needs routes now declare: read covered all
// reads and nothing else, send covered sends only, inbound covered ingest
// only (inbound reads were read-gated), admin everything.
func TestAllowsLegacyEquivalence(t *testing.T) {
	legacy := map[string][]string{
		"send":    {"send"},
		"read":    {"read"},
		"inbound": {"inbound"},
		"admin":   {"admin"},
		"none":    nil,
	}
	cases := []struct {
		need Scope
		want map[string]bool // per legacy bundle
	}{
		{EmailsRead, map[string]bool{"send": false, "read": true, "inbound": false, "admin": true, "none": false}},
		{DomainsRead, map[string]bool{"send": false, "read": true, "inbound": false, "admin": true, "none": false}},
		{SettingsAdmin, map[string]bool{"send": false, "read": false, "inbound": false, "admin": true, "none": false}},
		{ApiKeysAdmin, map[string]bool{"send": false, "read": false, "inbound": false, "admin": true, "none": false}},
		{DomainsWrite, map[string]bool{"send": false, "read": false, "inbound": false, "admin": true, "none": false}},
		{EmailsSend, map[string]bool{"send": true, "read": false, "inbound": false, "admin": true, "none": false}},
		{TemplatesSend, map[string]bool{"send": true, "read": false, "inbound": false, "admin": true, "none": false}},
		{EventsSend, map[string]bool{"send": true, "read": false, "inbound": false, "admin": true, "none": false}},
		{InboundWrite, map[string]bool{"send": false, "read": false, "inbound": true, "admin": true, "none": false}},
		{InboundRead, map[string]bool{"send": false, "read": true, "inbound": false, "admin": true, "none": false}},
		{InboundAdmin, map[string]bool{"send": false, "read": false, "inbound": false, "admin": true, "none": false}},
	}
	for _, c := range cases {
		for name, scopes := range legacy {
			if got := Allows(scopes, c.need); got != c.want[name] {
				t.Errorf("Allows(%s, %s) = %v, want %v", name, c.need, got, c.want[name])
			}
		}
	}
	// Every granular read is covered by legacy read.
	for _, s := range AllScopes() {
		if len(string(s)) > 6 && string(s)[len(string(s))-6:] == ":read" {
			if !Allows([]string{"read"}, s) {
				t.Errorf("legacy read should allow %s", s)
			}
		}
	}
}

func TestAllowsGranular(t *testing.T) {
	cases := []struct {
		scopes []string
		need   Scope
		want   bool
	}{
		{[]string{"emails:read"}, EmailsRead, true},
		{[]string{"emails:read"}, EmailsSend, false},
		{[]string{"emails:read"}, DomainsRead, false},
		{[]string{"emails:read"}, Read, false},
		{[]string{"emails:send"}, Send, false},
		{[]string{"domains:write"}, DomainsWrite, true},
		{[]string{"domains:write"}, DomainsRead, false},
		{[]string{"apikeys:admin"}, ApiKeysAdmin, true},
		{[]string{"apikeys:admin"}, Admin, false},
		{[]string{"admin"}, ApiKeysAdmin, true},
		{[]string{"read"}, VoiceRead, false},
		{[]string{"send"}, VoiceSend, false},
		{[]string{"admin"}, VoiceRead, true},
		{[]string{"voice:read"}, VoiceRead, true},
	}
	for _, c := range cases {
		if got := Allows(c.scopes, c.need); got != c.want {
			t.Errorf("Allows(%v, %s) = %v, want %v", c.scopes, c.need, got, c.want)
		}
	}
}

func TestSendOnlyAndCanGrant(t *testing.T) {
	for scopes, want := range map[string]bool{
		"send":                    true,
		"emails:send":             true,
		"send,read":               false,
		"emails:send,emails:read": false,
		"read":                    false,
		"admin":                   false,
		"":                        false,
	} {
		var list []string
		if scopes != "" {
			list = strings.Split(scopes, ",")
		}
		if got := SendOnly(list); got != want {
			t.Errorf("SendOnly(%v) = %v, want %v", list, got, want)
		}
	}
	if !CanGrant([]string{"admin"}, []Scope{Admin, EmailsRead}) {
		t.Error("admin should grant anything")
	}
	if !CanGrant([]string{"apikeys:admin"}, []Scope{ApiKeysAdmin}) {
		t.Error("apikeys:admin should grant itself")
	}
	if CanGrant([]string{"apikeys:admin"}, []Scope{Admin}) {
		t.Error("apikeys:admin must not mint a full admin key")
	}
	if CanGrant([]string{"apikeys:admin"}, []Scope{Send}) {
		t.Error("apikeys:admin must not mint a send key it does not hold")
	}
	if !CanGrant([]string{"read"}, []Scope{EmailsRead}) {
		t.Error("legacy read effectively holds emails:read")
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
