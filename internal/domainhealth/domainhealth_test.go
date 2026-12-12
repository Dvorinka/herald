package domainhealth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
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
