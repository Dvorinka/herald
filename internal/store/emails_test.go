package store_test

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func emailProject(t *testing.T, s *store.Store) string {
	t.Helper()
	p, _, _, err := s.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func createEmailAt(t *testing.T, pool *pgxpool.Pool, s *store.Store, projectID, subject string, tags map[string]string, to, cc []string, at time.Time) store.Email {
	t.Helper()
	text := "body"
	e, duplicate, err := s.CreateEmail(context.Background(), store.CreateEmailInput{
		ProjectID: projectID,
		Sender:    "billing@example.com",
		Subject:   subject,
		Text:      &text,
		Tags:      tags,
		To:        to,
		CC:        cc,
	})
	if err != nil || duplicate {
		t.Fatalf("create %s: duplicate=%v err=%v", subject, duplicate, err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE emails SET created_at = $2 WHERE id = $1`, e.ID, at); err != nil {
		t.Fatal(err)
	}
	e.CreatedAt = at
	return e
}

func emailIDs(emails []store.Email) []string {
	ids := make([]string, 0, len(emails))
	for _, e := range emails {
		ids = append(ids, e.ID)
	}
	return ids
}

func sameEmailIDs(emails []store.Email, want []string) bool {
	got := emailIDs(emails)
	sort.Strings(got)
	sortedWant := append([]string{}, want...)
	sort.Strings(sortedWant)
	return reflect.DeepEqual(got, sortedWant)
}

func TestListEmailsExactFilters(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)
	at := func(day int, hour int) time.Time {
		return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC)
	}

	invoiceOne := createEmailAt(t, pool, s, projectID, "Invoice one", map[string]string{"invoice": "INV-1"}, []string{"jordan.lee@example.com"}, nil, at(1, 10))
	invoiceTwo := createEmailAt(t, pool, s, projectID, "Invoice two", map[string]string{"invoice": "INV-2"}, []string{"Jordan.Lee@Example.com"}, nil, at(3, 10))
	wrongKey := createEmailAt(t, pool, s, projectID, "Same value elsewhere", map[string]string{"kind": "INV-1"}, []string{"ops@example.com"}, []string{"jordan.lee@example.com"}, at(6, 10))

	t.Run("tag matches the exact key and value", func(t *testing.T) {
		got, _, err := s.ListEmails(ctx, projectID, store.EmailFilter{TagKey: "invoice", TagValue: "INV-1", Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{invoiceOne.ID}; !reflect.DeepEqual(emailIDs(got), want) {
			t.Fatalf("ids %v, want %v", emailIDs(got), want)
		}
	})

	t.Run("to matches only To recipients case-insensitively", func(t *testing.T) {
		got, _, err := s.ListEmails(ctx, projectID, store.EmailFilter{To: "JORDAN.LEE@EXAMPLE.COM", Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{invoiceTwo.ID, invoiceOne.ID}; !sameEmailIDs(got, want) {
			t.Fatalf("ids %v, want %v; cc-only recipient %s must not match", emailIDs(got), want, wrongKey.ID)
		}
	})

	t.Run("after is inclusive and before is exclusive", func(t *testing.T) {
		after := at(3, 10)
		before := at(6, 10)
		got, _, err := s.ListEmails(ctx, projectID, store.EmailFilter{After: &after, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{wrongKey.ID, invoiceTwo.ID}; !sameEmailIDs(got, want) {
			t.Fatalf("after ids %v, want %v", emailIDs(got), want)
		}
		got, _, err = s.ListEmails(ctx, projectID, store.EmailFilter{Before: &before, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{invoiceTwo.ID, invoiceOne.ID}; !sameEmailIDs(got, want) {
			t.Fatalf("before ids %v, want %v", emailIDs(got), want)
		}
	})

	t.Run("cursor pagination keeps the filter", func(t *testing.T) {
		all, _, err := s.ListEmails(ctx, projectID, store.EmailFilter{To: "jordan.lee@example.com", Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if len(all) != 2 {
			t.Fatalf("unpaginated ids %v, want two rows", emailIDs(all))
		}
		first, next, err := s.ListEmails(ctx, projectID, store.EmailFilter{To: "jordan.lee@example.com", Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(first) != 1 || first[0].ID != all[0].ID || next != all[0].ID {
			t.Fatalf("first page ids %v next %q, want %s as row and cursor", emailIDs(first), next, all[0].ID)
		}
		second, next, err := s.ListEmails(ctx, projectID, store.EmailFilter{To: "jordan.lee@example.com", Cursor: next, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(second) != 1 || second[0].ID != all[1].ID || next != "" {
			t.Fatalf("second page ids %v next %q, want only %s", emailIDs(second), next, all[1].ID)
		}
	})

	t.Run("q matches tag values rather than keys", func(t *testing.T) {
		got, _, err := s.ListEmails(ctx, projectID, store.EmailFilter{Q: "kind", Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("q=kind ids %v, want none: the key name must not match", emailIDs(got))
		}
		got, _, err = s.ListEmails(ctx, projectID, store.EmailFilter{Q: "inv-1", Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{wrongKey.ID, invoiceOne.ID}; !sameEmailIDs(got, want) {
			t.Fatalf("q=inv-1 ids %v, want %v", emailIDs(got), want)
		}
	})

	t.Run("q matches provider message id and herald id, with wildcards escaped", func(t *testing.T) {
		if _, err := pool.Exec(ctx, `UPDATE emails SET provider_message_id = 'ses-0102018cPROVIDER42' WHERE id = $1`, invoiceOne.ID); err != nil {
			t.Fatal(err)
		}
		got, _, err := s.ListEmails(ctx, projectID, store.EmailFilter{Q: "PROVIDER42", Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{invoiceOne.ID}; !reflect.DeepEqual(emailIDs(got), want) {
			t.Fatalf("q=PROVIDER42 ids %v, want %v", emailIDs(got), want)
		}
		got, _, err = s.ListEmails(ctx, projectID, store.EmailFilter{Q: invoiceTwo.ID, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{invoiceTwo.ID}; !reflect.DeepEqual(emailIDs(got), want) {
			t.Fatalf("q=id ids %v, want %v", emailIDs(got), want)
		}
		got, _, err = s.ListEmails(ctx, projectID, store.EmailFilter{Q: "%", Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("q=%% ids %v, want none: LIKE wildcards must match literally", emailIDs(got))
		}
	})

	t.Run("q with a quote still matches tag values exactly", func(t *testing.T) {
		// A quote or backslash is escaped in the JSON text behind the
		// trigram tags prefilter, so such q values must take the exact
		// legacy predicate rather than silently miss the tag value.
		quoted := createEmailAt(t, pool, s, projectID, "Quoted tag", map[string]string{"note": `say a"b needle`}, []string{"ops@example.com"}, nil, at(7, 10))
		got, _, err := s.ListEmails(ctx, projectID, store.EmailFilter{Q: `a"b`, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{quoted.ID}; !reflect.DeepEqual(emailIDs(got), want) {
			t.Fatalf("q=a\"b ids %v, want %v", emailIDs(got), want)
		}
	})

	t.Run("filters combine", func(t *testing.T) {
		after := at(1, 0)
		before := at(4, 0)
		got, _, err := s.ListEmails(ctx, projectID, store.EmailFilter{
			TagKey: "invoice", TagValue: "INV-1", To: "jordan.lee@example.com", After: &after, Before: &before, Limit: 50,
		})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{invoiceOne.ID}; !reflect.DeepEqual(emailIDs(got), want) {
			t.Fatalf("ids %v, want %v", emailIDs(got), want)
		}
	})
}
