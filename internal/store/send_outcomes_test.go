package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func seedClaimed(t *testing.T, ctx context.Context, s *store.Store, projectID string, n int) []store.Email {
	t.Helper()
	text := "outcome body"
	for i := 0; i < n; i++ {
		if _, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
			ProjectID: projectID, Sender: "sender@example.com", Subject: fmt.Sprintf("outcome %d", i),
			Text: &text, To: []string{fmt.Sprintf("to%d@example.net", i)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	claimed, err := s.ClaimEmails(ctx, "fake", n)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != n {
		t.Fatalf("claimed %d, want %d", len(claimed), n)
	}
	return claimed
}

func sentOutcome(e store.Email) store.SendOutcome {
	name := "fake"
	msgID := "fake:" + e.ID
	return store.SendOutcome{
		EmailID: e.ID, ProjectID: e.ProjectID,
		HasTerminal: true, Status: "sent",
		Detail: "The provider accepted the message", Response: msgID,
		Provider: &name, ProviderMessageID: &msgID,
		Events: []store.PendingEvent{{Type: "email.suppression_checked", Data: map[string]any{
			"detail": "Suppression check passed before provider handoff attempt 1", "attempt": 1, "provider": "fake",
		}}},
	}
}

func countEvents(t *testing.T, ctx context.Context, pool *pgxpool.Pool, projectID, typ string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = $2`, projectID, typ).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A batch of outcomes commits together: statuses, events, last_event_at,
// recipient flips and health mirrors all land from the one call.
func TestCommitSendOutcomesBatchLandsTogether(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	host := "127.0.0.1"
	pv, err := s.CreateProvider(ctx, store.Provider{
		ProjectID: p.ID, Name: "relay", Type: "smtp", Host: &host,
		CredentialsEncrypted: []byte("sealed"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordProviderFailure(ctx, p.ID, pv.ID, 2, nil); err != nil {
		t.Fatal(err)
	}

	claimed := seedClaimed(t, ctx, s, p.ID, 3)
	next := time.Now().Add(30 * time.Second)
	oc0 := sentOutcome(claimed[0])
	oc0.Health = []store.ProviderHealthWrite{{ProjectID: p.ID, ProviderID: pv.ID, Success: true}}
	oc1 := sentOutcome(claimed[1])
	oc1.HasTerminal, oc1.Status = true, "failed"
	oc1.Detail, oc1.Response = "The provider rejected the message.", "550 no"
	oc1.ProviderMessageID = nil
	oc2 := sentOutcome(claimed[2])
	oc2.Status, oc2.Detail, oc2.Response, oc2.NextAttempt = "queued", "The provider could not be reached; herald will retry", "451 later", &next
	oc2.ProviderMessageID = nil

	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{oc0, oc1, oc2}); err != nil {
		t.Fatal(err)
	}

	statuses := map[string]string{}
	for _, e := range claimed {
		got, err := s.GetEmail(ctx, p.ID, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		statuses[e.ID] = got.Status
		if got.LastEventAt == nil {
			t.Fatalf("email %s last_event_at not stamped", e.ID)
		}
	}
	if statuses[claimed[0].ID] != "sent" || statuses[claimed[1].ID] != "failed" || statuses[claimed[2].ID] != "queued" {
		t.Fatalf("statuses=%v, want sent/failed/queued", statuses)
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.sent"); got != 1 {
		t.Fatalf("sent events=%d, want 1", got)
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.failed"); got != 1 {
		t.Fatalf("failed events=%d, want 1", got)
	}
	var retryEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.queued' AND data->>'detail' = 'The provider could not be reached; herald will retry'`, claimed[2].ID).Scan(&retryEvents); err != nil {
		t.Fatal(err)
	}
	if retryEvents != 1 {
		t.Fatalf("retry terminal events=%d, want 1", retryEvents)
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.suppression_checked"); got != 3 {
		t.Fatalf("suppression_checked events=%d, want 3 (one per outcome)", got)
	}
	var recipientsSent int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM email_recipients WHERE email_id = $1 AND status = 'sent'`, claimed[0].ID).Scan(&recipientsSent); err != nil {
		t.Fatal(err)
	}
	if recipientsSent != 1 {
		t.Fatalf("sent recipients=%d, want 1", recipientsSent)
	}
	gotPV, err := s.GetProvider(ctx, p.ID, pv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPV.ConsecutiveFailures != 0 || gotPV.LastSuccessAt == nil {
		t.Fatalf("provider health after batch success mirror: %+v", gotPV)
	}
}

// A commit that never lands (cancelled context standing in for a crash
// mid-batch) leaves every email 'sending' with no outcome events, and
// the lease reclaim hands the whole batch back for a clean retry: no
// outcome lost, none duplicated.
func TestCommitSendOutcomesRollbackLeavesBatchReclaimable(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	claimed := seedClaimed(t, ctx, s, p.ID, 3)
	outcomes := []store.SendOutcome{sentOutcome(claimed[0]), sentOutcome(claimed[1]), sentOutcome(claimed[2])}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.CommitSendOutcomes(cancelled, outcomes); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled commit err=%v, want context.Canceled", err)
	}
	for _, e := range claimed {
		got, err := s.GetEmail(ctx, p.ID, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "sending" {
			t.Fatalf("email %s status=%s after rolled-back commit, want sending", e.ID, got.Status)
		}
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.sent"); got != 0 {
		t.Fatalf("sent events=%d after rollback, want 0", got)
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.suppression_checked"); got != 0 {
		t.Fatalf("suppression_checked events=%d after rollback, want 0", got)
	}

	if _, err := pool.Exec(ctx, `UPDATE emails SET updated_at = now() - interval '3 minutes' WHERE project_id = $1 AND status = 'sending'`, p.ID); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := s.ClaimEmails(ctx, "fake", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 3 {
		t.Fatalf("reclaimed %d, want 3", len(reclaimed))
	}
	retry := []store.SendOutcome{sentOutcome(reclaimed[0]), sentOutcome(reclaimed[1]), sentOutcome(reclaimed[2])}
	if err := s.CommitSendOutcomes(ctx, retry); err != nil {
		t.Fatal(err)
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.sent"); got != 3 {
		t.Fatalf("sent events=%d after reclaim+commit, want exactly 3", got)
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.suppression_checked"); got != 3 {
		t.Fatalf("suppression_checked events=%d after reclaim+commit, want exactly 3", got)
	}
}

// One outcome's write failing rolls the whole batch back: emails whose
// updates already ran in the transaction stay 'sending' with no events.
func TestCommitSendOutcomesFailureRollsBackWholeBatch(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	claimed := seedClaimed(t, ctx, s, p.ID, 3)
	if _, err := pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION reject_outcome_update() RETURNS trigger AS $$
		BEGIN
			IF NEW.id = '%s' THEN RAISE EXCEPTION 'outcome update unavailable'; END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql`, claimed[1].ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TRIGGER reject_outcome_update BEFORE UPDATE ON emails
		FOR EACH ROW EXECUTE FUNCTION reject_outcome_update()`); err != nil {
		t.Fatal(err)
	}

	outcomes := []store.SendOutcome{sentOutcome(claimed[0]), sentOutcome(claimed[1]), sentOutcome(claimed[2])}
	if err := s.CommitSendOutcomes(ctx, outcomes); err == nil {
		t.Fatal("batch commit with a failing outcome err=nil, want error")
	}
	for _, e := range claimed {
		got, err := s.GetEmail(ctx, p.ID, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "sending" {
			t.Fatalf("email %s status=%s after failed batch, want sending (whole batch rolled back)", e.ID, got.Status)
		}
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.sent"); got != 0 {
		t.Fatalf("sent events=%d after failed batch, want 0", got)
	}
}

// A RequeueForDirect outcome (a fast-path claim that turned out to
// resolve to a direct provider) returns the row to 'queued'
// immediately claimable, undoes the claim's attempts increment, and
// writes no error or failure event — and committing it again once
// the row has left 'sending' is a no-op.
func TestCommitSendOutcomesRequeueForDirectRestoresQueuedWithoutAttempt(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	claimed := seedClaimed(t, ctx, s, p.ID, 1)
	e := claimed[0]
	if e.Attempts != 1 || !e.FastPathClaim {
		t.Fatalf("claimed attempts=%d fastPath=%v, want 1/true (fast path, no direct rows)", e.Attempts, e.FastPathClaim)
	}

	oc := store.SendOutcome{EmailID: e.ID, RequeueForDirect: true, ExpectedAttempts: e.Attempts}
	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetEmail(ctx, p.ID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" || got.Attempts != 0 || got.LastError != nil {
		t.Fatalf("after requeue status=%s attempts=%d last_error=%v, want queued/0/nil", got.Status, got.Attempts, got.LastError)
	}
	// No terminal/error event from the requeue: the trail is exactly
	// the acceptance queued + the claim's attempted.
	for typ, want := range map[string]int{
		"email.queued":              1,
		"email.attempted":           1,
		"email.failed":              0,
		"email.sent":                0,
		"email.suppression_checked": 0,
	} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = $2`, e.ID, typ).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("events %s=%d after requeue, want %d", typ, n, want)
		}
	}

	// Committing the same requeue again (row no longer sending) is a
	// no-op, not a second decrement or a resurfaced row.
	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetEmail(ctx, p.ID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" || got.Attempts != 0 {
		t.Fatalf("after second requeue commit status=%s attempts=%d, want queued/0", got.Status, got.Attempts)
	}

	// Immediately claimable again (next_attempt_at = now()): the
	// next claim is a fresh attempt 1, not attempt 2.
	reclaimed, err := s.ClaimEmails(ctx, "fake", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimed) != 1 || reclaimed[0].ID != e.ID || reclaimed[0].Attempts != 1 {
		t.Fatalf("reclaim after requeue = %+v, want %s at attempt 1", reclaimed, e.ID)
	}
}

