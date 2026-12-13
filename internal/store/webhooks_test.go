package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func webhookProject(t *testing.T, s *store.Store) string {
	t.Helper()
	p, _, _, err := s.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func createEndpoint(t *testing.T, s *store.Store, projectID string, events []string) store.WebhookEndpoint {
	t.Helper()
	ep, err := s.CreateWebhookEndpoint(context.Background(), projectID, "https://example.com/hook", "test", events, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}
	return ep
}

func queueWebhookDelivery(t *testing.T, s *store.Store, projectID, endpointID, subjectID string) string {
	t.Helper()
	ctx := context.Background()
	ev, err := s.RecordEvent(ctx, projectID, "email.sent", "email", subjectID, map[string]any{"detail": "sent"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.DeliveryForEvent(ctx, projectID, endpointID, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	return d.ID
}

func TestUpdateWebhookEndpointLeavesOmittedFields(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := webhookProject(t, s)
	ep := createEndpoint(t, s, projectID, []string{"email.*"})

	description := "billing hooks"
	got, err := s.UpdateWebhookEndpoint(ctx, projectID, ep.ID, nil, &description, nil, nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != ep.URL || len(got.Events) != 1 || got.Events[0] != "email.*" || got.Description != description {
		t.Fatalf("partial update: %+v", got)
	}

	if _, err := s.UpdateWebhookEndpoint(ctx, projectID, ep.ID, nil, nil, []string{}, nil, store.EventActor{}); err == nil {
		t.Fatal("empty non-nil event filter accepted by the store")
	}

	url := "https://hooks.example.net/updated"
	events := []string{"inbound.*", "webhook.endpoint_disabled"}
	got, err = s.UpdateWebhookEndpoint(ctx, projectID, ep.ID, &url, nil, events, nil, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != url || got.Description != description || len(got.Events) != 2 || got.Events[1] != "webhook.endpoint_disabled" {
		t.Fatalf("full update: %+v", got)
	}
}

func TestRotateWebhookEndpointSecretKeepsBoundedPredecessor(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := webhookProject(t, s)
	ep := createEndpoint(t, s, projectID, []string{"email.*"})

	expiresAt := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Microsecond)
	got, err := s.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, []byte("new sealed"), expiresAt, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if string(got.SecretEncrypted) != "new sealed" {
		t.Fatalf("rotation current secret %q", got.SecretEncrypted)
	}
	if got.PreviousSecretExpiresAt == nil || !got.PreviousSecretExpiresAt.Equal(expiresAt) {
		t.Fatalf("previous secret expiry %v, want %s", got.PreviousSecretExpiresAt, expiresAt)
	}

	secondExpiry := expiresAt.Add(time.Hour)
	got, err = s.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, []byte("newest sealed"), secondExpiry, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if string(got.SecretEncrypted) != "newest sealed" || got.PreviousSecretExpiresAt == nil || !got.PreviousSecretExpiresAt.Equal(secondExpiry) {
		t.Fatalf("second rotation: current %q expiry %v", got.SecretEncrypted, got.PreviousSecretExpiresAt)
	}
	rows, err := pool.Query(ctx, `
		SELECT secret_encrypted, expires_at FROM webhook_endpoint_previous_secrets
		WHERE endpoint_id = $1 ORDER BY created_at, id`, ep.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var retained []string
	var expiries []time.Time
	for rows.Next() {
		var secret []byte
		var expiry time.Time
		if err := rows.Scan(&secret, &expiry); err != nil {
			t.Fatal(err)
		}
		retained = append(retained, string(secret))
		expiries = append(expiries, expiry)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(retained) != 2 || retained[0] != "sealed" || retained[1] != "new sealed" {
		t.Fatalf("retained predecessor ciphertexts %q, want both overlapping rotations", retained)
	}
	if len(expiries) != 2 || !expiries[0].Equal(expiresAt) || !expiries[1].Equal(secondExpiry) {
		t.Fatalf("retained predecessor expiries %v", expiries)
	}
	if _, err := s.RotateWebhookEndpointSecret(ctx, projectID, "we_missing", []byte("x"), expiresAt, store.EventActor{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing endpoint rotation error %v, want ErrNotFound", err)
	}
}

func TestRotateWebhookEndpointSecretReportsLatestActiveExpiry(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := webhookProject(t, s)
	ep := createEndpoint(t, s, projectID, []string{"email.*"})

	later := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Microsecond)
	if _, err := s.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, []byte("second"), later, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	earlier := time.Now().UTC().Add(time.Hour)
	got, err := s.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, []byte("third"), earlier, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if got.PreviousSecretExpiresAt == nil || !got.PreviousSecretExpiresAt.Equal(later) {
		t.Fatalf("latest active expiry %v, want %s", got.PreviousSecretExpiresAt, later)
	}
}

func TestFinishWebhookDeliveryKeepsFailingBeforeFiveDays(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := webhookProject(t, s)
	ep := createEndpoint(t, s, projectID, []string{"email.*"})
	deliveryID := queueWebhookDelivery(t, s, projectID, ep.ID, "em_before_threshold")

	failingSince := time.Now().UTC().Add(-25 * time.Hour)
	if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET status = 'failing', failing_since = $1 WHERE id = $2`, failingSince, ep.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishWebhookDelivery(ctx, deliveryID, nil, "", errors.New("receiver still down"), time.Millisecond); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetWebhookEndpoint(ctx, projectID, ep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failing" {
		t.Fatalf("endpoint status %q, want failing before the five-day threshold", got.Status)
	}
	var disableEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'webhook.endpoint_disabled' AND subject_id = $1`, ep.ID).Scan(&disableEvents); err != nil {
		t.Fatal(err)
	}
	if disableEvents != 0 {
		t.Fatalf("endpoint_disabled events before threshold = %d, want 0", disableEvents)
	}
}

func TestFinishWebhookDeliveryDisablesAfterFiveDaysOnce(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := webhookProject(t, s)
	target := createEndpoint(t, s, projectID, []string{"*"})
	listener := createEndpoint(t, s, projectID, []string{"webhook.endpoint_disabled"})
	deliveries := []string{
		queueWebhookDelivery(t, s, projectID, target.ID, "em_concurrent_1"),
		queueWebhookDelivery(t, s, projectID, target.ID, "em_concurrent_2"),
	}

	failingSince := time.Now().UTC().Add(-store.WebhookDisableAfter - time.Minute)
	if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET status = 'failing', failing_since = $1 WHERE id = $2`, failingSince, target.ID); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, len(deliveries))
	for _, deliveryID := range deliveries {
		go func(id string) {
			errs <- s.FinishWebhookDelivery(ctx, id, nil, "", errors.New("receiver still down"), time.Millisecond)
		}(deliveryID)
	}
	for range deliveries {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.GetWebhookEndpoint(ctx, projectID, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "disabled" {
		t.Fatalf("endpoint status %q, want disabled", got.Status)
	}
	var disableEvents, listenerDeliveries, targetDisableDeliveries int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'webhook.endpoint_disabled' AND subject_id = $1`, target.ID).Scan(&disableEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE endpoint_id = $1 AND event_type = 'webhook.endpoint_disabled'`, listener.ID).Scan(&listenerDeliveries); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE endpoint_id = $1 AND event_type = 'webhook.endpoint_disabled'`, target.ID).Scan(&targetDisableDeliveries); err != nil {
		t.Fatal(err)
	}
	if disableEvents != 1 {
		t.Fatalf("endpoint_disabled events = %d, want exactly 1", disableEvents)
	}
	if listenerDeliveries != 1 {
		t.Fatalf("listener endpoint_disabled deliveries = %d, want 1", listenerDeliveries)
	}
	if targetDisableDeliveries != 0 {
		t.Fatalf("disabled endpoint received its own disable event %d times, want 0", targetDisableDeliveries)
	}
}

func TestDisableOverdueWebhookEndpointsSweepsAndEmitsOnce(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := webhookProject(t, s)
	target := createEndpoint(t, s, projectID, []string{"*"})
	listener := createEndpoint(t, s, projectID, []string{"webhook.*"})
	recent := createEndpoint(t, s, projectID, []string{"email.*"})

	oldEnough := time.Now().UTC().Add(-store.WebhookDisableAfter - time.Minute)
	if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET status = 'failing', failing_since = $1 WHERE id = $2`, oldEnough, target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET status = 'failing', failing_since = $1 WHERE id = $2`, time.Now().UTC().Add(-time.Hour), recent.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableOverdueWebhookEndpoints(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableOverdueWebhookEndpoints(ctx); err != nil {
		t.Fatal(err)
	}

	targetAfter, err := s.GetWebhookEndpoint(ctx, projectID, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	recentAfter, err := s.GetWebhookEndpoint(ctx, projectID, recent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if targetAfter.Status != "disabled" {
		t.Fatalf("overdue endpoint status %q, want disabled", targetAfter.Status)
	}
	if recentAfter.Status != "failing" {
		t.Fatalf("recent endpoint status %q, want failing", recentAfter.Status)
	}
	var disableEvents, listenerDeliveries int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'webhook.endpoint_disabled' AND subject_id = $1`, target.ID).Scan(&disableEvents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM webhook_deliveries WHERE endpoint_id = $1 AND event_type = 'webhook.endpoint_disabled'`, listener.ID).Scan(&listenerDeliveries); err != nil {
		t.Fatal(err)
	}
	if disableEvents != 1 {
		t.Fatalf("endpoint_disabled events after two sweeps = %d, want exactly 1", disableEvents)
	}
	if listenerDeliveries != 1 {
		t.Fatalf("listener endpoint_disabled deliveries = %d, want 1", listenerDeliveries)
	}
}

func TestLateSuccessDoesNotResurrectDisabledEndpoint(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	projectID := webhookProject(t, s)
	ep := createEndpoint(t, s, projectID, []string{"email.*"})
	deliveryID := queueWebhookDelivery(t, s, projectID, ep.ID, "em_late_success")

	failingSince := time.Now().UTC().Add(-store.WebhookDisableAfter - time.Minute)
	if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET status = 'failing', failing_since = $1 WHERE id = $2`, failingSince, ep.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableOverdueWebhookEndpoints(ctx); err != nil {
		t.Fatal(err)
	}
	ok := 200
	if err := s.FinishWebhookDelivery(ctx, deliveryID, &ok, "", nil, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetWebhookEndpoint(ctx, projectID, ep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "disabled" {
		t.Fatalf("late success resurrected endpoint to %q, want disabled", got.Status)
	}
}

func TestClaimWebhookDeliveriesLeasesBatchOnce(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	projectID := webhookProject(t, st)
	ep := createEndpoint(t, st, projectID, []string{"email.sent"})
	createEndpoint(t, st, projectID, []string{"email.sent"})
	// A rotated predecessor on ep must ride along on its claimed deliveries.
	if _, err := st.RotateWebhookEndpointSecret(ctx, projectID, ep.ID, []byte("sealed2"), time.Now().Add(time.Hour), store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	// Each recorded event fans out to both endpoints, so 3 events queue 6
	// deliveries; the assertions below are about leasing, not fan-out.
	for i := 0; i < 3; i++ {
		queueWebhookDelivery(t, st, projectID, ep.ID, "em_batch_"+string(rune('a'+i)))
	}
	if got, err := st.ClaimWebhookDeliveries(ctx, 0); err != nil || len(got) != 0 {
		t.Fatalf("limit 0: got %d err %v, want empty", len(got), err)
	}
	batch, err := st.ClaimWebhookDeliveries(ctx, 2)
	if err != nil || len(batch) != 2 {
		t.Fatalf("claim 2: got %d err %v", len(batch), err)
	}
	claimed := map[string]bool{}
	for _, c := range batch {
		if claimed[c.Delivery.ID] {
			t.Fatalf("delivery %s claimed twice in one batch", c.Delivery.ID)
		}
		claimed[c.Delivery.ID] = true
		if c.Endpoint.ID != c.Delivery.EndpointID {
			t.Fatalf("endpoint mismatch: delivery %s endpoint %s, got %s", c.Delivery.ID, c.Delivery.EndpointID, c.Endpoint.ID)
		}
		if c.Endpoint.ID == ep.ID && len(c.Endpoint.PreviousSecrets) != 1 {
			t.Fatalf("endpoint %s: previous secrets = %d, want 1", ep.ID, len(c.Endpoint.PreviousSecrets))
		}
	}
	rest, err := st.ClaimWebhookDeliveries(ctx, 8)
	if err != nil || len(rest) != 4 {
		t.Fatalf("claim rest: got %d err %v, want the four unleased deliveries", len(rest), err)
	}
	for _, c := range rest {
		if claimed[c.Delivery.ID] {
			t.Fatalf("leased delivery %s reclaimed by next batch", c.Delivery.ID)
		}
	}
	if again, err := st.ClaimWebhookDeliveries(ctx, 8); err != nil || len(again) != 0 {
		t.Fatalf("claim all-leased: got %d err %v, want empty", len(again), err)
	}
}
