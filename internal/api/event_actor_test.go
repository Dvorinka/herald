package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type actorEvent struct {
	Type            string  `json:"type"`
	ActorAPIKeyID   *string `json:"actor_api_key_id"`
	ActorAPIKeyName *string `json:"actor_api_key_name"`
	ActorUserID     *string `json:"actor_user_id"`
	ActorUserName   *string `json:"actor_user_name"`
}

func eventsForSubject(t *testing.T, r http.Handler, key, subjectID string) []actorEvent {
	t.Helper()
	rec := jsonRequest(t, r, "GET", "/v1/events?subject_id="+subjectID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list events: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Data []actorEvent `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("events response: %v", err)
	}
	return out.Data
}

func findEvent(t *testing.T, events []actorEvent, typ string) actorEvent {
	t.Helper()
	for _, e := range events {
		if e.Type == typ {
			return e
		}
	}
	t.Fatalf("no %s event in %v", typ, events)
	return actorEvent{}
}

func assertKeyActor(t *testing.T, e actorEvent, keyID, keyName string) {
	t.Helper()
	if e.ActorAPIKeyID == nil || *e.ActorAPIKeyID != keyID {
		t.Errorf("%s actor_api_key_id: got %v, want %s", e.Type, e.ActorAPIKeyID, keyID)
	}
	if e.ActorAPIKeyName == nil || *e.ActorAPIKeyName != keyName {
		t.Errorf("%s actor_api_key_name: got %v, want %s", e.Type, e.ActorAPIKeyName, keyName)
	}
	if e.ActorUserID != nil || e.ActorUserName != nil {
		t.Errorf("%s actor user: got %v/%v, want null/null", e.Type, e.ActorUserID, e.ActorUserName)
	}
}

func assertNoActor(t *testing.T, e actorEvent) {
	t.Helper()
	if e.ActorAPIKeyID != nil || e.ActorAPIKeyName != nil || e.ActorUserID != nil || e.ActorUserName != nil {
		t.Errorf("%s actor: got key=%v/%v user=%v/%v, want all null", e.Type, e.ActorAPIKeyID, e.ActorAPIKeyName, e.ActorUserID, e.ActorUserName)
	}
}

func sendID(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var sent struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
		t.Fatalf("send response: %v (%s)", err, rec.Body)
	}
	return sent.ID
}

func TestEventActorSnapshotsAcceptanceAndCancel(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	project, firstKey, firstPlain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, project.ID, "example.com")
	batchKey, batchPlain, err := d.Store.CreateAPIKey(ctx, project.ID, "Batch sender", []apikey.Scope{apikey.Send, apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	payload := func(subject string) map[string]any {
		return map[string]any{
			"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
			"subject": subject, "text": "body",
		}
	}

	// Single send: the queued event names the sending key.
	id := sendID(t, jsonRequest(t, r, "POST", "/v1/emails", firstPlain, payload("Single"), nil))
	assertKeyActor(t, findEvent(t, eventsForSubject(t, r, firstPlain, id), "email.queued"), firstKey.ID, "First key")

	// Batch send: the batch caller's key, snapshot at acceptance.
	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", batchPlain, map[string]any{
		"emails": []map[string]any{payload("Batch")},
	}, nil)
	if rec.Code != http.StatusOK && rec.Code != http.StatusAccepted {
		t.Fatalf("batch send: %d %s", rec.Code, rec.Body)
	}
	var batch struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || len(batch.Data) != 1 {
		t.Fatalf("batch response: %v %s", err, rec.Body)
	}
	assertKeyActor(t, findEvent(t, eventsForSubject(t, r, firstPlain, batch.Data[0].ID), "email.queued"), batchKey.ID, "Batch sender")

	// A recipient dropped as suppressed at acceptance snapshots the same
	// actor onto its suppression event.
	blocked := "blocked@example.com"
	if _, err := d.Store.CreateSuppression(ctx, project.ID, "manual", &blocked, nil, "test", nil); err != nil {
		t.Fatal(err)
	}
	suppressedPayload := payload("Suppressed")
	suppressedPayload["to"] = []string{blocked}
	sid := sendID(t, jsonRequest(t, r, "POST", "/v1/emails", firstPlain, suppressedPayload, nil))
	assertKeyActor(t, findEvent(t, eventsForSubject(t, r, firstPlain, sid), "email.suppressed"), firstKey.ID, "First key")

	// Scheduled send, then cancel with the second key: the scheduled
	// event names the sender, the canceled event names the canceller.
	scheduledPayload := payload("Later")
	scheduledPayload["scheduled_at"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	laterID := sendID(t, jsonRequest(t, r, "POST", "/v1/emails", firstPlain, scheduledPayload, nil))
	assertKeyActor(t, findEvent(t, eventsForSubject(t, r, firstPlain, laterID), "email.scheduled"), firstKey.ID, "First key")

	rec = jsonRequest(t, r, "POST", "/v1/emails/"+laterID+"/cancel", batchPlain, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	assertKeyActor(t, findEvent(t, eventsForSubject(t, r, firstPlain, laterID), "email.canceled"), batchKey.ID, "Batch sender")

	// Revoked keys still resolve their name at read time.
	if err := d.Store.RevokeAPIKey(ctx, project.ID, batchKey.ID, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	assertKeyActor(t, findEvent(t, eventsForSubject(t, r, firstPlain, batch.Data[0].ID), "email.queued"), batchKey.ID, "Batch sender")
}

func TestEventActorIsNullOnWorkerClaimEvents(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	project, firstKey, firstPlain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, project.ID, "example.com")
	r := New(d)

	payload := map[string]any{
		"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
		"subject": "Due soon", "text": "body",
		"scheduled_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}
	id := sendID(t, jsonRequest(t, r, "POST", "/v1/emails", firstPlain, payload, nil))

	// Make it due and claim it the way the worker does. The claim writes
	// a second email.queued; deriving the actor from the subject would
	// credit the sending key for the worker's event.
	if _, err := d.DB.Exec(ctx, `UPDATE emails SET scheduled_at = now() - interval '1 minute' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.Store.ClaimEmail(ctx, "smtp"); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}

	events := eventsForSubject(t, r, firstPlain, id)
	assertKeyActor(t, findEvent(t, events, "email.scheduled"), firstKey.ID, "First key")
	queued := 0
	for _, e := range events {
		if e.Type == "email.queued" {
			queued++
			assertNoActor(t, e)
		}
		if e.Type == "email.attempted" {
			assertNoActor(t, e)
		}
	}
	if queued != 1 {
		t.Fatalf("worker queued events: got %d, want 1", queued)
	}
}

