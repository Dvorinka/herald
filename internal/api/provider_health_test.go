package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type providerHealthResponse struct {
	ProviderID               string     `json:"provider_id"`
	Name                     string     `json:"name"`
	Type                     string     `json:"type"`
	Status                   string     `json:"status"`
	ConsecutiveFailures      int        `json:"consecutive_failures"`
	CooldownRemainingSeconds int        `json:"cooldown_remaining_seconds"`
	LastSuccessAt            *time.Time `json:"last_success_at"`
	LastFailureAt            *time.Time `json:"last_failure_at"`
	Sends24h                 int64      `json:"sends_24h"`
	Successes24h             int64      `json:"successes_24h"`
	Failures24h              int64      `json:"failures_24h"`
}

func seedHealthProvider(t *testing.T, d Deps, projectID, name string) store.Provider {
	t.Helper()
	host := "127.0.0.1"
	p, err := d.Store.CreateProvider(context.Background(), store.Provider{
		ProjectID: projectID, Name: name, Type: "smtp", Host: &host,
		CredentialsEncrypted: []byte("sealed"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func seedHealthEvent(t *testing.T, d Deps, projectID, typ, subject string, data map[string]any) store.Event {
	t.Helper()
	ev, err := d.Store.RecordEvent(context.Background(), projectID, typ, "email", subject, data)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func ageHealthEvent(t *testing.T, d Deps, id string, age time.Duration) {
	t.Helper()
	if _, err := d.DB.Exec(context.Background(), `UPDATE events SET created_at = $2 WHERE id = $1`, id, time.Now().Add(-age)); err != nil {
		t.Fatal(err)
	}
}

func getProviderHealth(t *testing.T, r http.Handler, key string) map[string]providerHealthResponse {
	t.Helper()
	rec := jsonRequest(t, r, "GET", "/v1/providers/health", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list provider health: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Data []providerHealthResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	byID := map[string]providerHealthResponse{}
	for _, h := range out.Data {
		byID[h.ProviderID] = h
	}
	return byID
}

func TestProviderHealth(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	healthy := seedHealthProvider(t, d, proj.ID, "a healthy")
	cooling := seedHealthProvider(t, d, proj.ID, "b cooling")
	streak := seedHealthProvider(t, d, proj.ID, "c streak")
	expired := seedHealthProvider(t, d, proj.ID, "d expired")

	// A foreign project's provider must never appear in this list.
	other, _, _, err := d.Store.CreateProject(ctx, "other", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	foreign := seedHealthProvider(t, d, other.ID, "foreign")

	attempt := func(p store.Provider, subject string) store.Event {
		return seedHealthEvent(t, d, proj.ID, "email.suppression_checked", subject, map[string]any{"provider_id": p.ID, "provider": "smtp", "attempt": 1})
	}

	// Healthy: two accepted handoffs in the window, one pair aged out.
	if err := d.Store.RecordProviderSuccess(ctx, proj.ID, healthy.ID); err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"em_h1", "em_h2"} {
		attempt(healthy, subject)
		seedHealthEvent(t, d, proj.ID, "email.sent", subject, map[string]any{"provider": "smtp"})
	}
	oldAttempt := attempt(healthy, "em_old")
	oldSent := seedHealthEvent(t, d, proj.ID, "email.sent", "em_old", map[string]any{"provider": "smtp"})
	ageHealthEvent(t, d, oldAttempt.ID, 25*time.Hour)
	ageHealthEvent(t, d, oldSent.ID, 25*time.Hour)

	// Degraded: an unbroken streak of two, no cooldown yet.
	for i := 1; i <= 2; i++ {
		if err := d.Store.RecordProviderFailure(ctx, proj.ID, streak.ID, i, nil); err != nil {
			t.Fatal(err)
		}
	}
	attempt(streak, "em_s1")
	seedHealthEvent(t, d, proj.ID, "email.failover", "em_s1", map[string]any{"provider_id": streak.ID, "outcome": "transient_failure"})

	// Cooldown: three strikes put the deadline ~4 minutes out.
	until := time.Now().Add(4 * time.Minute)
	for i := 1; i <= 3; i++ {
		var deadline *time.Time
		if i == 3 {
			deadline = &until
		}
		if err := d.Store.RecordProviderFailure(ctx, proj.ID, cooling.ID, i, deadline); err != nil {
			t.Fatal(err)
		}
	}
	for _, subject := range []string{"em_c1", "em_c2", "em_c3"} {
		attempt(cooling, subject)
		seedHealthEvent(t, d, proj.ID, "email.failover", subject, map[string]any{"provider_id": cooling.ID, "outcome": "transient_failure"})
	}

	// Expired cooldown: the streak reads cleared, matching the worker.
	past := time.Now().Add(-time.Minute)
	if err := d.Store.RecordProviderFailure(ctx, proj.ID, expired.ID, 3, &past); err != nil {
		t.Fatal(err)
	}

	byID := getProviderHealth(t, r, key)
	if len(byID) != 4 {
		t.Fatalf("health entries=%d, want 4 (foreign excluded): %+v", len(byID), byID)
	}
	if _, ok := byID[foreign.ID]; ok {
		t.Fatalf("foreign provider %s in health list", foreign.ID)
	}

	h := byID[healthy.ID]
	if h.Status != "healthy" || h.ConsecutiveFailures != 0 || h.CooldownRemainingSeconds != 0 ||
		h.Sends24h != 2 || h.Successes24h != 2 || h.Failures24h != 0 || h.LastSuccessAt == nil || h.LastFailureAt != nil {
		t.Fatalf("healthy: %+v", h)
	}
	h = byID[streak.ID]
	if h.Status != "degraded" || h.ConsecutiveFailures != 2 || h.Sends24h != 1 || h.Successes24h != 0 || h.Failures24h != 1 || h.LastFailureAt == nil {
		t.Fatalf("streak: %+v", h)
	}
	h = byID[cooling.ID]
	if h.Status != "cooldown" || h.ConsecutiveFailures != 3 || h.Sends24h != 3 || h.Failures24h != 3 ||
		h.CooldownRemainingSeconds <= 0 || h.CooldownRemainingSeconds > 300 {
		t.Fatalf("cooling: %+v", h)
	}
	h = byID[expired.ID]
	if h.Status != "healthy" || h.ConsecutiveFailures != 0 || h.CooldownRemainingSeconds != 0 {
		t.Fatalf("expired cooldown must read healthy with a cleared streak: %+v", h)
	}

	// Read scope suffices; a send-only key is refused.
	_, readerKey, err := d.Store.CreateAPIKey(ctx, proj.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	if got := getProviderHealth(t, r, readerKey); len(got) != 4 {
		t.Fatalf("read-scope health entries=%d, want 4", len(got))
	}
	_, sendKey, err := d.Store.CreateAPIKey(ctx, proj.ID, "sender", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/providers/health", sendKey, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("send-only health: %d %s, want 403", rec.Code, rec.Body)
	}
}

func TestProviderHealthEmptyProject(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "GET", "/v1/providers/health", key, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"data\":[]}" {
		t.Fatalf("empty health: %d %s", rec.Code, rec.Body)
	}
}
