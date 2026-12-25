package domainhealth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// fakeResolver serves TXT values from a mutable map; a missing host is a
// DNS not-found, and failAll simulates a resolver outage. The blocklist
// maps are keyed the same way (IP/MX expansion hosts, and DNSBL query
// hosts for A answers); failBlocklist makes every blocklist lookup fail
// the way a resolver outage does.
type fakeResolver struct {
	values        map[string][]string
	failAll       bool
	ips           map[string][]net.IP
	mx            map[string][]*net.MX
	a             map[string][]net.IP
	failBlocklist bool
}

func (f *fakeResolver) lookup(_ context.Context, host string) ([]string, error) {
	if f.failAll {
		return nil, errors.New("servfail")
	}
	values, ok := f.values[host]
	if !ok {
		return nil, &net.DNSError{IsNotFound: true, Name: host}
	}
	return values, nil
}

func (f *fakeResolver) blocklistResolver() BlocklistResolver {
	return BlocklistResolver{LookupIP: f.lookupIP, LookupMX: f.lookupMX, LookupA: f.lookupA}
}

func (f *fakeResolver) lookupIP(_ context.Context, host string) ([]net.IP, error) {
	if f.failBlocklist {
		return nil, errors.New("servfail")
	}
	ips, ok := f.ips[host]
	if !ok {
		return nil, &net.DNSError{IsNotFound: true, Name: host}
	}
	return ips, nil
}

func (f *fakeResolver) lookupMX(_ context.Context, host string) ([]*net.MX, error) {
	if f.failBlocklist {
		return nil, errors.New("servfail")
	}
	mxs, ok := f.mx[host]
	if !ok {
		return nil, &net.DNSError{IsNotFound: true, Name: host}
	}
	return mxs, nil
}

func (f *fakeResolver) lookupA(_ context.Context, host string) ([]net.IP, error) {
	if f.failBlocklist {
		return nil, errors.New("servfail")
	}
	ips, ok := f.a[host]
	if !ok {
		return nil, &net.DNSError{IsNotFound: true, Name: host}
	}
	return ips, nil
}