func TestEventActorOnSessionSend(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	r := New(d)

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	u, err := d.Store.UserByEmail(ctx, "sam@example.com")
	if err != nil {
		t.Fatal(err)
	}
	acme, _, firstPlain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, acme.ID, "example.com")
	if err := d.Store.AddMembership(ctx, acme.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}

	body := `{"from":"Billing <billing@example.com>","to":["to@example.com"],"subject":"Session send","text":"body"}`
	req := httptest.NewRequest("POST", "/v1/emails", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "herald_session", Value: cookie})
	req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
	req.Header.Set("X-Herald-CSRF", csrf)
	req.Header.Set("Herald-Project", "acme")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	id := sendID(t, rec)

	e := findEvent(t, eventsForSubject(t, r, firstPlain, id), "email.queued")
	if e.ActorUserID == nil || *e.ActorUserID != u.ID {
		t.Errorf("session queued actor_user_id: got %v, want %s", e.ActorUserID, u.ID)
	}
	if e.ActorUserName == nil || *e.ActorUserName != "Sam Ortiz" {
		t.Errorf("session queued actor_user_name: got %v, want Sam Ortiz", e.ActorUserName)
	}
	if e.ActorAPIKeyID != nil || e.ActorAPIKeyName != nil {
		t.Errorf("session queued actor key: got %v/%v, want null/null", e.ActorAPIKeyID, e.ActorAPIKeyName)
	}
}

