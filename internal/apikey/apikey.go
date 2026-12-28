// Package apikey makes and checks herald API keys.
//
// A key is "hk_live_" (or "hk_test_" for a test-mode key) followed by 32
// random bytes in lowercase base32. Herald stores only its SHA-256 and a
// short display prefix; the key itself is shown once, when it is created.
// Keys carry 256 bits of entropy, so a fast hash is the right tool here
// (slow hashes are for passwords).
package apikey

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"slices"
	"strings"
)

// Scope limits what a key may do. Admin passes every scope check; resource
// tenancy is enforced separately by the route handlers.
//
// Two vocabularies share the type (v1.0, additive per docs/api-stability.md):
// the legacy bundles send/read/inbound/admin, and fine-grained
// resource-scoped permissions of the form <resource>:<action>. A key may
// hold any mix. Legacy bundles keep exactly their pre-v1.0 rights: admin
// passes every scope check, read passes every :read check, send passes the
// send actions (emails:send, templates:send, events:send), and inbound
// passes inbound:write (ingest). Inbound reads were gated by read before
// v1.0 and stay that way — the inbound bundle alone still cannot read.
type Scope string

const (
	Send    Scope = "send"
	Read    Scope = "read"
	Inbound Scope = "inbound"
	Admin   Scope = "admin"
)

// Fine-grained resource scopes (v1.0). The route registration in
// internal/api is the route->scope table; this list is the whole vocabulary
// (no wildcards), mirrored by the enum in api/openapi.yaml.
const (
	EmailsRead        Scope = "emails:read"
	EmailsSend        Scope = "emails:send"
	EmailsAdmin       Scope = "emails:admin"
	DomainsRead       Scope = "domains:read"
	DomainsWrite      Scope = "domains:write"
	ProvidersRead     Scope = "providers:read"
	ProvidersAdmin    Scope = "providers:admin"
	WebhooksRead      Scope = "webhooks:read"
	WebhooksWrite     Scope = "webhooks:write"
	InboundRead       Scope = "inbound:read"
	InboundWrite      Scope = "inbound:write"
	InboundAdmin      Scope = "inbound:admin"
	ContactsRead      Scope = "contacts:read"
	ContactsWrite     Scope = "contacts:write"
	SuppressionsRead  Scope = "suppressions:read"
	SuppressionsWrite Scope = "suppressions:write"
	TemplatesRead     Scope = "templates:read"
	TemplatesWrite    Scope = "templates:write"
	TemplatesSend     Scope = "templates:send"
	EventsRead        Scope = "events:read"
	EventsSend        Scope = "events:send"
	TriggersRead      Scope = "triggers:read"
	TriggersWrite     Scope = "triggers:write"
	BroadcastsRead    Scope = "broadcasts:read"
	BroadcastsWrite   Scope = "broadcasts:write"
	StatsRead         Scope = "stats:read"
	SearchRead        Scope = "search:read"
	DmarcRead         Scope = "dmarc:read"
	TlsrptRead        Scope = "tlsrpt:read"
	InstanceRead      Scope = "instance:read"
	AuditAdmin        Scope = "audit:admin"
	SettingsAdmin     Scope = "settings:admin"
	ProjectsAdmin     Scope = "projects:admin"
	MembersAdmin      Scope = "members:admin"
	ApiKeysAdmin      Scope = "apikeys:admin"
	// SMS scopes (v1.0) are deliberately NOT covered by the legacy bundles:
	// send/read/inbound never imply sms:* — only admin (or the exact
	// granular scope) passes an sms check. SMS moves a different resource
	// (paid/carrier traffic) than the mail the legacy bundles were minted
	// for, so a mail key must not silently gain it.
	SMSRead  Scope = "sms:read"
	SMSSend  Scope = "sms:send"
	SMSAdmin Scope = "sms:admin"
	// Push scopes (v1.0) follow the same rule as SMS: legacy bundles never
	// imply push:*. push:write manages subscriptions (create/delete),
	// push:send queues and cancels messages, push:read reads both.
	PushRead  Scope = "push:read"
	PushSend  Scope = "push:send"
	PushWrite Scope = "push:write"
	// Verification/OTP scopes (v1.7) are never implied by legacy bundles.
	VerificationsRead  Scope = "verifications:read"
	VerificationsWrite Scope = "verifications:write"
	// Voice scopes (v1.7) are never implied by legacy bundles.
	VoiceRead  Scope = "voice:read"
	VoiceSend  Scope = "voice:send"
	VoiceAdmin Scope = "voice:admin"
)