// A stale RequeueForDirect outcome carrying attempt 1 must not reset a
// newer replica's active claim (attempt 2, still status='sending').
func TestCommitSendOutcomesStaleRequeueForDirectDoesNotResetNewerClaim(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	claimed1 := seedClaimed(t, ctx, s, p.ID, 1)
	if claimed1[0].Attempts != 1 {
		t.Fatalf("first claim attempts = %d, want 1", claimed1[0].Attempts)
	}
	// Lease expires while worker 1 stalls; worker 2 reclaims as attempt 2.
	if _, err := pool.Exec(ctx, `UPDATE emails SET updated_at = now() - interval '3 minutes' WHERE id = $1`, claimed1[0].ID); err != nil {
		t.Fatal(err)
	}
	claimed2, err := s.ClaimEmails(ctx, "fake", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed2) != 1 || claimed2[0].ID != claimed1[0].ID || claimed2[0].Attempts != 2 {
		t.Fatalf("reclaim = %+v, want %s at attempt 2", claimed2, claimed1[0].ID)
	}

	stale := store.SendOutcome{
		EmailID:          claimed1[0].ID,
		RequeueForDirect: true,
		ExpectedAttempts: claimed1[0].Attempts,
	}
	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{stale}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetEmail(ctx, p.ID, claimed1[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sending" || got.Attempts != 2 {
		t.Fatalf("stale requeue altered newer claim: status=%s attempts=%d, want sending/2", got.Status, got.Attempts)
	}
}

// Re-committing an outcome whose row already left 'sending' (lost commit
// acknowledgement, lease race) is a no-op, not a duplicate event trail.
func TestCommitSendOutcomesSkipsAlreadyResolvedRow(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	claimed := seedClaimed(t, ctx, s, p.ID, 1)
	oc := sentOutcome(claimed[0])
	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatalf("second commit err=%v, want nil (skip)", err)
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.sent"); got != 1 {
		t.Fatalf("sent events=%d, want 1", got)
	}
	if got := countEvents(t, ctx, pool, p.ID, "email.suppression_checked"); got != 1 {
		t.Fatalf("suppression_checked events=%d, want 1", got)
	}
}

