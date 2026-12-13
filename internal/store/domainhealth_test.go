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

func TestDomainHealthHistoryInsertListAndIsolation(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	other, _, _, err := s.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "public-key"
	d, err := s.CreateDomain(ctx, p.ID, "mail.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	otherDomain, err := s.CreateDomain(ctx, other.ID, "mail.globex.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	two := 2
	one := 1
	record := func(projectID, domainID string, checkedAt time.Time, drift bool, found *int, zones []string) store.DomainHealthCheck {
		t.Helper()
		c, err := s.RecordDomainHealthCheck(ctx, store.DomainHealthCheck{
			ProjectID: projectID, DomainID: domainID, CheckedAt: checkedAt,
			DNSDrift: drift, RecordsFound: found, RecordsRequired: 2, Blocklisted: zones,
		})
		if err != nil {
			t.Fatal(err)
		}
		if c.ID == "" {
			t.Fatal("recorded check has no id")
		}
		return c
	}
	healthy := record(p.ID, d.ID, at, false, &two, []string{})
	drifted := record(p.ID, d.ID, at.Add(24*time.Hour), true, &one, []string{})
	listed := record(p.ID, d.ID, at.Add(48*time.Hour), true, nil, []string{"zen.spamhaus.org"})
	record(other.ID, otherDomain.ID, at.Add(72*time.Hour), false, &two, []string{})

	// Newest first, domain- and project-scoped.
	got, next, err := s.ListDomainHealthChecks(ctx, p.ID, d.ID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if next != "" || len(got) != 3 {
		t.Fatalf("list = %d rows next %q, want 3 rows no cursor", len(got), next)
	}
	wantIDs := []string{listed.ID, drifted.ID, healthy.ID}
	for i, want := range wantIDs {
		if got[i].ID != want {
			t.Fatalf("row %d id %q, want %q (newest first)", i, got[i].ID, want)
		}
	}
	if got[0].RecordsFound != nil {
		t.Fatalf("failed-lookup snapshot records_found %v, want null", *got[0].RecordsFound)
	}
	if got[0].DNSDrift != true || len(got[0].Blocklisted) != 1 || got[0].Blocklisted[0] != "zen.spamhaus.org" {
		t.Fatalf("listed snapshot = %+v", got[0])
	}
	if got[2].RecordsFound == nil || *got[2].RecordsFound != 2 || got[2].RecordsRequired != 2 {
		t.Fatalf("healthy snapshot counts = %+v", got[2])
	}

	// Cursor paging walks the same order.
	page1, next, err := s.ListDomainHealthChecks(ctx, p.ID, d.ID, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page1) != 2 || next != drifted.ID {
		t.Fatalf("page1 = %d rows next %q, want 2/%q", len(page1), next, drifted.ID)
	}
	page2, next, err := s.ListDomainHealthChecks(ctx, p.ID, d.ID, next, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 1 || page2[0].ID != healthy.ID || next != "" {
		t.Fatalf("page2 = %+v next %q, want [%s] no cursor", page2, next, healthy.ID)
	}

	// A cursor from another project (or domain) is invalid, never a leak.
	if _, _, err := s.ListDomainHealthChecks(ctx, other.ID, otherDomain.ID, healthy.ID, 50); !errors.Is(err, store.ErrInvalidCursor) {
		t.Fatalf("foreign cursor err = %v, want ErrInvalidCursor", err)
	}
	if _, _, err := s.ListDomainHealthChecks(ctx, p.ID, d.ID, "dhc_nope", 50); !errors.Is(err, store.ErrInvalidCursor) {
		t.Fatalf("unknown cursor err = %v, want ErrInvalidCursor", err)
	}

	// The other project's domain sees only its own snapshot.
	foreign, _, err := s.ListDomainHealthChecks(ctx, other.ID, otherDomain.ID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(foreign) != 1 || foreign[0].DomainID != otherDomain.ID {
		t.Fatalf("foreign list = %+v, want its single snapshot", foreign)
	}
}

func TestDomainHealthHistorySweepPrunesOldSnapshots(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "public-key"
	d, err := s.CreateDomain(ctx, p.ID, "mail.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, checkedAt := range []time.Time{now.Add(-200 * 24 * time.Hour), now.Add(-24 * time.Hour)} {
		if _, err := s.RecordDomainHealthCheck(ctx, store.DomainHealthCheck{
			ProjectID: p.ID, DomainID: d.ID, CheckedAt: checkedAt, RecordsRequired: 2, Blocklisted: []string{},
		}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.SweepRetentionOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.HealthChecksDeleted != 1 {
		t.Fatalf("health checks deleted = %d, want 1 (the 200-day-old row)", res.HealthChecksDeleted)
	}
	got, _, err := s.ListDomainHealthChecks(ctx, p.ID, d.ID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("remaining snapshots = %d, want 1", len(got))
	}
}
