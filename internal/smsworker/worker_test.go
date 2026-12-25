package smsworker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func smsProject(t *testing.T, st *store.Store) string {
	t.Helper()
	proj, _, _, err := st.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	return proj.ID
}

func createTwilioSender(t *testing.T, ctx context.Context, st *store.Store, projectID, baseURL string) store.SMSSender {
	t.Helper()
	plain, _ := store.SMSCredentials{AccountSID: "ACtest", AuthToken: "tok"}.Marshal()
	sealed, err := secret.Seal(secret.Key{}, plain)
	if err != nil {
		t.Fatal(err)
	}
	from := "+15550001111"
	cfg, _ := json.Marshal(map[string]any{"base_url": baseURL})
	snd, err := st.CreateSMSSender(ctx, store.SMSSender{
		ProjectID: projectID, Kind: "twilio", Name: "twilio", Enabled: true,
		FromNumber: &from, CredentialsEncrypted: sealed, ConfigJSON: cfg,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	return snd
}

func TestSMSSWorkerDeliversViaTwilio(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := smsProject(t, st)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"sid":"SM999","status":"queued"}`))
	}))
	defer srv.Close()
	snd := createTwilioSender(t, ctx, st, projectID, srv.URL)
	m, _, err := st.CreateSMSMessage(ctx, store.CreateSMSInput{
		ProjectID: projectID, SenderID: &snd.ID, ToNumber: "+14155550132", Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := New(st, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()))
	processed, err := w.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce = %v, %v", processed, err)
	}
	got, err := st.GetSMSMessage(ctx, projectID, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.ProviderMessageID == nil || *got.ProviderMessageID != "SM999" || got.Attempts != 1 || got.SentAt == nil {
		t.Fatalf("message = %+v provider=%v", got, got.ProviderMessageID)
	}
	if calls != 1 {
		t.Fatalf("provider calls=%d want 1", calls)
	}
	var sentEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'sms.sent'`, m.ID).Scan(&sentEvents); err != nil {
		t.Fatal(err)
	}
	if sentEvents != 1 {
		t.Fatalf("sms.sent events=%d want 1", sentEvents)
	}
}

func TestSMSWorkerPermanentRecipientSuppresses(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := smsProject(t, st)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"code":21211,"message":"Invalid 'To'"}`))
	}))
	defer srv.Close()
	snd := createTwilioSender(t, ctx, st, projectID, srv.URL)
	m, _, err := st.CreateSMSMessage(ctx, store.CreateSMSInput{
		ProjectID: projectID, SenderID: &snd.ID, ToNumber: "+14155550132", Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := New(st, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetSMSMessage(ctx, projectID, m.ID)
	if got.Status != "failed" {
		t.Fatalf("status=%s want failed", got.Status)
	}
	var supType string
	if err := pool.QueryRow(ctx, `SELECT type FROM suppressions WHERE project_id = $1 AND address = '+14155550132'`, projectID).Scan(&supType); err != nil {
		t.Fatalf("suppression row: %v", err)
	}
	if supType != "sms" {
		t.Fatalf("suppression type=%s want sms", supType)
	}
}

func TestSMSWorkerRechecksSuppressionBeforeHandoff(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := smsProject(t, st)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer srv.Close()
	snd := createTwilioSender(t, ctx, st, projectID, srv.URL)
	addr := "+14155550132"
	if _, err := st.CreateSuppression(ctx, projectID, "sms", &addr, nil, "operator block", nil); err != nil {
		t.Fatal(err)
	}
	m, _, err := st.CreateSMSMessage(ctx, store.CreateSMSInput{
		ProjectID: projectID, SenderID: &snd.ID, ToNumber: addr, Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := New(st, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetSMSMessage(ctx, projectID, m.ID)
	if got.Status != "suppressed" {
		t.Fatalf("status=%s want suppressed", got.Status)
	}
	if calls != 0 {
		t.Fatalf("provider calls=%d want 0 (suppression precedes handoff)", calls)
	}
}

func TestSMSWorkerDailyCapDefersOverCap(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := smsProject(t, st)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"sid":"SM999","status":"queued"}`))
	}))
	defer srv.Close()
	snd := createTwilioSender(t, ctx, st, projectID, srv.URL)
	m1, _, err := st.CreateSMSMessage(ctx, store.CreateSMSInput{ProjectID: projectID, SenderID: &snd.ID, ToNumber: "+14155550132", Body: "one"})
	if err != nil {
		t.Fatal(err)
	}
	m2, _, err := st.CreateSMSMessage(ctx, store.CreateSMSInput{ProjectID: projectID, SenderID: &snd.ID, ToNumber: "+14155550133", Body: "two"})
	if err != nil {
		t.Fatal(err)
	}
	w := New(st, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()), WithDailyCap(1))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("provider calls=%d want 1 (daily cap)", calls)
	}
	g1, _ := st.GetSMSMessage(ctx, projectID, m1.ID)
	g2, _ := st.GetSMSMessage(ctx, projectID, m2.ID)
	if g1.Status != "sent" || g2.Status != "queued" {
		t.Fatalf("statuses = %s/%s, want sent/queued (first within cap, second deferred)", g1.Status, g2.Status)
	}
	if g2.NextAttemptAt.Before(time.Now().Add(time.Hour)) {
		t.Fatalf("deferred message next_attempt_at = %v, want next UTC day", g2.NextAttemptAt)
	}
}

