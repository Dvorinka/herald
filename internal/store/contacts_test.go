package store_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func contactEventTypes(t *testing.T, pool *pgxpool.Pool, contactID string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT type FROM events WHERE subject_type = 'contact' AND subject_id = $1 ORDER BY created_at, id`, contactID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var typ string
		if err := rows.Scan(&typ); err != nil {
			t.Fatal(err)
		}
		out = append(out, typ)
	}
	return out
}

func TestContactLifecycleAndEvents(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)

	contact, err := s.CreateContact(ctx, projectID, "ada@example.com", map[string]any{"plan": "pro", "seats": float64(3)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(contact.ID, "con_") || contact.CreatedAt.IsZero() || contact.UpdatedAt.IsZero() {
		t.Fatalf("created = %+v, want con id and timestamps", contact)
	}
	if _, err := s.CreateContact(ctx, projectID, "ada@example.com", nil); !errors.Is(err, store.ErrExists) {
		t.Fatalf("duplicate email err = %v, want ErrExists", err)
	}

	newEmail := "ada.lovelace@example.com"
	newProperties := map[string]any{"plan": "enterprise"}
	updated, err := s.UpdateContact(ctx, projectID, contact.ID, &newEmail, &newProperties)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Email != newEmail || !reflect.DeepEqual(updated.Properties, newProperties) {
		t.Fatalf("updated = %+v, want replacement email/properties", updated)
	}
	before := updated.UpdatedAt
	noop, err := s.UpdateContact(ctx, projectID, contact.ID, &newEmail, &newProperties)
	if err != nil {
		t.Fatal(err)
	}
	if !noop.UpdatedAt.Equal(before) {
		t.Fatalf("no-op update bumped updated_at: %v -> %v", before, noop.UpdatedAt)
	}

	if err := s.DeleteContact(ctx, projectID, contact.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetContact(ctx, projectID, contact.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get deleted err = %v, want ErrNotFound", err)
	}
	wantEvents := []string{"contact.created", "contact.updated", "contact.deleted"}
	if got := contactEventTypes(t, pool, contact.ID); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("events = %v, want %v", got, wantEvents)
	}
}

func TestContactListFiltersKeysAndStream(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	projectID := emailProject(t, s)
	for _, row := range []store.ContactImportRow{
		{Email: "ada@example.com", Properties: map[string]any{"zeta": "1", "alpha": "engineer"}},
		{Email: "grace@example.com", Properties: map[string]any{"alpha": "admiral"}},
		{Email: "edsger@example.com", Properties: map[string]any{}},
	} {
		if _, err := s.CreateContact(ctx, projectID, row.Email, row.Properties); err != nil {
			t.Fatal(err)
		}
	}

	page, next, err := s.ListContacts(ctx, projectID, store.ContactFilter{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || next == "" {
		t.Fatalf("first page len=%d next=%q, want 2 and a cursor", len(page), next)
	}
	rest, next, err := s.ListContacts(ctx, projectID, store.ContactFilter{Limit: 2, Cursor: next})
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 1 || next != "" {
		t.Fatalf("second page len=%d next=%q, want 1 and no cursor", len(rest), next)
	}
	exact, _, err := s.ListContacts(ctx, projectID, store.ContactFilter{Email: "ada@example.com"})
	if err != nil || len(exact) != 1 {
		t.Fatalf("exact len=%d err=%v, want one", len(exact), err)
	}
	matches, _, err := s.ListContacts(ctx, projectID, store.ContactFilter{Q: "admir"})
	if err != nil || len(matches) != 1 || matches[0].Email != "grace@example.com" {
		t.Fatalf("q matches=%+v err=%v, want grace", matches, err)
	}
	if _, _, err := s.ListContacts(ctx, projectID, store.ContactFilter{Cursor: "con_missing"}); !errors.Is(err, store.ErrInvalidCursor) {
		t.Fatalf("unknown cursor err = %v, want ErrInvalidCursor", err)
	}

	keys, err := s.ContactPropertyKeys(ctx, projectID, store.ContactFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"alpha", "zeta"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	var streamed []string
	if err := s.StreamContacts(ctx, projectID, store.ContactFilter{}, func(c store.Contact) error {
		streamed = append(streamed, c.Email)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ada@example.com", "edsger@example.com", "grace@example.com"}; !reflect.DeepEqual(streamed, want) {
		t.Fatalf("streamed = %v, want email order %v", streamed, want)
	}
}

func TestImportContactsMergesAndSuppressesUnchangedEvents(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := emailProject(t, s)
	contact, err := s.CreateContact(ctx, projectID, "ada@example.com", map[string]any{"plan": "free", "keep": "yes"})
	if err != nil {
		t.Fatal(err)
	}

	created, updated, invalid, err := s.ImportContacts(ctx, projectID, []store.ContactImportRow{
		{Email: "ada@example.com", Properties: map[string]any{"plan": "pro"}},
		{Email: "grace@example.com", Properties: map[string]any{"plan": "free"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created != 1 || updated != 1 || len(invalid) != 0 {
		t.Fatalf("created=%d updated=%d invalid=%v, want 1/1/none", created, updated, invalid)
	}
	got, err := s.GetContact(ctx, projectID, contact.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Properties["plan"] != "pro" || got.Properties["keep"] != "yes" {
		t.Fatalf("merged properties = %v, want plan overwritten and keep retained", got.Properties)
	}

	created, updated, invalid, err = s.ImportContacts(ctx, projectID, []store.ContactImportRow{
		{Email: "ada@example.com", Properties: map[string]any{"plan": "pro"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created != 0 || updated != 0 || len(invalid) != 0 {
		t.Fatalf("unchanged import created=%d updated=%d invalid=%v, want 0/0/none", created, updated, invalid)
	}
	wantEvents := []string{"contact.created", "contact.updated"}
	if got := contactEventTypes(t, pool, contact.ID); !reflect.DeepEqual(got, wantEvents) {
		t.Fatalf("events = %v, want no duplicate unchanged update beyond %v", got, wantEvents)
	}
}

func TestImportContactsRejectsMergedPropertiesBeyondInvariant(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	projectID := emailProject(t, s)
	properties := map[string]any{}
	for i := 0; i < store.MaxContactProperties; i++ {
		properties[string(rune('a'+i/26))+string(rune('a'+i%26))] = i
	}
	if _, err := s.CreateContact(ctx, projectID, "full@example.com", properties); err != nil {
		t.Fatal(err)
	}

	created, updated, invalid, err := s.ImportContacts(ctx, projectID, []store.ContactImportRow{
		{Email: "full@example.com", Properties: map[string]any{"overflow": true}, Row: 7},
		{Email: "new@example.com", Properties: map[string]any{"plan": "free"}, Row: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created != 1 || updated != 0 || len(invalid) != 1 || invalid[0].Row != 7 {
		t.Fatalf("created=%d updated=%d invalid=%+v, want valid row committed and row 7 rejected", created, updated, invalid)
	}
}
