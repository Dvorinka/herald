package store

import (
	"context"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSuppressedAddressesMatchCaseInsensitiveExactAndDomainEntries(t *testing.T) {
	ctx := context.Background()
	st := New(testdb.New(t))
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	domain := "Example.NET"
	if _, err := st.CreateSuppression(ctx, project.ID, "manual", nil, &domain, "domain block", nil); err != nil {
		t.Fatal(err)
	}
	overlappingDomain := "Example.COM"
	if _, err := st.CreateSuppression(ctx, project.ID, "manual", nil, &overlappingDomain, "broad domain block", nil); err != nil {
		t.Fatal(err)
	}
	address := "Blocked@Example.com"
	if _, err := st.CreateSuppression(ctx, project.ID, "complaint", &address, nil, "exact block", nil); err != nil {
		t.Fatal(err)
	}

	hits, err := st.SuppressedAddresses(ctx, project.ID, []string{"blocked@example.com", "other@example.com", "user@example.net", "user@sub.example.net", "other@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 3 {
		t.Fatalf("hits=%v, want exact address and exact domains only", hits)
	}
	if got := hits["blocked@example.com"].Reason; got != "exact block" {
		t.Fatalf("exact address reason=%q, want exact entry to win over any domain entry", got)
	}
	if got := hits["other@example.com"].Reason; got != "broad domain block" {
		t.Fatalf("overlapping domain reason=%q", got)
	}
	if got := hits["user@example.net"].Reason; got != "domain block" {
		t.Fatalf("domain reason=%q", got)
	}
}

func TestListSuppressionsSearchesAddressDomainAndReason(t *testing.T) {
	ctx := context.Background()
	st := New(testdb.New(t))
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	address := "Blocked@Example.com"
	if _, err := st.CreateSuppression(ctx, project.ID, "bounce", &address, nil, "hard bounce at provider", nil); err != nil {
		t.Fatal(err)
	}
	domain := "spam.example.org"
	if _, err := st.CreateSuppression(ctx, project.ID, "manual", nil, &domain, "operator block", nil); err != nil {
		t.Fatal(err)
	}

	list := func(q string) []Suppression {
		t.Helper()
		got, _, err := st.ListSuppressions(ctx, project.ID, "", q, "", 50)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := list("blocked@example"); len(got) != 1 || got[0].Address == nil || *got[0].Address != "Blocked@Example.com" {
		t.Fatalf("q=address rows %+v, want the address entry", got)
	}
	if got := list("SPAM.EXAMPLE"); len(got) != 1 || got[0].Domain == nil || *got[0].Domain != domain {
		t.Fatalf("q=domain rows %+v, want the domain entry", got)
	}
	if got := list("hard bounce"); len(got) != 1 || got[0].Reason != "hard bounce at provider" {
		t.Fatalf("q=reason rows %+v, want the bounce entry", got)
	}
	if got := list("nomatch"); len(got) != 0 {
		t.Fatalf("q=nomatch rows %+v, want none", got)
	}
}

func TestSuppressedAddressesAreProjectScoped(t *testing.T) {
	ctx := context.Background()
	st := New(testdb.New(t))
	acme, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	globex, _, _, err := st.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	address := "blocked@example.com"
	if _, err := st.CreateSuppression(ctx, acme.ID, "manual", &address, nil, "acme only", nil); err != nil {
		t.Fatal(err)
	}
	hits, err := st.SuppressedAddresses(ctx, globex.ID, []string{address})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("suppression leaked across projects: %v", hits)
	}
}

func TestSuppressionsAreChannelScopedForSharedPhoneNumbers(t *testing.T) {
	ctx := context.Background()
	st := New(testdb.New(t))
	project, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	phone := "+14155550132"
	if _, err := st.CreateSuppression(ctx, project.ID, "voice", &phone, nil, "DNC", nil); err != nil {
		t.Fatalf("voice suppression: %v", err)
	}
	if _, err := st.CreateSuppression(ctx, project.ID, "sms", &phone, nil, "STOP", nil); err != nil {
		t.Fatalf("sms suppression alongside voice: %v", err)
	}
	smsHits, err := st.SuppressedAddressesForChannel(ctx, project.ID, "sms", []string{phone})
	if err != nil {
		t.Fatal(err)
	}
	if hit, ok := smsHits[phone]; !ok || hit.Type != "sms" {
		t.Fatalf("sms channel hits=%v, want sms row", smsHits)
	}
	voiceHits, err := st.SuppressedAddressesForChannel(ctx, project.ID, "voice", []string{phone})
	if err != nil {
		t.Fatal(err)
	}
	if hit, ok := voiceHits[phone]; !ok || hit.Type != "voice" {
		t.Fatalf("voice channel hits=%v, want voice row", voiceHits)
	}
	emailHits, err := st.SuppressedAddressesForChannel(ctx, project.ID, "email", []string{"user@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if len(emailHits) != 0 {
		t.Fatalf("email channel unexpectedly hit=%v", emailHits)
	}
}
