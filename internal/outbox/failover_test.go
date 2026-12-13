package outbox

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// failoverSetup builds a project whose example.com domain chains primary
// (the first sink's provider row) into secondary (the second sink's row).
func failoverSetup(t *testing.T, primary, secondary smtpSink) (*pgxpool.Pool, *store.Store, *Worker, string, store.Provider, store.Provider) {
	t.Helper()
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	_, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	key := secret.Key{}
	plain, err := store.ProviderCredentials{Username: "relayuser", Password: "relaypass"}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealedCreds, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	security := "none"
	makeRow := func(name string, sink smtpSink) store.Provider {
		t.Helper()
		row, err := st.CreateProvider(ctx, store.Provider{
			ProjectID: projectID, Name: name, Type: "smtp",
			Host: &sink.host, Port: &sink.port, Security: &security, CredentialsEncrypted: sealedCreds,
		})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	primaryRow := makeRow("primary relay", primary)
	secondaryRow := makeRow("secondary relay", secondary)
	smtpType := "smtp"
	sealedDKIM, publicKey := sealedTestDKIM(t, key)
	dom, err := st.CreateDomain(ctx, projectID, "example.com", &smtpType, &primaryRow.ID, nil, sealedDKIM, &publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetDomainProviderChain(ctx, projectID, dom.ID, []string{primaryRow.ID, secondaryRow.ID}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "")
	return pool, st, w, projectID, primaryRow, secondaryRow
}

func queueFailoverEmail(t *testing.T, st *store.Store, projectID, subject string) string {
	t.Helper()
	text := "failover body"
	e, _, err := st.CreateEmail(context.Background(), store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: subject, Text: &text, To: []string{"to@example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e.ID
}

func processOne(t *testing.T, w *Worker) {
	t.Helper()
	processed, err := w.ProcessOnce(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
}

func drainSinkMail(sink smtpSink) int {
	n := len(sink.mail)
	for range n {
		<-sink.mail
	}
	return n
}

func TestFailoverTransientPrimaryDeliversViaSecondary(t *testing.T) {
	primary := startSMTPSinkWithDataResponse(t, "451 4.3.0 temporary failure")
	secondary := startSMTPSink(t)
	pool, st, w, projectID, primaryRow, _ := failoverSetup(t, primary, secondary)

	emailID := queueFailoverEmail(t, st, projectID, "Via secondary")
	processOne(t, w)

	got, err := st.GetEmail(context.Background(), projectID, emailID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("status=%s last_error=%v, want sent via secondary", got.Status, got.LastError)
	}
	select {
	case raw := <-secondary.raw:
		if !strings.Contains(raw, "Subject: Via secondary") {
			t.Fatalf("secondary received unexpected message:\n%s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("secondary sink received no message")
	}
	if len(primary.raw) != 0 {
		t.Fatal("primary sink delivered a message it should have rejected")
	}
	var failoverProviderID, outcome string
	if err := pool.QueryRow(context.Background(), `SELECT data->>'provider_id', data->>'outcome' FROM events WHERE subject_id = $1 AND type = 'email.failover'`, emailID).Scan(&failoverProviderID, &outcome); err != nil {
		t.Fatal(err)
	}
	if failoverProviderID != primaryRow.ID || outcome != "transient_failure" {
		t.Fatalf("failover event provider_id=%q outcome=%q, want primary/transient_failure", failoverProviderID, outcome)
	}
	var suppressionChecks, sentProviderIDNull int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.suppression_checked'`, emailID).Scan(&suppressionChecks); err != nil {
		t.Fatal(err)
	}
	if suppressionChecks != 2 {
		t.Fatalf("suppression_checked events=%d, want 2 (one per handoff)", suppressionChecks)
	}
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.sent' AND data->>'provider' = 'smtp'`, emailID).Scan(&sentProviderIDNull); err != nil {
		t.Fatal(err)
	}
	if sentProviderIDNull != 1 {
		t.Fatalf("sent events=%d, want 1", sentProviderIDNull)
	}
}

func TestFailoverPermanentRecipientDoesNotFailover(t *testing.T) {
	primary := startSMTPSinkWithRecipientReject(t, "bad@example.com")
	secondary := startSMTPSink(t)
	pool, st, w, projectID, _, _ := failoverSetup(t, primary, secondary)

	text := "no failover"
	e, _, err := st.CreateEmail(context.Background(), store.CreateEmailInput{
		ProjectID: projectID, Sender: "sender@example.com", Subject: "Recipient invalid", Text: &text, To: []string{"bad@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	processOne(t, w)

	got, err := st.GetEmail(context.Background(), projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" {
		t.Fatalf("status=%s, want failed (hard rejection never fails over)", got.Status)
	}
	if len(secondary.raw) != 0 || len(secondary.mail) != 0 {
		t.Fatal("secondary was tried for a permanent recipient rejection")
	}
	var failovers int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.failover'`, e.ID).Scan(&failovers); err != nil {
		t.Fatal(err)
	}
	if failovers != 0 {
		t.Fatalf("failover events=%d, want 0", failovers)
	}
	var suppressions int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM suppressions WHERE project_id = $1 AND type='bounce' AND lower(address)='bad@example.com'`, projectID).Scan(&suppressions); err != nil {
		t.Fatal(err)
	}
	if suppressions != 1 {
		t.Fatalf("bounce suppressions=%d, want 1", suppressions)
	}
}

func TestFailoverChainExhaustedSchedulesNormalRetry(t *testing.T) {
	primary := startSMTPSinkWithDataResponse(t, "451 4.3.0 temporary failure")
	secondary := startSMTPSinkWithDataResponse(t, "451 4.3.0 temporary failure")
	pool, st, w, projectID, _, _ := failoverSetup(t, primary, secondary)

	emailID := queueFailoverEmail(t, st, projectID, "Exhausted")
	processOne(t, w)

	got, err := st.GetEmail(context.Background(), projectID, emailID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" {
		t.Fatalf("status=%s, want queued with a retry scheduled", got.Status)
	}
	if got.Attempts != 1 {
		t.Fatalf("attempts=%d, want 1 (one claim, whole chain pass)", got.Attempts)
	}
	var delay float64
	if err := pool.QueryRow(context.Background(), `SELECT extract(epoch from next_attempt_at - updated_at) FROM emails WHERE id = $1`, emailID).Scan(&delay); err != nil {
		t.Fatal(err)
	}
	if delay < 25 || delay > 35 {
		t.Fatalf("retry delay %.3fs, want ~30s (first normal retry slot)", delay)
	}
	if got.LastError == nil || !strings.Contains(*got.LastError, "451") {
		t.Fatalf("last_error=%v, want the last candidate's 451", got.LastError)
	}
	var failovers int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'email.failover'`, emailID).Scan(&failovers); err != nil {
		t.Fatal(err)
	}
	if failovers != 1 {
		t.Fatalf("failover events=%d, want 1 (primary tried, fell through to secondary)", failovers)
	}
}

func TestFailoverCooldownSkipsDegradedPrimary(t *testing.T) {
	primary := startSMTPSinkWithDataResponse(t, "451 4.3.0 temporary failure")
	secondary := startSMTPSink(t)
	pool, st, w, projectID, primaryRow, _ := failoverSetup(t, primary, secondary)
	ctx := context.Background()

	// Three consecutive transient failures degrade the primary; each of
	// these emails still delivers via the secondary.
	for i := 0; i < 3; i++ {
		queueFailoverEmail(t, st, projectID, "Degrading")
		processOne(t, w)
		for range len(secondary.raw) {
			<-secondary.raw
		}
	}
	// The degradation is mirrored onto the provider row for the API's
	// health read (the in-memory tracker cannot be seen cross-process).
	var streak int
	var cooldownUntil, lastFailure *time.Time
	if err := pool.QueryRow(ctx, `SELECT consecutive_failures, cooldown_until, last_failure_at FROM providers WHERE id = $1`, primaryRow.ID).Scan(&streak, &cooldownUntil, &lastFailure); err != nil {
		t.Fatal(err)
	}
	if streak != 3 || cooldownUntil == nil || !cooldownUntil.After(time.Now()) || lastFailure == nil {
		t.Fatalf("provider health mirror streak=%d cooldown=%v last_failure=%v, want 3/future/set", streak, cooldownUntil, lastFailure)
	}
	if n := drainSinkMail(primary); n != 3 {
		t.Fatalf("primary MAIL attempts=%d, want 3", n)
	}

	// The fourth email must skip the cooling-down primary entirely.
	emailID := queueFailoverEmail(t, st, projectID, "Skipped primary")
	processOne(t, w)
	got, err := st.GetEmail(ctx, projectID, emailID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" {
		t.Fatalf("status=%s, want sent via secondary", got.Status)
	}
	if n := len(primary.mail); n != 0 {
		t.Fatalf("degraded primary got %d new MAIL attempts, want 0 (skipped)", n)
	}
	var outcome string
	if err := pool.QueryRow(ctx, `SELECT data->>'outcome' FROM events WHERE subject_id = $1 AND type = 'email.failover'`, emailID).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != "skipped_cooldown" {
		t.Fatalf("failover outcome=%q, want skipped_cooldown", outcome)
	}
	select {
	case raw := <-secondary.raw:
		if !strings.Contains(raw, "Subject: Skipped primary") {
			t.Fatalf("unexpected secondary message:\n%s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("secondary received no message for the skipped-primary email")
	}
}
