package api

import (
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

func TestWebhookLifecycleEventFilters(t *testing.T) {
	for _, filter := range []string{
		"email.attempted", "inbound.failed", "inbound.duplicate", "domain.verified", "domain.failed", "domain.*",
		"webhook.endpoint_disabled", "webhook.*",
	} {
		if !validEventFilter(filter) {
			t.Errorf("%s rejected", filter)
		}
	}
	for _, stale := range []string{"inbound.parse_failed", "inbound.parsed"} {
		if validEventFilter(stale) {
			t.Errorf("stale event filter %q accepted", stale)
		}
	}
}

func TestEndpointDisableAtUsesFiveDays(t *testing.T) {
	since := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	got, ok := endpointJSON(store.WebhookEndpoint{FailingSince: &since})["disable_at"].(time.Time)
	if !ok {
		t.Fatal("disable_at is not a time.Time")
	}
	if want := since.Add(store.WebhookDisableAfter); !got.Equal(want) {
		t.Fatalf("disable_at = %s, want %s", got, want)
	}
}