func TestSMSWorkerReclaimsExpiredProviderClaim(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := smsProject(t, st)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"sid":"SM1"}`))
	}))
	defer srv.Close()
	snd := createTwilioSender(t, ctx, st, projectID, srv.URL)
	m, _, err := st.CreateSMSMessage(ctx, store.CreateSMSInput{
		ProjectID: projectID, SenderID: &snd.ID, ToNumber: "+14155550132", Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a worker that claimed and died: sending with an old lease.
	if _, err := pool.Exec(ctx, `UPDATE sms_messages SET status='sending', claimed_at = now() - interval '10 minutes' WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	w := New(st, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetSMSMessage(ctx, projectID, m.ID)
	if got.Status != "sent" {
		t.Fatalf("status=%s want sent after reclaim+redeliver", got.Status)
	}
	_ = time.Now
}

// TestSMSWorkerDeliversBatchConcurrently: a 250ms provider must not
// serialize a claimed batch - with 4 queued messages the provider
// should see overlapping calls and all four end sent. The elapsed
// bound (700ms vs 1000ms serial) leaves ~450ms of scheduling jitter
// headroom: tighter bounds flake on loaded CI runners.
func TestSMSWorkerDeliversBatchConcurrently(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := smsProject(t, st)
	var inflight, maxSeen atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inflight.Add(1)
		for {
			m := maxSeen.Load()
			if n <= m || maxSeen.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
		inflight.Add(-1)
		_, _ = w.Write([]byte(`{"sid":"SM1"}`))
	}))
	defer srv.Close()
	snd := createTwilioSender(t, ctx, st, projectID, srv.URL)
	var ids []string
	for i := 0; i < 4; i++ {
		m, _, err := st.CreateSMSMessage(ctx, store.CreateSMSInput{
			ProjectID: projectID, SenderID: &snd.ID, ToNumber: "+14155550132", Body: "hello",
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	w := New(st, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithHTTPClient(srv.Client()))
	start := time.Now()
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 700*time.Millisecond {
		t.Fatalf("batch took %v; deliveries appear serialized (4x250ms)", elapsed)
	}
	if maxSeen.Load() < 3 {
		t.Fatalf("max concurrent provider calls=%d want >=3 of 4", maxSeen.Load())
	}
	for _, id := range ids {
		got, _ := st.GetSMSMessage(ctx, projectID, id)
		if got.Status != "sent" {
			t.Fatalf("message %s status=%s want sent", id, got.Status)
		}
	}
}

// TestSMSWorkerDefaultClientBlocksLoopbackProvider: without an
// explicit test override the worker's netguard client must refuse a
// loopback provider base_url before any HTTP call lands.
func TestSMSWorkerDefaultClientBlocksLoopbackProvider(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := smsProject(t, st)
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"sid":"SM999","status":"queued"}`))
	}))
	defer srv.Close()
	snd := createTwilioSender(t, ctx, st, projectID, srv.URL)
	m, _, err := st.CreateSMSMessage(ctx, store.CreateSMSInput{
		ProjectID: projectID, SenderID: &snd.ID, ToNumber: "+14155550132", Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := New(st, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("provider calls=%d, want 0 (guarded default must block loopback)", calls)
	}
	got, _ := st.GetSMSMessage(ctx, projectID, m.ID)
	if got.Status == "sent" {
		t.Fatalf("message sent through guarded client to loopback provider: %+v", got)
	}
}
