package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestRecordProviderHealthMirrorsWorkerOutcomes(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	host := "127.0.0.1"
	pv, err := s.CreateProvider(ctx, store.Provider{
		ProjectID: p.ID, Name: "relay", Type: "smtp", Host: &host,
		CredentialsEncrypted: []byte("sealed"),
	})
	if err != nil {
		t.Fatal(err)
	}

	// A fresh row carries no health facts.
	got, err := s.GetProvider(ctx, p.ID, pv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConsecutiveFailures != 0 || got.CooldownUntil != nil || got.LastSuccessAt != nil || got.LastFailureAt != nil {
		t.Fatalf("fresh provider health: %+v", got)
	}

	until := time.Now().Add(5 * time.Minute)
	if err := s.RecordProviderFailure(ctx, p.ID, pv.ID, 3, &until); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetProvider(ctx, p.ID, pv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConsecutiveFailures != 3 || got.CooldownUntil == nil || got.CooldownUntil.Sub(until).Abs() > time.Second || got.LastFailureAt == nil {
		t.Fatalf("after failure: %+v", got)
	}

	if err := s.RecordProviderSuccess(ctx, p.ID, pv.ID); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetProvider(ctx, p.ID, pv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConsecutiveFailures != 0 || got.CooldownUntil != nil || got.LastSuccessAt == nil || got.LastFailureAt == nil {
		t.Fatalf("after success: %+v", got)
	}

	// Unknown and foreign-project ids are not found, never written.
	if err := s.RecordProviderFailure(ctx, p.ID, "pv_nope", 1, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown failure err=%v, want ErrNotFound", err)
	}
	other, _, _, err := s.CreateProject(ctx, "other", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordProviderSuccess(ctx, other.ID, pv.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign success err=%v, want ErrNotFound", err)
	}
}
