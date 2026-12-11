package store_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// Ids minted in one millisecond sort randomly, so the event log must keep
// insertion order on its own. The ids here are written in reverse sort
// order on purpose: listing and paging must still follow insertion order.
func TestListEventsKeepsInsertionOrderAcrossSameMillisecondIDs(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	inserted := []struct{ id, typ string }{
		{"ev_01JE6X2M8QZZZZZZZZZZZZZZZ3", "email.scheduled"},
		{"ev_01JE6X2M8QZZZZZZZZZZZZZZZ2", "email.queued"},
		{"ev_01JE6X2M8QZZZZZZZZZZZZZZZ1", "email.attempted"},
	}
	for _, e := range inserted {
		if _, err := pool.Exec(ctx, `
			INSERT INTO events (id, project_id, type, subject_type, subject_id)
			VALUES ($1, $2, $3, 'email', 'em_same_ms')`, e.id, p.ID, e.typ); err != nil {
			t.Fatal(err)
		}
	}

	timeline, _, err := s.ListEvents(ctx, p.ID, "em_same_ms", "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := types(timeline), []string{"email.scheduled", "email.queued", "email.attempted"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("subject timeline %v, want %v", got, want)
	}

	first, next, err := s.ListEvents(ctx, p.ID, "", "", "", 2)
	if err != nil {
		t.Fatal(err)
	}
	rest, _, err := s.ListEvents(ctx, p.ID, "", "", next, 2)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range append(first, rest...) {
		if e.SubjectID == "em_same_ms" {
			got = append(got, e.Type)
		}
	}
	if want := []string{"email.attempted", "email.queued", "email.scheduled"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("paged newest-first %v, want %v", got, want)
	}
}

func types(events []store.Event) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Type)
	}
	return out
}