// normalizedWebhookBody replaces the per-row event id and timestamp so a
// batch-path body and a single-event-path body can be compared byte for
// byte apart from those two fields.
func normalizedWebhookBody(t *testing.T, body string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	m["occurred_at"] = "fixed"
	if data, ok := m["data"].(map[string]any); ok {
		data["event_id"] = "fixed"
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func deliveryBodies(t *testing.T, ctx context.Context, pool *pgxpool.Pool, projectID, eventType string) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT request_body FROM webhook_deliveries WHERE project_id = $1 AND event_type = $2 ORDER BY created_at, id`, projectID, eventType)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// The batch outcome path must produce webhook bodies byte-identical (modulo
// event id/timestamp) to the single-event RecordEvent path for the same
// terminal event.
func TestCommitSendOutcomesWebhookBodiesMatchSingleEventPath(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWebhookEndpoint(ctx, p.ID, "https://hooks.example.test/x", "test", []string{"email.*"}, nil, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	claimed := seedClaimed(t, ctx, s, p.ID, 1)
	oc := sentOutcome(claimed[0])
	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatal(err)
	}
	batchBodies := deliveryBodies(t, ctx, pool, p.ID, "email.sent")
	if len(batchBodies) != 1 {
		t.Fatalf("batch deliveries=%d, want 1: %v", len(batchBodies), batchBodies)
	}
	// Same event through the single-event path, same subject and fields as
	// the terminal event the outcome wrote.
	if _, err := s.RecordEvent(ctx, p.ID, "email.sent", "email", claimed[0].ID, map[string]any{
		"detail": oc.Detail, "response": oc.Response, "provider": "fake", "message_id": claimed[0].MessageID,
	}); err != nil {
		t.Fatal(err)
	}
	all := deliveryBodies(t, ctx, pool, p.ID, "email.sent")
	if len(all) != 2 {
		t.Fatalf("deliveries after single-event path=%d, want 2", len(all))
	}
	var singleBody string
	for _, b := range all {
		if b != batchBodies[0] {
			singleBody = b
		}
	}
	if singleBody == "" {
		t.Fatal("single-event delivery body not found")
	}
	if got, want := normalizedWebhookBody(t, batchBodies[0]), normalizedWebhookBody(t, singleBody); got != want {
		t.Fatalf("batch body differs from single-event body:\nbatch:  %s\nsingle: %s", got, want)
	}
	// The pending suppression_checked event also fanned out once per path
	// shape: batch wrote it, single path is not expected to duplicate it.
	if got := len(deliveryBodies(t, ctx, pool, p.ID, "email.suppression_checked")); got != 1 {
		t.Fatalf("suppression_checked deliveries=%d, want 1", got)
	}
}

// A stale outcome (ExpectedAttempts from an older claim generation) writes
// zero state changes, zero events and zero bounce suppressions; the same
// outcome with the current attempts commits.
func TestCommitSendOutcomesStaleClaimFenced(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	claimed := seedClaimed(t, ctx, s, p.ID, 1)
	var attempts int
	if err := pool.QueryRow(ctx, `SELECT attempts FROM emails WHERE id = $1`, claimed[0].ID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	bounceAddr := "bounce-target@example.net"
	oc := sentOutcome(claimed[0])
	oc.ExpectedAttempts = attempts + 5
	oc.Suppressions = []store.OutcomeSuppression{{
		ProjectID: p.ID, Type: "bounce", Address: &bounceAddr, Reason: "hard bounce",
	}}
	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetEmail(ctx, p.ID, claimed[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sending" {
		t.Fatalf("stale outcome changed status to %s, want sending", got.Status)
	}
	if n := countEvents(t, ctx, pool, p.ID, "email.sent"); n != 0 {
		t.Fatalf("stale outcome wrote %d sent events, want 0", n)
	}
	if n := countEvents(t, ctx, pool, p.ID, "email.suppression_checked"); n != 0 {
		t.Fatalf("stale outcome wrote %d pending events, want 0", n)
	}
	var sups int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE project_id = $1 AND address = $2`, p.ID, bounceAddr).Scan(&sups); err != nil {
		t.Fatal(err)
	}
	if sups != 0 {
		t.Fatalf("stale outcome wrote %d bounce suppressions, want 0", sups)
	}
	if strings.Contains(got.Status, "sent") {
		t.Fatal("stale outcome marked email sent")
	}

	// The current claim generation commits cleanly with its suppression.
	oc.ExpectedAttempts = attempts
	if err := s.CommitSendOutcomes(ctx, []store.SendOutcome{oc}); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetEmail(ctx, p.ID, claimed[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("current-generation outcome status=%s, want sent", got.Status)
	}
	if n := countEvents(t, ctx, pool, p.ID, "email.sent"); n != 1 {
		t.Fatalf("sent events=%d after fenced commit, want 1", n)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE project_id = $1 AND address = $2`, p.ID, bounceAddr).Scan(&sups); err != nil {
		t.Fatal(err)
	}
	if sups != 1 {
		t.Fatalf("bounce suppressions=%d after fenced commit, want 1", sups)
	}
}
