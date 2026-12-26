package domainhealth

import (
	"context"
	"io"
	"log/slog"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestCheckOnceBlocklistDetectsDomainAndIPListings(t *testing.T) {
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
	// Receiving-only and pending domains are never blocklist-checked.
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
	pending, err := st.CreateDomain(ctx, p.ID, "new.acme.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}

	domainIP := net.ParseIP("192.0.2.10")
	mxIP := net.ParseIP("198.51.100.7")
	resolver := &fakeResolver{
		values: map[string][]string{
			"mail.acme.test":                   {"v=spf1 mx ~all"},
			"herald._domainkey.mail.acme.test": {"v=DKIM1; k=rsa; p=test-public-key"},
			"in.acme.test":                     {"v=spf1 mx ~all"},
			"herald._domainkey.in.acme.test":   {"v=DKIM1; k=rsa; p=test-public-key"},
		},
		ips: map[string][]net.IP{
			"mail.acme.test": {domainIP},
			"mx.acme.test":   {mxIP},
			"in.acme.test":   {net.ParseIP("203.0.113.9")},
			"mx2.acme.test":  {domainIP}, // duplicate IP: expanded once
		},
		mx: map[string][]*net.MX{
			"mail.acme.test": {{Host: "mx.acme.test.", Pref: 20}, {Host: "mx2.acme.test.", Pref: 10}},
		},
		a: map[string][]net.IP{},
	}
	c := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "", resolver.lookup, resolver.blocklistResolver())

	domain := func(id string) store.Domain {
		t.Helper()
		got, err := st.GetDomain(ctx, p.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	at := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	wantZones := func(step string, want []string, wantAt time.Time) {
		t.Helper()
		got := domain(d.ID)
		if !slices.Equal(got.Blocklisted, want) {
			t.Fatalf("%s: blocklisted %v, want %v", step, got.Blocklisted, want)
		}
		if got.BlocklistCheckedAt == nil || !got.BlocklistCheckedAt.Equal(wantAt) {
			t.Fatalf("%s: blocklist_checked_at %v, want %v", step, got.BlocklistCheckedAt, wantAt)
		}
	}

	// Clean: every DNSBL query is NXDOMAIN.
	if err := c.CheckOnce(ctx, at); err != nil {
		t.Fatal(err)
	}
	wantZones("clean pass", []string{}, at)
	if got := domain(receivingOnly.ID); got.BlocklistCheckedAt != nil || len(got.Blocklisted) != 0 {
		t.Fatalf("receiving-only domain blocklist-touched: %+v", got)
	}
	if got := domain(pending.ID); got.BlocklistCheckedAt != nil || len(got.Blocklisted) != 0 {
		t.Fatalf("pending domain blocklist-touched: %+v", got)
	}

	// Listed by domain name on one domain zone.
	resolver.a["mail.acme.test.dbl.spamhaus.org"] = []net.IP{net.ParseIP("127.0.0.2")}
	at2 := at.Add(time.Hour)
	if err := c.CheckOnce(ctx, at2); err != nil {
		t.Fatal(err)
	}
	wantZones("domain-zone listing", []string{"dbl.spamhaus.org"}, at2)

	// Domain listing clears; the MX host's IP is listed on the IP zone.
	delete(resolver.a, "mail.acme.test.dbl.spamhaus.org")
	resolver.a["7.100.51.198.zen.spamhaus.org"] = []net.IP{net.ParseIP("127.0.0.11")}
	at3 := at.Add(2 * time.Hour)
	if err := c.CheckOnce(ctx, at3); err != nil {
		t.Fatal(err)
	}
	wantZones("MX IP listing", []string{"zen.spamhaus.org"}, at3)

	// The domain's own A IP is listed too: same zone, still one entry.
	resolver.a["10.2.0.192.zen.spamhaus.org"] = []net.IP{net.ParseIP("127.0.0.11")}
	at4 := at.Add(3 * time.Hour)
	if err := c.CheckOnce(ctx, at4); err != nil {
		t.Fatal(err)
	}
	wantZones("domain A IP listing", []string{"zen.spamhaus.org"}, at4)

	// Resolver outage: previous listing and checked_at stand.
	resolver.failBlocklist = true
	if err := c.CheckOnce(ctx, at.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	wantZones("resolver outage keeps previous", []string{"zen.spamhaus.org"}, at4)

	// Spamhaus policy/open-resolver diagnostic code (127.255.255.254): treated
	// as a lookup failure, never a false positive listing.
	resolver.failBlocklist = false
	delete(resolver.a, "7.100.51.198.zen.spamhaus.org")
	delete(resolver.a, "10.2.0.192.zen.spamhaus.org")
	resolver.a["mail.acme.test.dbl.spamhaus.org"] = []net.IP{net.ParseIP("127.255.255.254")}
	if err := c.CheckOnce(ctx, at.Add(36*time.Hour)); err != nil {
		t.Fatal(err)
	}
	wantZones("diagnostic code keeps previous", []string{"zen.spamhaus.org"}, at4)

	// Delisted everywhere: clean again.
	delete(resolver.a, "mail.acme.test.dbl.spamhaus.org")
	at5 := at.Add(48 * time.Hour)
	if err := c.CheckOnce(ctx, at5); err != nil {
		t.Fatal(err)
	}
	wantZones("delisted", []string{}, at5)
}

func TestBlocklistDisabledMakesNoQueries(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "sovereign", "Sovereign", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	publicKey := "test-public-key"
	d, err := st.CreateDomain(ctx, p.ID, "mail.sov.test", nil, nil, nil, []byte("sealed"), &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDomainChecked(ctx, d.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	queried := false
	br := BlocklistResolver{
		LookupIP: func(context.Context, string) ([]net.IP, error) { queried = true; return nil, nil },
		LookupMX: func(context.Context, string) ([]*net.MX, error) { queried = true; return nil, nil },
		LookupA:  func(context.Context, string) ([]net.IP, error) { queried = true; return nil, nil },
	}
	txt := func(_ context.Context, host string) ([]string, error) {
		switch host {
		case "mail.sov.test":
			return []string{"v=spf1 mx ~all"}, nil
		case "herald._domainkey.mail.sov.test":
			return []string{"v=DKIM1; k=rsa; p=test-public-key"}, nil
		}
		return nil, &net.DNSError{IsNotFound: true, Name: host}
	}
	c := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "", txt, br, WithBlocklistZones([]string{}, []string{}))
	if err := c.CheckOnce(ctx, time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if queried {
		t.Fatal("disabled DNSBL still issued external lookups")
	}
}