func TestCheckOnceDetectsAndClearsDrift(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme Inc", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "test-public-key"
	d, err := st.CreateDomain(ctx, p.ID, "mail.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDomainChecked(ctx, d.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	// A pending domain never established its records resolve: the checker
	// must leave it alone.
	pending, err := st.CreateDomain(ctx, p.ID, "new.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}

	resolver := &fakeResolver{values: map[string][]string{
		"mail.acme.test":                   {"v=spf1 mx ~all"},
		"herald._domainkey.mail.acme.test": {"v=DKIM1; k=rsa; p=test-public-key"},
	}}
	c := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "", resolver.lookup, resolver.blocklistResolver())

	health := func(id string) store.Domain {
		t.Helper()
		got, err := st.GetDomain(ctx, p.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	at := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

	// Records as verified: no drift, checked_at recorded.
	if err := c.CheckOnce(ctx, at); err != nil {
		t.Fatal(err)
	}
	got := health(d.ID)
	if got.DNSDrift {
		t.Fatal("drift after healthy pass, want false")
	}
	if got.DNSCheckedAt == nil || !got.DNSCheckedAt.Equal(at) {
		t.Fatalf("dns_checked_at %v, want %v", got.DNSCheckedAt, at)
	}
	if got := health(pending.ID); got.DNSCheckedAt != nil || got.DNSDrift {
		t.Fatalf("pending domain health touched: %+v", got)
	}

	// SPF disappears: drift.
	delete(resolver.values, "mail.acme.test")
	later := at.Add(24 * time.Hour)
	if err := c.CheckOnce(ctx, later); err != nil {
		t.Fatal(err)
	}
	got = health(d.ID)
	if !got.DNSDrift {
		t.Fatal("drift after SPF disappeared, want true")
	}
	if got.DNSCheckedAt == nil || !got.DNSCheckedAt.Equal(later) {
		t.Fatalf("dns_checked_at %v, want %v", got.DNSCheckedAt, later)
	}
	if got.Status != "verified" {
		t.Fatalf("status %q, want untouched verified (health never rewrites verify status)", got.Status)
	}

	// A changed DKIM value is drift too, even with SPF restored.
	resolver.values["mail.acme.test"] = []string{"v=spf1 mx ~all"}
	resolver.values["herald._domainkey.mail.acme.test"] = []string{"v=DKIM1; k=rsa; p=rotated-key"}
	if err := c.CheckOnce(ctx, later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := health(d.ID); !got.DNSDrift {
		t.Fatal("drift after DKIM value changed, want true")
	}

	// Restored: drift clears.
	resolver.values["herald._domainkey.mail.acme.test"] = []string{"v=DKIM1; k=rsa; p=test-public-key"}
	restored := later.Add(2 * time.Hour)
	if err := c.CheckOnce(ctx, restored); err != nil {
		t.Fatal(err)
	}
	got = health(d.ID)
	if got.DNSDrift {
		t.Fatal("drift after records restored, want false")
	}
	if got.DNSCheckedAt == nil || !got.DNSCheckedAt.Equal(restored) {
		t.Fatalf("dns_checked_at %v, want %v", got.DNSCheckedAt, restored)
	}

	// Resolver outage: neither drift nor checked_at moves.
	resolver.failAll = true
	if err := c.CheckOnce(ctx, restored.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got = health(d.ID)
	if got.DNSDrift {
		t.Fatal("drift after resolver outage, want previous false")
	}
	if got.DNSCheckedAt == nil || !got.DNSCheckedAt.Equal(restored) {
		t.Fatalf("dns_checked_at %v after outage, want unchanged %v", got.DNSCheckedAt, restored)
	}
}

func TestCheckOnceWritesHealthHistorySnapshots(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme Inc", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "test-public-key"
	d, err := st.CreateDomain(ctx, p.ID, "mail.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDomainChecked(ctx, d.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	receivingOnly, err := st.CreateDomain(ctx, p.ID, "in.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDomainChecked(ctx, receivingOnly.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateDomainFlags(ctx, p.ID, receivingOnly.ID, false, true, store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	resolver := &fakeResolver{
		values: map[string][]string{
			"mail.acme.test":                   {"v=spf1 mx ~all"},
			"herald._domainkey.mail.acme.test": {"v=DKIM1; k=rsa; p=test-public-key"},
			"in.acme.test":                     {"v=spf1 mx ~all"},
			"herald._domainkey.in.acme.test":   {"v=DKIM1; k=rsa; p=test-public-key"},
		},
		a: map[string][]net.IP{},
	}
	c := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "", resolver.lookup, resolver.blocklistResolver())

	history := func(id string) []store.DomainHealthCheck {
		t.Helper()
		got, _, err := st.ListDomainHealthChecks(ctx, p.ID, id, "", 50)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	at := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

	// Healthy pass: one snapshot per verified domain.
	if err := c.CheckOnce(ctx, at); err != nil {
		t.Fatal(err)
	}
	got := history(d.ID)
	if len(got) != 1 {
		t.Fatalf("history after healthy pass = %d rows, want 1", len(got))
	}
	if got[0].DNSDrift || got[0].RecordsFound == nil || *got[0].RecordsFound != 2 || got[0].RecordsRequired != 2 || len(got[0].Blocklisted) != 0 || !got[0].CheckedAt.Equal(at) {
		t.Fatalf("healthy snapshot = %+v", got[0])
	}
	if ro := history(receivingOnly.ID); len(ro) != 1 || len(ro[0].Blocklisted) != 0 {
		t.Fatalf("receiving-only history = %+v, want one DNS snapshot, no blocklist", ro)
	}

	// SPF disappears: the new snapshot shows the drift.
	delete(resolver.values, "mail.acme.test")
	later := at.Add(24 * time.Hour)
	if err := c.CheckOnce(ctx, later); err != nil {
		t.Fatal(err)
	}
	got = history(d.ID)
	if len(got) != 2 || !got[0].DNSDrift || got[0].RecordsFound == nil || *got[0].RecordsFound != 1 {
		t.Fatalf("history after drift = %+v, want newest drift snapshot 1/2", got)
	}

	// Resolver outage on both checks: no snapshot, previous state stands.
	resolver.failAll = true
	resolver.failBlocklist = true
	if err := c.CheckOnce(ctx, later.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := history(d.ID); len(got) != 2 {
		t.Fatalf("history after outage = %d rows, want still 2", len(got))
	}

	// DNS recovers and the domain is now listed: the snapshot shows both.
	resolver.failAll = false
	resolver.failBlocklist = false
	resolver.values["mail.acme.test"] = []string{"v=spf1 mx ~all"}
	resolver.a["mail.acme.test.dbl.spamhaus.org"] = []net.IP{net.ParseIP("127.0.0.2")}
	listedAt := later.Add(48 * time.Hour)
	if err := c.CheckOnce(ctx, listedAt); err != nil {
		t.Fatal(err)
	}
	got = history(d.ID)
	if len(got) != 3 || got[0].DNSDrift || len(got[0].Blocklisted) != 1 || got[0].Blocklisted[0] != "dbl.spamhaus.org" {
		t.Fatalf("history after listing+recovery = %+v, want newest recovered-but-listed", got)
	}
	resolver.failBlocklist = true
	partialAt := listedAt.Add(24 * time.Hour)
	if err := c.CheckOnce(ctx, partialAt); err != nil {
		t.Fatal(err)
	}
	got = history(d.ID)
	if len(got) != 4 {
		t.Fatalf("history after blocklist outage = %d rows, want 4 (DNS succeeded)", len(got))
	}
	if got[0].RecordsFound == nil || len(got[0].Blocklisted) != 1 || got[0].Blocklisted[0] != "dbl.spamhaus.org" {
		t.Fatalf("partial snapshot = %+v, want previous listing carried forward", got[0])
	}
	resolver.failBlocklist = false

	// A failed history write never fails the check itself: drop the
	// table and the domain state still updates.
	if _, err := pool.Exec(ctx, `DROP TABLE domain_health_checks`); err != nil {
		t.Fatal(err)
	}
	delete(resolver.values, "mail.acme.test")
	if err := c.CheckOnce(ctx, partialAt.Add(24*time.Hour)); err != nil {
		t.Fatalf("CheckOnce with missing history table: %v", err)
	}
	gotDomain, err := st.GetDomain(ctx, p.ID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !gotDomain.DNSDrift {
		t.Fatal("drift state not updated when history write failed")
	}
}

func TestCheckOnceRunsDomainsConcurrently(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "acme", "Acme Inc", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "test-public-key"
	const n = 6
	for i := range n {
		d, err := st.CreateDomain(ctx, p.ID, fmt.Sprintf("m%d.acme.test", i), nil, nil, nil, []byte("sealed"), &publicKey)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.MarkDomainChecked(ctx, d.ID, "verified"); err != nil {
			t.Fatal(err)
		}
	}
	var inflight, maxInflight atomic.Int32
	lookup := func(_ context.Context, host string) ([]string, error) {
		cur := inflight.Add(1)
		for {
			m := maxInflight.Load()
			if cur <= m || maxInflight.CompareAndSwap(m, cur) {
				break
			}
		}
		defer inflight.Add(-1)
		time.Sleep(200 * time.Millisecond)
		switch host {
		case "m0.acme.test", "m1.acme.test", "m2.acme.test", "m3.acme.test", "m4.acme.test", "m5.acme.test":
			return []string{"v=spf1 mx ~all"}, nil
		default:
			return []string{"v=DKIM1; k=rsa; p=test-public-key"}, nil
		}
	}
	br := BlocklistResolver{
		LookupIP: func(_ context.Context, _ string) ([]net.IP, error) { return nil, &net.DNSError{IsNotFound: true} },
		LookupMX: func(_ context.Context, _ string) ([]*net.MX, error) { return nil, &net.DNSError{IsNotFound: true} },
		LookupA:  func(_ context.Context, _ string) ([]net.IP, error) { return nil, &net.DNSError{IsNotFound: true} },
	}
	c := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "", lookup, br)
	start := time.Now()
	if err := c.CheckOnce(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("pass took %v for %d slow domains; want concurrent (sequential would be >2.4s)", elapsed, n)
	}
	if got := maxInflight.Load(); got < 3 {
		t.Fatalf("max inflight TXT lookups = %d, want >=3", got)
	}
}
