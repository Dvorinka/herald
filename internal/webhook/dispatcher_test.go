package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func testProjectID(t *testing.T, pool *pgxpool.Pool, st *store.Store) string {
	t.Helper()
	ctx := context.Background()
	_, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var projectID string
	if err := pool.QueryRow(ctx, `SELECT id FROM projects WHERE slug = 'acme'`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	return projectID
}

func sealSecret(t *testing.T, key secret.Key, plaintext string) []byte {
	t.Helper()
	sealed, err := secret.Seal(key, []byte(plaintext))
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func newTestDispatcher(t *testing.T, st *store.Store, key secret.Key, allowlist string) *Dispatcher {
	t.Helper()
	guard, err := netguard.New(allowlist)
	if err != nil {
		t.Fatal(err)
	}
	return NewDispatcher(st, slog.New(slog.NewTextHandler(io.Discard, nil)), key, guard)
}

func expectedSignature(t *testing.T, whsec, id, timestamp string, body []byte) string {
	t.Helper()
	encoded, ok := strings.CutPrefix(whsec, "whsec_")
	key, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil {
		t.Fatalf("test secret does not decode: %v", err)
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(fmt.Sprintf("%s.%s.", id, timestamp)))
	_, _ = mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func queueEndpointEvent(t *testing.T, st *store.Store, projectID, url string, sealed []byte) store.WebhookEndpoint {
	t.Helper()
	ctx := context.Background()
	ep, err := st.CreateWebhookEndpoint(ctx, projectID, url, "test", []string{"email.*"}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordEvent(ctx, projectID, "email.sent", "email", "em_test", map[string]any{"detail": "sent"}); err != nil {
		t.Fatal(err)
	}
	return ep
}

func TestDispatcherPostsStandardWebhooksSignature(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	type captured struct {
		id, timestamp, sig string
		body               []byte
	}
	got := make(chan captured, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- captured{id: r.Header.Get("webhook-id"), timestamp: r.Header.Get("webhook-timestamp"), sig: r.Header.Get("webhook-signature"), body: body}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	key := secret.Key{}
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep := queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, sec))
	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	c := <-got
	if c.id == "" || c.timestamp == "" || c.sig == "" {
		t.Fatalf("missing Standard Webhooks headers: %+v", c)
	}
	mac := hmac.New(sha256.New, []byte("01234567890123456789012345678901"))
	_, _ = mac.Write([]byte(fmt.Sprintf("%s.%s.", c.id, c.timestamp)))
	_, _ = mac.Write(c.body)
	want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if c.sig != want {
		t.Fatalf("signature %q, want %q", c.sig, want)
	}
	deliveries, _, err := st.ListWebhookDeliveries(ctx, projectID, ep.ID, "", 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("delivers len=%d err=%v", len(deliveries), err)
	}
	if deliveries[0].Status != "delivered" || len(deliveries[0].Attempts) != 1 || deliveries[0].Attempts[0].StatusCode == nil || *deliveries[0].Attempts[0].StatusCode != 204 {
		t.Fatalf("delivery after post: %+v", deliveries[0])
	}
}

func TestDispatcherDualSignsDuringRotationGraceOnly(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	type captured struct {
		id, timestamp, sig string
		body               []byte
	}
	got := make(chan captured, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- captured{id: r.Header.Get("webhook-id"), timestamp: r.Header.Get("webhook-timestamp"), sig: r.Header.Get("webhook-signature"), body: body}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	key := secret.Key{}
	oldSec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep := queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, oldSec))
	newSec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("abcdefghijklmnopqrstuvwxyzabcdef"))
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, newSec), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("first ProcessOnce processed=%v err=%v", processed, err)
	}
	first := <-got
	wantNew := expectedSignature(t, newSec, first.id, first.timestamp, first.body)
	wantOld := expectedSignature(t, oldSec, first.id, first.timestamp, first.body)
	if first.sig != wantNew+" "+wantOld {
		t.Fatalf("rotation signatures %q, want current then previous %q %q", first.sig, wantNew, wantOld)
	}

	if _, err := pool.Exec(ctx, `UPDATE webhook_endpoint_previous_secrets SET expires_at = $1 WHERE endpoint_id = $2`, time.Now().UTC().Add(-time.Minute), ep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordEvent(ctx, projectID, "email.sent", "email", "em_after_grace", map[string]any{"detail": "sent"}); err != nil {
		t.Fatal(err)
	}
	processed, err = d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("second ProcessOnce processed=%v err=%v", processed, err)
	}
	second := <-got
	wantOnlyNew := expectedSignature(t, newSec, second.id, second.timestamp, second.body)
	if second.sig != wantOnlyNew {
		t.Fatalf("post-grace signature %q, want only current %q", second.sig, wantOnlyNew)
	}
}

