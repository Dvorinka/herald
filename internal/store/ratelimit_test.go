package store

import (
	"context"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func rateLimitProject(t *testing.T, st *Store) (projectID, keyID string) {
	t.Helper()
	project, _, _, err := st.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := st.CreateAPIKey(context.Background(), project.ID, "ci", []apikey.Scope{apikey.Admin}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	return project.ID, key.ID
}

func TestAllowRateDeniesWhenKeyBucketEmpty(t *testing.T) {
	ctx := context.Background()
	st := New(testdb.New(t))
	projectID, keyID := rateLimitProject(t, st)
	lim := RateLimit{KeyPerMinute: 2}

	for i := 0; i < 2; i++ {
		ok, _, err := st.AllowRate(ctx, projectID, keyID, lim)
		if err != nil || !ok {
			t.Fatalf("request %d: ok=%v err=%v, want allowed", i+1, ok, err)
		}
	}
	ok, wait, err := st.AllowRate(ctx, projectID, keyID, lim)
	if err != nil || ok {
		t.Fatalf("empty bucket: ok=%v err=%v, want denied", ok, err)
	}
	// Two per minute: one token takes 30s to refill.
	if wait < 25*time.Second || wait > 35*time.Second {
		t.Fatalf("wait=%v, want about 30s", wait)
	}
}

func TestAllowRateRefillsByElapsedTime(t *testing.T) {
	ctx := context.Background()
	st := New(testdb.New(t))
	projectID, keyID := rateLimitProject(t, st)
	lim := RateLimit{KeyPerMinute: 2}

	if ok, _, err := st.AllowRate(ctx, projectID, keyID, lim); err != nil || !ok {
		t.Fatalf("first: ok=%v err=%v", ok, err)
	}
	if ok, _, err := st.AllowRate(ctx, projectID, keyID, lim); err != nil || !ok {
		t.Fatalf("second: ok=%v err=%v", ok, err)
	}
	// Backdate the bucket by a minute: two tokens refill (capped at capacity).
	if _, err := st.db.Exec(ctx, `
		UPDATE rate_limit_buckets SET updated_at = now() - interval '1 minute'
		WHERE subject = $1`, "key:"+keyID); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := st.AllowRate(ctx, projectID, keyID, lim); err != nil || !ok {
		t.Fatalf("after refill: ok=%v err=%v, want allowed", ok, err)
	}
}

func TestAllowRateProjectBucketSharedAcrossKeys(t *testing.T) {
	ctx := context.Background()
	st := New(testdb.New(t))
	projectID, keyID := rateLimitProject(t, st)
	other, _, err := st.CreateAPIKey(ctx, projectID, "second", []apikey.Scope{apikey.Admin}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	lim := RateLimit{KeyPerMinute: 100, ProjectPerMinute: 1}

	if ok, _, err := st.AllowRate(ctx, projectID, keyID, lim); err != nil || !ok {
		t.Fatalf("first key: ok=%v err=%v", ok, err)
	}
	if ok, _, err := st.AllowRate(ctx, projectID, other.ID, lim); err != nil || ok {
		t.Fatalf("second key against spent project bucket: ok=%v err=%v, want denied", ok, err)
	}
	// The denial consumed nothing from the second key's own bucket: it can
	// still spend once the project bucket has refilled — tokens were not
	// burned on the rejected request.
	var keyTokens float64
	if err := st.db.QueryRow(ctx, `SELECT tokens FROM rate_limit_buckets WHERE subject = $1`, "key:"+other.ID).Scan(&keyTokens); err != nil {
		t.Fatal(err)
	}
	if keyTokens < 1 {
		t.Fatalf("second key tokens=%v after denial, want at least 1 (nothing consumed)", keyTokens)
	}
}

func TestAllowRateDisabledBucketsAlwaysAllow(t *testing.T) {
	ctx := context.Background()
	st := New(testdb.New(t))
	projectID, keyID := rateLimitProject(t, st)

	for i := 0; i < 5; i++ {
		ok, _, err := st.AllowRate(ctx, projectID, keyID, RateLimit{})
		if err != nil || !ok {
			t.Fatalf("disabled: ok=%v err=%v, want allowed", ok, err)
		}
	}
	var n int
	if err := st.db.QueryRow(ctx, `SELECT count(*) FROM rate_limit_buckets`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("disabled limits created %d bucket rows, want none", n)
	}
}
