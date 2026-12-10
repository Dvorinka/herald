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