func TestDispatcherSignsEveryUnexpiredRotatedSecret(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	type captured struct {
		id, timestamp, sig string
		body               []byte
	}
	got := make(chan captured, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- captured{id: r.Header.Get("webhook-id"), timestamp: r.Header.Get("webhook-timestamp"), sig: r.Header.Get("webhook-signature"), body: body}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	key := secret.Key{}
	firstSec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep := queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, firstSec))
	secondSec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("abcdefghijklmnopqrstuvwxyzabcdef"))
	thirdSec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"))
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, secondSec), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, thirdSec), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	c := <-got
	parts := strings.Split(c.sig, " ")
	if len(parts) != 3 {
		t.Fatalf("overlapping rotation signature count %d, want current plus two predecessors", len(parts))
	}
	wantCurrent := expectedSignature(t, thirdSec, c.id, c.timestamp, c.body)
	wantFirst := expectedSignature(t, firstSec, c.id, c.timestamp, c.body)
	wantSecond := expectedSignature(t, secondSec, c.id, c.timestamp, c.body)
	if parts[0] != wantCurrent || parts[1] != wantFirst || parts[2] != wantSecond {
		t.Fatalf("overlapping rotation signatures %q", c.sig)
	}
}

func TestDispatcherSkipsUndecryptablePredecessor(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	type captured struct {
		id, timestamp, sig string
		body               []byte
	}
	got := make(chan captured, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- captured{id: r.Header.Get("webhook-id"), timestamp: r.Header.Get("webhook-timestamp"), sig: r.Header.Get("webhook-signature"), body: body}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	key := secret.Key{}
	firstSec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep := queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, firstSec))
	secondSec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("abcdefghijklmnopqrstuvwxyzabcdef"))
	thirdSec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef"))
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, secondSec), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, thirdSec), time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE webhook_endpoint_previous_secrets SET secret_encrypted = 'corrupt'
		WHERE id = (SELECT min(id) FROM webhook_endpoint_previous_secrets WHERE endpoint_id = $1)`, ep.ID); err != nil {
		t.Fatal(err)
	}

	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	c := <-got
	parts := strings.Split(c.sig, " ")
	if len(parts) != 2 {
		t.Fatalf("signature count with one corrupt predecessor = %d, want current plus the valid predecessor", len(parts))
	}
	if parts[0] != expectedSignature(t, thirdSec, c.id, c.timestamp, c.body) || parts[1] != expectedSignature(t, secondSec, c.id, c.timestamp, c.body) {
		t.Fatalf("signatures with corrupt predecessor %q", c.sig)
	}
}

func TestDispatcherUsesUpdatedURLForAlreadyQueuedDelivery(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	var originalHits atomic.Int32
	original := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originalHits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer original.Close()
	updatedHits := make(chan struct{}, 1)
	updated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		updatedHits <- struct{}{}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer updated.Close()

	key := secret.Key{}
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep := queueEndpointEvent(t, st, projectID, original.URL, sealSecret(t, key, sec))
	if _, err := st.UpdateWebhookEndpoint(ctx, projectID, ep.ID, &updated.URL, nil, []string{"webhook.test"}); err != nil {
		t.Fatal(err)
	}

	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	select {
	case <-updatedHits:
	case <-time.After(time.Second):
		t.Fatal("updated endpoint did not receive the already queued delivery")
	}
	if got := originalHits.Load(); got != 0 {
		t.Fatalf("original endpoint received %d requests after the URL update", got)
	}
}

func TestDispatcherBlocksPrivateDestination(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	key := secret.Key{}
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep := queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, sec))
	d := newTestDispatcher(t, st, key, "")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	if hits.Load() != 0 {
		t.Fatalf("private destination received %d requests", hits.Load())
	}
	deliveries, _, err := st.ListWebhookDeliveries(ctx, projectID, ep.ID, "", 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("deliveries len=%d err=%v", len(deliveries), err)
	}
	attempts := deliveries[0].Attempts
	if deliveries[0].Status != "retrying" || len(attempts) != 1 || attempts[0].Error == nil || !strings.Contains(*attempts[0].Error, "private, local or non-public") {
		t.Fatalf("blocked delivery: %+v", deliveries[0])
	}
}

func TestHmacKeyRejectsMalformedSecret(t *testing.T) {
	for _, sec := range []string{"whsec_%%%", base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901")), "whsec_" + base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := hmacKey(sec); err == nil {
			t.Errorf("%q accepted", sec)
		}
	}
}
