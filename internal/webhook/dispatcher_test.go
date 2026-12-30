package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/inbound"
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
	ep, err := st.CreateWebhookEndpoint(ctx, projectID, url, "test", []string{"email.*"}, nil, sealed)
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
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, newSec), time.Now().UTC().Add(time.Hour), store.EventActor{}); err != nil {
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
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, secondSec), time.Now().UTC().Add(time.Hour), store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, thirdSec), time.Now().UTC().Add(time.Hour), store.EventActor{}); err != nil {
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
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, secondSec), time.Now().UTC().Add(time.Hour), store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, sealSecret(t, key, thirdSec), time.Now().UTC().Add(time.Hour), store.EventActor{}); err != nil {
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
	if _, err := st.UpdateWebhookEndpoint(ctx, projectID, ep.ID, &updated.URL, nil, []string{"webhook.test"}, nil, store.EventActor{}); err != nil {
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

func inboundMIME(attachmentB64 string) string {
	return "From: Sender <sender@example.com>\r\n" +
		"To: rcpt@example.com\r\n" +
		"Cc: cc@example.com\r\n" +
		"Subject: Invoice 42\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"BOUND\"\r\n" +
		"\r\n" +
		"--BOUND\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"Hello body.\r\n" +
		"--BOUND\r\n" +
		"Content-Type: text/plain; name=\"note.txt\"\r\n" +
		"Content-Disposition: attachment; filename=\"note.txt\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"\r\n" +
		attachmentB64 + "\r\n" +
		"--BOUND--\r\n"
}

// deliverInbound stores one inbound message for an endpoint subscribed to
// inbound.received, runs one dispatcher pass, and returns the posted body.
func deliverInbound(t *testing.T, include []string, raw string) ([]byte, store.WebhookEndpoint, *store.Store, string, string) {
	t.Helper()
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
	t.Cleanup(server.Close)

	key := secret.Key{}
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep, err := st.CreateWebhookEndpoint(ctx, projectID, server.URL, "test", []string{"inbound.received"}, include, sealSecret(t, key, sec))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := inbound.Accept(ctx, st, projectID, "push", []string{"rcpt@example.com"}, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	select {
	case c := <-got:
		return c.body, ep, st, sec, c.id + "|" + c.timestamp + "|" + c.sig
	case <-time.After(2 * time.Second):
		t.Fatal("endpoint received no delivery")
		return nil, ep, st, sec, ""
	}
}

func payloadData(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var payload struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("posted body is not JSON: %v (%s)", err, body)
	}
	if payload.Type != "inbound.received" {
		t.Fatalf("posted type %q, want inbound.received", payload.Type)
	}
	return payload.Data
}

func TestDispatcherEnrichesInboundPayload(t *testing.T) {
	raw := inboundMIME(base64.StdEncoding.EncodeToString([]byte("hello attachment")))

	t.Run("raw only", func(t *testing.T) {
		body, ep, st, sec, sigHead := deliverInbound(t, []string{"raw"}, raw)
		data := payloadData(t, body)
		if data["raw"] != raw {
			t.Fatalf("data.raw = %v, want the stored raw MIME", data["raw"])
		}
		if _, ok := data["parsed"]; ok {
			t.Fatalf("data.parsed present for a raw-only include: %v", data["parsed"])
		}
		if _, ok := data["attachments"]; ok {
			t.Fatalf("data.attachments present for a raw-only include: %v", data["attachments"])
		}
		// The signature covers the enriched body that was posted.
		parts := strings.Split(sigHead, "|")
		if len(parts) == 3 && parts[2] != expectedSignature(t, sec, parts[0], parts[1], body) {
			t.Fatalf("enriched body signature mismatch")
		}
		// The enriched body is persisted as the delivery's request body.
		ds, _, err := st.ListWebhookDeliveries(context.Background(), ep.ProjectID, ep.ID, "", 10)
		if err != nil || len(ds) != 1 {
			t.Fatalf("deliveries len=%d err=%v", len(ds), err)
		}
		if ds[0].RequestBody != string(body) {
			t.Fatalf("persisted request_body differs from the posted enriched body")
		}
	})

	t.Run("parsed only", func(t *testing.T) {
		body, _, _, _, _ := deliverInbound(t, []string{"parsed"}, raw)
		data := payloadData(t, body)
		parsed, ok := data["parsed"].(map[string]any)
		if !ok {
			t.Fatalf("data.parsed = %v, want an object", data["parsed"])
		}
		if parsed["subject"] != "Invoice 42" || parsed["from"] != "Sender <sender@example.com>" {
			t.Fatalf("parsed headers %+v", parsed)
		}
		if fmt.Sprint(parsed["to"]) != "[rcpt@example.com]" || fmt.Sprint(parsed["cc"]) != "[cc@example.com]" {
			t.Fatalf("parsed recipients %+v", parsed)
		}
		if !strings.Contains(fmt.Sprint(parsed["text"]), "Hello body.") {
			t.Fatalf("parsed.text %q, want the plain body", parsed["text"])
		}
		if parsed["html"] != "" {
			t.Fatalf("parsed.html %q, want empty (no html part)", parsed["html"])
		}
		if _, ok := data["raw"]; ok {
			t.Fatalf("data.raw present for a parsed-only include")
		}
	})

	t.Run("attachments only", func(t *testing.T) {
		body, _, _, _, _ := deliverInbound(t, []string{"attachments"}, raw)
		data := payloadData(t, body)
		atts, ok := data["attachments"].([]any)
		if !ok || len(atts) != 1 {
			t.Fatalf("data.attachments = %v, want one entry", data["attachments"])
		}
		entry, ok := atts[0].(map[string]any)
		if !ok {
			t.Fatalf("attachment entry %v, want an object", atts[0])
		}
		if entry["path"] != "2" || entry["content_type"] != "text/plain" || entry["filename"] != "note.txt" {
			t.Fatalf("attachment entry %+v", entry)
		}
		decoded, err := base64.StdEncoding.DecodeString(fmt.Sprint(entry["data_base64"]))
		if err != nil || string(decoded) != "hello attachment" || entry["size_bytes"] != float64(len("hello attachment")) {
			t.Fatalf("attachment data %q err=%v size=%v", decoded, err, entry["size_bytes"])
		}
	})

	t.Run("no include keeps the legacy payload", func(t *testing.T) {
		body, _, _, _, _ := deliverInbound(t, nil, raw)
		data := payloadData(t, body)
		for _, key := range []string{"raw", "parsed", "attachments"} {
			if _, ok := data[key]; ok {
				t.Fatalf("legacy payload gained data.%s: %v", key, data[key])
			}
		}
		if _, ok := data["fields"]; !ok {
			t.Fatalf("legacy payload lost data.fields: %v", data)
		}
	})

	t.Run("oversized attachment is listed truncated without data", func(t *testing.T) {
		big := inboundMIME(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", (2<<20)+1))))
		body, _, _, _, _ := deliverInbound(t, []string{"attachments"}, big)
		data := payloadData(t, body)
		atts, ok := data["attachments"].([]any)
		if !ok || len(atts) != 1 {
			t.Fatalf("data.attachments = %v, want one entry", data["attachments"])
		}
		entry := atts[0].(map[string]any)
		if entry["truncated"] != true {
			t.Fatalf("oversized attachment not marked truncated: %+v", entry)
		}
		if _, ok := entry["data_base64"]; ok {
			t.Fatalf("oversized attachment carried inline data")
		}
		if entry["filename"] != "note.txt" {
			t.Fatalf("attachment entry %+v", entry)
		}
	})

	t.Run("non-utf8 raw sets raw_lossy and lossless raw_base64", func(t *testing.T) {
		nonUTF8 := "From: Sender <sender@example.com>\r\n" +
			"To: rcpt@example.com\r\n" +
			"Subject: ISO-8859-2\r\n" +
			"Content-Type: text/plain; charset=iso-8859-2\r\n" +
			"\r\n" +
			"Faktura \xe8\xf8\xbe\r\n"
		body, _, _, _, _ := deliverInbound(t, []string{"raw"}, nonUTF8)
		data := payloadData(t, body)
		if data["raw_lossy"] != true {
			t.Fatalf("raw_lossy = %v, want true", data["raw_lossy"])
		}
		b64, ok := data["raw_base64"].(string)
		if !ok || b64 == "" {
			t.Fatalf("raw_base64 missing: %+v", data)
		}
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			t.Fatalf("decode raw_base64: %v", err)
		}
		if string(decoded) != nonUTF8 {
			t.Fatalf("decoded raw_base64 = %x, want %x", decoded, []byte(nonUTF8))
		}
		if _, exists := data["raw_truncated"]; exists {
			t.Fatalf("unexpected raw_truncated: %v", data["raw_truncated"])
		}
	})

	t.Run("oversized raw omits data.raw and sets truncation metadata", func(t *testing.T) {
		bigRaw := "From: Sender <sender@example.com>\r\n" +
			"To: rcpt@example.com\r\n" +
			"Subject: Big\r\n" +
			"\r\n" +
			strings.Repeat("x", (2<<20)+100) + "\r\n"
		body, _, _, _, _ := deliverInbound(t, []string{"raw"}, bigRaw)
		data := payloadData(t, body)
		if _, exists := data["raw"]; exists {
			t.Fatalf("oversized raw unexpectedly included inline")
		}
		if data["raw_truncated"] != true {
			t.Fatalf("raw_truncated = %v, want true", data["raw_truncated"])
		}
		if data["raw_size_bytes"] != float64(len(bigRaw)) {
			t.Fatalf("raw_size_bytes = %v, want %d", data["raw_size_bytes"], len(bigRaw))
		}
	})

	t.Run("binary attachment decodes byte-identical", func(t *testing.T) {
		binPayload := []byte{0x25, 0x50, 0x44, 0x46, 0x00, 0xff, 0x80, 0x01, 0xfe, 0x0a, 0x0d}
		binMIME := "From: Sender <sender@example.com>\r\n" +
			"To: rcpt@example.com\r\n" +
			"Subject: Binary\r\n" +
			"MIME-Version: 1.0\r\n" +
			"Content-Type: multipart/mixed; boundary=\"BIN\"\r\n" +
			"\r\n" +
			"--BIN\r\n" +
			"Content-Type: application/pdf; name=\"inv.pdf\"\r\n" +
			"Content-Disposition: attachment; filename=\"inv.pdf\"\r\n" +
			"Content-Transfer-Encoding: base64\r\n" +
			"\r\n" +
			base64.StdEncoding.EncodeToString(binPayload) + "\r\n" +
			"--BIN--\r\n"
		body, _, _, _, _ := deliverInbound(t, []string{"attachments"}, binMIME)
		data := payloadData(t, body)
		atts, ok := data["attachments"].([]any)
		if !ok || len(atts) != 1 {
			t.Fatalf("attachments = %v, want 1", data["attachments"])
		}
		entry := atts[0].(map[string]any)
		decoded, err := base64.StdEncoding.DecodeString(fmt.Sprint(entry["data_base64"]))
		if err != nil || string(decoded) != string(binPayload) {
			t.Fatalf("binary attachment mismatch: got=%x want=%x err=%v", decoded, binPayload, err)
		}
	})
}

// TestDispatcherRunDeliversConcurrently: with WithConcurrency(8) a slow
// sink (150ms per hit) sees several deliveries in flight at once and a
// batch of 8 drains far faster than the sequential 8x150ms floor. This
// pins the §7.4 webhook-tail fix: one slow endpoint must not serialise
// every other delivery behind it.
func TestDispatcherRunDeliversConcurrently(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	key := secret.Key{}
	const n = 8
	var inFlight, maxInFlight, hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			m := maxInFlight.Load()
			if cur <= m || maxInFlight.CompareAndSwap(m, cur) {
				break
			}
		}
		time.Sleep(250 * time.Millisecond)
		inFlight.Add(-1)
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	// queueEndpointEvent records one event per call; each fans out one delivery.
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	for range n {
		queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, sec))
	}
	d := NewDispatcher(st, slog.New(slog.NewTextHandler(io.Discard, nil)), key, guard, WithConcurrency(n))
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		d.Run(runCtx)
	}()
	start := time.Now()
	deadline := time.Now().Add(10 * time.Second)
	for hits.Load() < n && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	elapsed := time.Since(start)
	cancel()
	wg.Wait()
	if hits.Load() != n {
		t.Fatalf("delivered %d of %d", hits.Load(), n)
	}
	if maxInFlight.Load() < 3 {
		t.Fatalf("max concurrent deliveries = %d, want >= 3 (sequential dispatcher would be 1)", maxInFlight.Load())
	}
	if elapsed > 1300*time.Millisecond {
		t.Fatalf("batch of %d x 250ms took %v; sequential floor is %v", n, elapsed, n*250*time.Millisecond)
	}
}

