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
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestDispatcherPostsStandardWebhooksSignature(t *testing.T) {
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
	sealed, err := secret.Seal(key, []byte(sec))
	if err != nil {
		t.Fatal(err)
	}
	ep, err := st.CreateWebhookEndpoint(ctx, projectID, server.URL, "test", []string{"email.*"}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordEvent(ctx, projectID, "email.sent", "email", "em_test", map[string]any{"detail": "sent"}); err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(st, slog.New(slog.NewTextHandler(io.Discard, nil)), key)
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
