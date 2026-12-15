package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// ClearAlertState is predicated on the fired_at the caller read: a
// clear carrying a stale fired_at must not end (or report ending) a
// newer episode, and only the evaluator that actually cleared its
// episode reports true — exactly one [RESOLVED] per episode.
func TestClearAlertStatePredicatedOnFiredAt(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	kind := "bounce_rate"
	t1 := time.Now().UTC().Truncate(time.Hour)
	fired, isNew, err := s.TryFireAlertState(ctx, p.ID, kind, 0.1, t1)
	if err != nil || !isNew {
		t.Fatalf("fire: state=%+v new=%v err=%v, want a fresh episode", fired, isNew, err)
	}

	// Wrong fired_at: nothing clears, the episode stays active.
	cleared, err := s.ClearAlertState(ctx, p.ID, kind, t1.Add(time.Hour), 0.01, t1.Add(2*time.Hour))
	if err != nil || cleared {
		t.Fatalf("stale clear: cleared=%v err=%v, want false/nil", cleared, err)
	}
	state, err := s.GetAlertState(ctx, p.ID, kind)
	if err != nil {
		t.Fatal(err)
	}
	if state.ClearedAt != nil {
		t.Fatalf("state after stale clear: %+v, want still active", state)
	}

	// The fired_at the episode carries clears it exactly once.
	cleared, err = s.ClearAlertState(ctx, p.ID, kind, state.FiredAt, 0.01, t1.Add(2*time.Hour))
	if err != nil || !cleared {
		t.Fatalf("matching clear: cleared=%v err=%v, want true/nil", cleared, err)
	}
	state, err = s.GetAlertState(ctx, p.ID, kind)
	if err != nil || state.ClearedAt == nil {
		t.Fatalf("state after matching clear: %+v err=%v, want cleared", state, err)
	}
	cleared, err = s.ClearAlertState(ctx, p.ID, kind, state.FiredAt, 0.01, t1.Add(3*time.Hour))
	if err != nil || cleared {
		t.Fatalf("second clear: cleared=%v err=%v, want false/nil (already cleared)", cleared, err)
	}

	// A fresh episode refires with a new fired_at; a stale clear aimed
	// at the previous episode leaves the new one active and untouched.
	t2 := t1.Add(4 * time.Hour)
	refired, isNew, err := s.TryFireAlertState(ctx, p.ID, kind, 0.2, t2)
	if err != nil || !isNew {
		t.Fatalf("refire: state=%+v new=%v err=%v, want a fresh episode", refired, isNew, err)
	}
	cleared, err = s.ClearAlertState(ctx, p.ID, kind, t1, 0.01, t2.Add(time.Hour))
	if err != nil || cleared {
		t.Fatalf("previous-episode clear: cleared=%v err=%v, want false/nil", cleared, err)
	}
	state, err = s.GetAlertState(ctx, p.ID, kind)
	if err != nil {
		t.Fatal(err)
	}
	if state.ClearedAt != nil || !state.FiredAt.Equal(refired.FiredAt) {
		t.Fatalf("state after previous-episode clear: %+v, want the refired episode (%v) still active", state, refired.FiredAt)
	}
	cleared, err = s.ClearAlertState(ctx, p.ID, kind, refired.FiredAt, 0.01, t2.Add(time.Hour))
	if err != nil || !cleared {
		t.Fatalf("current-episode clear: cleared=%v err=%v, want true/nil", cleared, err)
	}
}