// setupContactDelivery builds a project with a contact.* endpoint and
// one created contact (queuing a contact.created delivery whose body
// carries the plaintext address), returning everything a test needs.
func setupContactDelivery(t *testing.T) (*store.Store, string, *Dispatcher, store.Contact, chan []byte) {
	t.Helper()
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	got := make(chan []byte, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- body
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	key := secret.Key{}
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	if _, err := st.CreateWebhookEndpoint(ctx, projectID, server.URL, "test", []string{"contact.*"}, nil, sealSecret(t, key, sec)); err != nil {
		t.Fatal(err)
	}
	ct, err := st.CreateContact(ctx, projectID, "ada@example.com", json.RawMessage(`{}`), store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	return st, projectID, newTestDispatcher(t, st, key, "127.0.0.1"), ct, got
}

func drainBodies(t *testing.T, got chan []byte, n int) []string {
	t.Helper()
	bodies := []string{}
	for len(bodies) < n {
		select {
		case b := <-got:
			bodies = append(bodies, string(b))
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for deliveries: got %d of %d", len(bodies), n)
		}
	}
	return bodies
}

func TestDispatcherQueuedContactDeliveryRedactedAfterErasure(t *testing.T) {
	ctx := context.Background()
	st, _, d, ct, got := setupContactDelivery(t)
	if _, err := st.EraseContact(ctx, ct.ProjectID, ct.ID, false, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ProcessOnce(ctx); err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	// contact.created (redacted in the queue) plus contact.erased
	// (hash-only by construction): neither may carry the plaintext.
	for _, body := range drainBodies(t, got, 2) {
		if strings.Contains(body, "ada@example.com") {
			t.Fatalf("queued delivery dispatched plaintext after erasure: %s", body)
		}
	}
}

func TestDispatcherClaimedContactDeliveryReloadsRedactedBody(t *testing.T) {
	ctx := context.Background()
	st, _, d, ct, got := setupContactDelivery(t)
	// Claim first: the dispatcher's in-memory copy still holds the
	// plaintext body, exactly the stale-claim race.
	claimed, err := st.ClaimWebhookDeliveries(ctx, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: len=%d err=%v", len(claimed), err)
	}
	if !strings.HasPrefix(claimed[0].Delivery.EventType, "contact.") {
		t.Fatalf("claimed type %q", claimed[0].Delivery.EventType)
	}
	if !strings.Contains(claimed[0].Delivery.RequestBody, "ada@example.com") {
		t.Fatalf("claimed body setup lacks plaintext: %s", claimed[0].Delivery.RequestBody)
	}
	if _, err := st.EraseContact(ctx, ct.ProjectID, ct.ID, false, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if err := d.deliverOne(ctx, claimed[0].Delivery, claimed[0].Endpoint); err != nil {
		t.Fatalf("deliverOne: %v", err)
	}
	body := drainBodies(t, got, 1)[0]
	if strings.Contains(body, "ada@example.com") {
		t.Fatalf("claimed delivery dispatched stale plaintext after erasure: %s", body)
	}
	if !strings.Contains(body, "email_sha256") {
		t.Fatalf("claimed delivery body lacks redacted hash: %s", body)
	}
}

func TestHmacKeyRejectsMalformedSecret(t *testing.T) {
	for _, sec := range []string{"whsec_%%%", base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901")), "whsec_" + base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := hmacKey(sec); err == nil {
			t.Errorf("%q accepted", sec)
		}
	}
}

func countEndpointUpdatesTrigger(t *testing.T, pool *pgxpool.Pool) func() int {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		CREATE TABLE endpoint_update_counter (n int NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO endpoint_update_counter VALUES (0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE FUNCTION count_endpoint_update() RETURNS trigger AS $$
		BEGIN UPDATE endpoint_update_counter SET n = n + 1; RETURN NEW; END;
		$$ LANGUAGE plpgsql`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TRIGGER count_endpoint_update BEFORE UPDATE ON webhook_endpoints
		FOR EACH ROW EXECUTE FUNCTION count_endpoint_update()`); err != nil {
		t.Fatal(err)
	}
	return func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT n FROM endpoint_update_counter`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
}

// A successful delivery to a healthy endpoint must not rewrite the
// endpoint row (no write lock on every delivery).
func TestDispatcherHealthyEndpointNotRewrittenOnSuccess(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	key := secret.Key{}
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep := queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, sec))
	updates := countEndpointUpdatesTrigger(t, pool)
	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	if n := updates(); n != 0 {
		t.Fatalf("healthy endpoint rewritten %d times on success, want 0", n)
	}
	got, err := st.GetWebhookEndpoint(ctx, projectID, ep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "enabled" || got.FailingSince != nil {
		t.Fatalf("endpoint after healthy success: %+v, want enabled/no failing_since", got)
	}
}

// A failing endpoint that delivers successfully recovers: status back to
// enabled and failing_since cleared (exactly one rewrite).
func TestDispatcherFailedEndpointRecoversOnSuccess(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	key := secret.Key{}
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	ep := queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, sec))
	if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET status = 'failing', failing_since = now() WHERE id = $1`, ep.ID); err != nil {
		t.Fatal(err)
	}
	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	got, err := st.GetWebhookEndpoint(ctx, projectID, ep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "enabled" || got.FailingSince != nil {
		t.Fatalf("endpoint after recovery success: %+v, want enabled/no failing_since", got)
	}
}

// The overdue sweep runs on the coarse cadence: a first pass disables an
// overdue endpoint, an immediate second pass does not sweep again, and
// resetting the sweep clock lets the next pass disable the next one.
func TestDispatcherOverdueSweepCadence(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := testProjectID(t, pool, st)
	key := secret.Key{}
	sec := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	mkOverdue := func() store.WebhookEndpoint {
		t.Helper()
		ep, err := st.CreateWebhookEndpoint(ctx, projectID, "https://hooks.example.test/x", "test", []string{"email.*"}, nil, sealSecret(t, key, sec))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET status = 'failing', failing_since = now() - interval '6 days' WHERE id = $1`, ep.ID); err != nil {
			t.Fatal(err)
		}
		return ep
	}
	d := newTestDispatcher(t, st, key, "127.0.0.1")
	if d.overdueInterval != 0 {
		t.Fatalf("default overdue interval override=%v, want 0 (const %v)", d.overdueInterval, overdueSweepInterval)
	}
	ep1 := mkOverdue()
	if _, err := d.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetWebhookEndpoint(ctx, projectID, ep1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "disabled" {
		t.Fatalf("first overdue endpoint status=%s, want disabled (first pass sweeps immediately)", got.Status)
	}
	ep2 := mkOverdue()
	if _, err := d.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetWebhookEndpoint(ctx, projectID, ep2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failing" {
		t.Fatalf("second overdue endpoint status=%s on immediate pass, want failing (sweep cadence not due)", got.Status)
	}
	d.lastOverdueSweep = time.Time{}
	if _, err := d.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetWebhookEndpoint(ctx, projectID, ep2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "disabled" {
		t.Fatalf("second overdue endpoint status=%s after clock reset, want disabled", got.Status)
	}
}

// One ProcessOnce claims and delivers a whole burst at the default
// concurrency.
func TestDispatcherBurstDelivery(t *testing.T) {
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
	const n = 8
	for range n {
		queueEndpointEvent(t, st, projectID, server.URL, sealSecret(t, key, sec))
	}
	d := newTestDispatcher(t, st, key, "127.0.0.1")
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}
	if got := hits.Load(); got != n {
		t.Fatalf("burst hits=%d, want %d in one pass", got, n)
	}
}

func TestNextBackoff(t *testing.T) {
	interval := time.Second
	if got := nextBackoff(interval, interval, false); got != 2*time.Second {
		t.Fatalf("empty poll backoff=%v, want 2s", got)
	}
	if got := nextBackoff(2*time.Second, interval, false); got != 4*time.Second {
		t.Fatalf("second empty poll backoff=%v, want 4s (cap)", got)
	}
	if got := nextBackoff(4*time.Second, interval, false); got != 4*time.Second {
		t.Fatalf("capped backoff=%v, want 4s", got)
	}
	if got := nextBackoff(4*time.Second, interval, true); got != interval {
		t.Fatalf("work backoff=%v, want reset to %v", got, interval)
	}
}
