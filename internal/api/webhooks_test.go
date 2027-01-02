package api

import (
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

func TestWebhookLifecycleEventFilters(t *testing.T) {
	for _, filter := range []string{
		"*",
		"email.attempted", "email.opened", "email.clicked", "email.replied",
		"inbound.failed", "inbound.duplicate", "inbound.dropped",
		"domain.created", "domain.updated", "domain.deleted", "domain.provider_changed",
		"domain.verified", "domain.failed", "domain.degraded", "domain.*",
		"webhook.endpoint_disabled", "webhook.*",
		"contact.*", "contact.created", "contact.erased", "contact.topics_updated",
		"sms.*", "sms.received", "sms.opted_out",
		"push.*", "push.subscription_gone",
		"voice.*", "voice.completed", "voice.received",
		"broadcast.*", "broadcast.started",
		"verification.*", "verification.verified",
	} {
		if !validEventFilter(filter) {
			t.Errorf("%s rejected", filter)
		}
	}
	for _, stale := range []string{"inbound.parse_failed", "inbound.parsed", "unknown.*", "email.bogus", "email.a.b"} {
		if validEventFilter(stale) {
			t.Errorf("invalid event filter %q accepted", stale)
		}
	}
}

func TestEndpointDisableAtUsesFiveDays(t *testing.T) {
	since := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	got, ok := (&handlers{}).endpointJSON(store.WebhookEndpoint{FailingSince: &since})["disable_at"].(time.Time)
	if !ok {
		t.Fatal("disable_at is not a time.Time")
	}
	if want := since.Add(store.WebhookDisableAfter); !got.Equal(want) {
		t.Fatalf("disable_at = %s, want %s", got, want)
	}
}

func TestEndpointJSONHidesExpiredRotation(t *testing.T) {
	expired := time.Now().UTC().Add(-time.Minute)
	if got := (&handlers{}).endpointJSON(store.WebhookEndpoint{PreviousSecretExpiresAt: &expired})["old_secret_expires_at"]; got != nil {
		t.Fatalf("expired rotation exposed as active: %v", got)
	}
	active := time.Now().UTC().Add(time.Hour)
	got, ok := (&handlers{}).endpointJSON(store.WebhookEndpoint{PreviousSecretExpiresAt: &active})["old_secret_expires_at"].(*time.Time)
	if !ok || !got.Equal(active) {
		t.Fatalf("active rotation expiry = %v, want %s", got, active)
	}
}