// allScopes is the complete valid vocabulary: legacy bundles first, then the
// granular scopes in the order the spec's enum lists them.
var allScopes = []Scope{
	Send, Read, Inbound, Admin,
	EmailsRead, EmailsSend, EmailsAdmin,
	DomainsRead, DomainsWrite,
	ProvidersRead, ProvidersAdmin,
	WebhooksRead, WebhooksWrite,
	InboundRead, InboundWrite, InboundAdmin,
	ContactsRead, ContactsWrite,
	SuppressionsRead, SuppressionsWrite,
	TemplatesRead, TemplatesWrite, TemplatesSend,
	EventsRead, EventsSend,
	TriggersRead, TriggersWrite,
	BroadcastsRead, BroadcastsWrite,
	StatsRead, SearchRead, DmarcRead, TlsrptRead, InstanceRead,
	AuditAdmin, SettingsAdmin, ProjectsAdmin, MembersAdmin, ApiKeysAdmin,
	SMSRead, SMSSend, SMSAdmin,
	PushRead, PushSend, PushWrite,
	VerificationsRead, VerificationsWrite,
	VoiceRead, VoiceSend, VoiceAdmin,
}

// AllScopes returns every scope a key may carry, legacy and granular.
func AllScopes() []Scope { return slices.Clone(allScopes) }

// ValidScope reports whether s is a known scope string. Unknown values and
// wildcards ("*", "emails:*") are rejected; there is no wildcard in v1.
func ValidScope(s string) bool {
	return slices.ContainsFunc(allScopes, func(sc Scope) bool { return string(sc) == s })
}

// Mode says whether a key moves real mail. A test-mode key's sends are
// accepted and evented but never delivered.
type Mode string

const (
	Live Mode = "live"
	Test Mode = "test"
)

// ValidMode reports whether m is a mode a key or email may carry. Empty
// means live, for callers that treat an omitted mode as live.
func ValidMode(m string) bool {
	return m == "" || Mode(m) == Live || Mode(m) == Test
}

const (
	livePrefix = "hk_live_"
	testPrefix = "hk_test_"
)

var enc = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// New returns a fresh key in the given mode (anything but Test is live),
// the prefix that is safe to show again, and the hash to store.
func New(mode Mode) (key, prefix string, hash []byte) {
	p := livePrefix
	if mode == Test {
		p = testPrefix
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails on supported platforms (crypto/rand panics instead)
	key = p + enc.EncodeToString(b)
	return key, key[:len(p)+4], Hash(key)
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

const deviceTokenPrefix = "smsd_"

// NewDeviceToken returns a fresh Android SMS sender enrollment token, the
// prefix that is safe to show again, and the hash to store. Same shape and
// entropy as an API key; only the credential it unlocks differs (the
// /v1/sms-gateway/* device protocol, never an API key route).
func NewDeviceToken() (token, prefix string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token = deviceTokenPrefix + enc.EncodeToString(b)
	return token, token[:len(deviceTokenPrefix)+4], Hash(token)
}

// PlausibleDeviceToken rejects tokens that cannot be device tokens before
// any lookup.
func PlausibleDeviceToken(token string) bool {
	return strings.HasPrefix(token, deviceTokenPrefix) && len(token) <= 128
}

// The sms:* and push:* families are never implied by a legacy bundle
// (see Allows): only admin or the exact granular scope passes them.
//
// sendActionScopes are the granular actions the legacy send bundle covers:
// every route gated by send before v1.0 (email send/batch/cancel, template
// test-send, custom-event ingest).
var sendActionScopes = []Scope{EmailsSend, TemplatesSend, EventsSend}

// Allows reports whether a key with these scopes may act with scope s. The
// legacy admin bundle passes everything. A granular need is also met by the
// legacy bundle that historically covered it: read meets every :read need
// EXCEPT sms:read, send meets the send actions (sms:send is not one),
// inbound meets inbound:write. The sms:* family is never implied by a
// legacy bundle — only admin or the exact granular scope passes it.
// Legacy needs (Send/Read/Inbound/Admin) are met only by the exact bundle
// or admin, so a granular-only key never satisfies a legacy check.
func Allows(scopes []string, s Scope) bool {
	if slices.Contains(scopes, string(Admin)) {
		return true
	}
	if slices.Contains(scopes, string(s)) {
		return true
	}
	switch {
	case s == SMSRead || s == SMSSend || s == SMSAdmin || s == PushRead || s == PushSend || s == PushWrite || s == VerificationsRead || s == VerificationsWrite || s == VoiceRead || s == VoiceSend || s == VoiceAdmin:
		return false
	case strings.HasSuffix(string(s), ":read"):
		return slices.Contains(scopes, string(Read))
	case slices.Contains(sendActionScopes, s):
		return slices.Contains(scopes, string(Send))
	case s == InboundWrite:
		return slices.Contains(scopes, string(Inbound))
	}
	return false
}

// SendOnly reports whether scopes are exactly one send-capable scope and
// nothing else — the strict rule the SMTP submission listener applies, so a
// leaked app config cannot read mail. The granular emails:send alone is the
// same privilege as the legacy send bundle alone.
func SendOnly(scopes []string) bool {
	return len(scopes) == 1 && (scopes[0] == string(Send) || scopes[0] == string(EmailsSend))
}

// CanGrant reports whether a key holding callerScopes may mint a key with
// the requested scopes: it may grant only scopes it effectively holds. This
// stops an apikeys:admin-only key from minting a full admin key and
// escalating past its own privilege.
func CanGrant(callerScopes []string, requested []Scope) bool {
	for _, s := range requested {
		if !Allows(callerScopes, s) {
			return false
		}
	}
	return true
}