// The webhook payload mirrors the event row's actor columns: ids and the
// names resolved inside the fan-out transaction, because the queued
// delivery body is fixed at insert time.
func TestWebhookPayloadCarriesEventActor(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	r := New(d)
	// Bootstrap first: first-run signup closes once a project exists.
	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	u, err := d.Store.UserByEmail(ctx, "sam@example.com")
	if err != nil {
		t.Fatal(err)
	}
	project, firstKey, firstPlain, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, project.ID, "example.com")
	if err := d.Store.AddMembership(ctx, project.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	ep, err := d.Store.CreateWebhookEndpoint(ctx, project.ID, "https://example.com/hook", "test", []string{"email.*"}, nil, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}

	type payload struct {
		Type string `json:"type"`
		Data struct {
			EventID         string         `json:"event_id"`
			SubjectType     string         `json:"subject_type"`
			SubjectID       string         `json:"subject_id"`
			ActorAPIKeyID   *string        `json:"actor_api_key_id"`
			ActorAPIKeyName *string        `json:"actor_api_key_name"`
			ActorUserID     *string        `json:"actor_user_id"`
			ActorUserName   *string        `json:"actor_user_name"`
			Fields          map[string]any `json:"fields"`
		} `json:"data"`
	}
	latest := func(typ string) payload {
		t.Helper()
		var body string
		err := d.DB.QueryRow(ctx, `
			SELECT request_body FROM webhook_deliveries
			WHERE endpoint_id = $1 AND event_type = $2 ORDER BY created_at DESC, id DESC LIMIT 1`, ep.ID, typ).Scan(&body)
		if err != nil {
			t.Fatalf("payload for %s: %v", typ, err)
		}
		var p payload
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatalf("payload %s: %v (%s)", typ, err, body)
		}
		return p
	}
	load := func(subject string) map[string]any {
		return map[string]any{
			"from": "Billing <billing@example.com>", "to": []string{"to@example.com"},
			"subject": subject, "text": "body",
		}
	}

	// A worker claim is a system event: its payload carries nulls, never an
	// identity derived from the subject. Run it while the scheduled send is
	// the only due email, so the claim cannot pick a different one.
	later := load("Due soon")
	later["scheduled_at"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	laterID := sendID(t, jsonRequest(t, r, "POST", "/v1/emails", firstPlain, later, nil))
	if _, err := d.DB.Exec(ctx, `UPDATE emails SET scheduled_at = now() - interval '1 minute' WHERE id = $1`, laterID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.Store.ClaimEmail(ctx, "smtp"); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	p := latest("email.attempted")
	if p.Data.ActorAPIKeyID != nil || p.Data.ActorAPIKeyName != nil || p.Data.ActorUserID != nil || p.Data.ActorUserName != nil {
		t.Errorf("attempted payload actor: got key=%v/%v user=%v/%v, want all null",
			p.Data.ActorAPIKeyID, p.Data.ActorAPIKeyName, p.Data.ActorUserID, p.Data.ActorUserName)
	}

	// API-key acceptance names the key in the queued delivery body.
	id := sendID(t, jsonRequest(t, r, "POST", "/v1/emails", firstPlain, load("Key send"), nil))
	p = latest("email.queued")
	if p.Data.SubjectID != id || p.Data.EventID == "" {
		t.Errorf("queued payload subject/event: got %s/%s, want %s", p.Data.SubjectID, p.Data.EventID, id)
	}
	if p.Data.ActorAPIKeyID == nil || *p.Data.ActorAPIKeyID != firstKey.ID {
		t.Errorf("queued payload actor_api_key_id: got %v, want %s", p.Data.ActorAPIKeyID, firstKey.ID)
	}
	if p.Data.ActorAPIKeyName == nil || *p.Data.ActorAPIKeyName != "First key" {
		t.Errorf("queued payload actor_api_key_name: got %v, want First key", p.Data.ActorAPIKeyName)
	}
	if p.Data.ActorUserID != nil || p.Data.ActorUserName != nil {
		t.Errorf("queued payload actor user: got %v/%v, want null/null", p.Data.ActorUserID, p.Data.ActorUserName)
	}
	if _, ok := p.Data.Fields["detail"].(string); !ok {
		t.Errorf("queued payload fields lost the event detail: %v", p.Data.Fields)
	}

	// A dashboard-session send names the user.
	body := `{"from":"Billing <billing@example.com>","to":["to@example.com"],"subject":"Session send","text":"body"}`
	req := httptest.NewRequest("POST", "/v1/emails", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "herald_session", Value: cookie})
	req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
	req.Header.Set("X-Herald-CSRF", csrf)
	req.Header.Set("Herald-Project", "acme")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	sendID(t, rec)

	p = latest("email.queued")
	if p.Data.ActorUserID == nil || *p.Data.ActorUserID != u.ID {
		t.Errorf("session payload actor_user_id: got %v, want %s", p.Data.ActorUserID, u.ID)
	}
	if p.Data.ActorUserName == nil || *p.Data.ActorUserName != "Sam Ortiz" {
		t.Errorf("session payload actor_user_name: got %v, want Sam Ortiz", p.Data.ActorUserName)
	}
	if p.Data.ActorAPIKeyID != nil || p.Data.ActorAPIKeyName != nil {
		t.Errorf("session payload actor key: got %v/%v, want null/null", p.Data.ActorAPIKeyID, p.Data.ActorAPIKeyName)
	}
}
