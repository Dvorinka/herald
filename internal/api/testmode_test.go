package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

var testKeyShape = regexp.MustCompile(`^hk_test_[a-z2-7]{52}$`)

type createdKey struct {
	ID     string   `json:"id"`
	Key    string   `json:"key"`
	Prefix string   `json:"prefix"`
	Mode   string   `json:"mode"`
	Scopes []string `json:"scopes"`
}

func createKeyThroughAPI(t *testing.T, r http.Handler, adminToken string, body map[string]any) createdKey {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key %v: %d %s", body, rec.Code, bodyForLog(rec))
	}
	var k createdKey
	if err := json.Unmarshal(rec.Body.Bytes(), &k); err != nil {
		t.Fatalf("create key response: %v", err)
	}
	return k
}

func sendPayload(subject string) map[string]any {
	return map[string]any{
		"from": "Sender <sender@example.com>", "to": []string{"customer@example.com"},
		"subject": subject, "text": "body",
	}
}

func listEmailIDs(t *testing.T, r http.Handler, token, path string) []string {
	t.Helper()
	rec := jsonRequest(t, r, "GET", path, token, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list %s: %d %s", path, rec.Code, bodyForLog(rec))
	}
	var out struct {
		Data []struct {
			ID   string `json:"id"`
			Mode string `json:"mode"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("list %s: %v", path, err)
	}
	ids := make([]string, 0, len(out.Data))
	for _, e := range out.Data {
		ids = append(ids, e.ID)
	}
	return ids
}

func containsID(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

func TestTestModeKeyLifecycleAndSandbox(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	testKey := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "sandbox", "scopes": []string{"send", "read"}, "mode": "test",
	})
	if !testKeyShape.MatchString(testKey.Key) || testKey.Mode != "test" {
		t.Fatalf("test key = %q mode %q", testKey.Key, testKey.Mode)
	}
	if testKey.Prefix != testKey.Key[:len("hk_test_")+4] {
		t.Fatalf("test prefix %q does not match key shape", testKey.Prefix)
	}
	liveKey := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "default mode", "scopes": []string{"read"},
	})
	if liveKey.Mode != "live" || liveKey.Key[:len("hk_live_")] != "hk_live_" {
		t.Fatalf("omitted mode minted mode %q key %q, want live", liveKey.Mode, liveKey.Key)
	}
	rec := jsonRequest(t, r, "POST", "/v1/api-keys", adminToken, map[string]any{
		"name": "bad mode", "scopes": []string{"send"}, "mode": "staging",
	}, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_request" {
		t.Fatalf("invalid mode: %d %s, want 400 invalid_request", rec.Code, bodyForLog(rec))
	}

	// A test send is accepted, terminal, and carries its mode.
	rec = jsonRequest(t, r, "POST", "/v1/emails", testKey.Key, sendPayload("Sandbox hello"), map[string]string{"Idempotency-Key": "sandbox-1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("test send: %d %s", rec.Code, bodyForLog(rec))
	}
	var sent struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Mode   string `json:"mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatalf("test send response: %v", err)
	}
	if sent.ID == "" || sent.Status != "test" || sent.Mode != "test" {
		t.Fatalf("test send response = %+v, want status test mode test", sent)
	}
	testEmailID := sent.ID

	// Idempotent replay returns the same sandbox record.
	rec = jsonRequest(t, r, "POST", "/v1/emails", testKey.Key, sendPayload("Sandbox hello"), map[string]string{"Idempotency-Key": "sandbox-1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("test idempotent replay: %d %s", rec.Code, bodyForLog(rec))
	}
	var replay struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Mode   string `json:"mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &replay); err != nil || replay.ID != testEmailID || replay.Status != "test" || replay.Mode != "test" {
		t.Fatalf("replay = %+v err=%v", replay, err)
	}

	// Even a future scheduled_at cannot queue test mail.
	scheduled := sendPayload("Sandbox scheduled")
	scheduled["scheduled_at"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	rec = jsonRequest(t, r, "POST", "/v1/emails", testKey.Key, scheduled, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("scheduled test send: %d %s", rec.Code, bodyForLog(rec))
	}
	var scheduledOut struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &scheduledOut); err != nil || scheduledOut.Status != "test" {
		t.Fatalf("scheduled test send = %+v err=%v, want status test", scheduledOut, err)
	}

	// Detail reads back mode and status; a live key still sends queued mail.
	rec = jsonRequest(t, r, "GET", "/v1/emails/"+testEmailID, adminToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get test email: %d %s", rec.Code, bodyForLog(rec))
	}
	var detail struct {
		Status string `json:"status"`
		Mode   string `json:"mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || detail.Status != "test" || detail.Mode != "test" {
		t.Fatalf("test email detail = %+v err=%v", detail, err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/emails", adminToken, sendPayload("Real hello"), nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("live send: %d %s", rec.Code, bodyForLog(rec))
	}
	var liveSent struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Mode   string `json:"mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &liveSent); err != nil || liveSent.Status != "queued" || liveSent.Mode != "live" {
		t.Fatalf("live send = %+v err=%v, want queued/live", liveSent, err)
	}

	// The sandbox is opt-in: the default log is live mail only.
	if ids := listEmailIDs(t, r, adminToken, "/v1/emails"); containsID(ids, testEmailID) || !containsID(ids, liveSent.ID) {
		t.Fatalf("default list = %v, want live %s without test %s", ids, liveSent.ID, testEmailID)
	}
	if ids := listEmailIDs(t, r, adminToken, "/v1/emails?mode=live"); containsID(ids, testEmailID) {
		t.Fatalf("mode=live list contains test email %s", testEmailID)
	}
	if ids := listEmailIDs(t, r, adminToken, "/v1/emails?mode=test"); !containsID(ids, testEmailID) || !containsID(ids, scheduledOut.ID) || containsID(ids, liveSent.ID) {
		t.Fatalf("mode=test list = %v, want sandbox emails only", ids)
	}
	rec = jsonRequest(t, r, "GET", "/v1/emails?mode=bogus", adminToken, nil, nil)
	if rec.Code != http.StatusBadRequest || apiKeyErrorCode(t, rec) != "invalid_filter" {
		t.Fatalf("mode=bogus: %d %s, want 400 invalid_filter", rec.Code, bodyForLog(rec))
	}

	// Evented, never attempted: the log holds email.test and no handoff events.
	rec = jsonRequest(t, r, "GET", "/v1/events?subject_id="+testEmailID, adminToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("test email events: %d %s", rec.Code, bodyForLog(rec))
	}
	var events struct {
		Data []struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &events); err != nil {
		t.Fatalf("events: %v", err)
	}
	if len(events.Data) != 1 || events.Data[0].Type != "email.test" {
		t.Fatalf("test email events = %+v, want exactly [email.test]", events.Data)
	}

	// The worker claims the live email and then finds nothing else to claim:
	// test rows are never handed to a provider.
	claimed, ok, err := d.Store.ClaimEmail(ctx, "smtp")
	if err != nil || !ok || claimed.ID != liveSent.ID {
		t.Fatalf("claim live: claimed=%+v ok=%v err=%v", claimed, ok, err)
	}
	if _, ok, err := d.Store.ClaimEmail(ctx, "smtp"); err != nil || ok {
		t.Fatalf("claim after live: ok=%v err=%v, want no claimable (test) rows", ok, err)
	}
	var status string
	if err := d.DB.QueryRow(ctx, `SELECT status FROM emails WHERE id = $1`, testEmailID).Scan(&status); err != nil || status != "test" {
		t.Fatalf("test email status after claims = %q err=%v, want test", status, err)
	}
}

func TestTestModeKeyCannotManageKeysOrPushInbound(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)

	target := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "target", "scopes": []string{"read"},
	})
	testAdmin := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "test admin", "scopes": []string{"admin"}, "mode": "test",
	})
	testInbound := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "test inbound", "scopes": []string{"inbound"}, "mode": "test",
	})

	cases := []struct {
		name   string
		method string
		path   string
		token  string
		body   any
	}{
		{"create key", "POST", "/v1/api-keys", testAdmin.Key, map[string]any{"name": "escalation", "scopes": []string{"admin"}}},
		{"list keys", "GET", "/v1/api-keys", testAdmin.Key, nil},
		{"revoke key", "DELETE", "/v1/api-keys/" + target.ID, testAdmin.Key, nil},
		{"push inbound", "POST", "/v1/inbound", testInbound.Key, map[string]any{"raw": "RnJvbTphQGIuYw==", "recipients": []string{"a@b.c"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := jsonRequest(t, r, tc.method, tc.path, tc.token, tc.body, nil)
			if rec.Code != http.StatusForbidden || apiKeyErrorCode(t, rec) != "test_mode_forbidden" {
				t.Fatalf("%s: %d %s, want 403 test_mode_forbidden", tc.name, rec.Code, bodyForLog(rec))
			}
		})
	}

	// The refused revoke did not disable the target.
	if rec := jsonRequest(t, r, "GET", "/v1/emails", target.Key, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("target key after refused revoke: %d %s", rec.Code, bodyForLog(rec))
	}
}

func TestTestModeSuppressedSendStaysInSandbox(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/suppressions", adminToken, map[string]any{
		"type": "manual", "address": "blocked@example.com", "reason": "test",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create suppression: %d %s", rec.Code, bodyForLog(rec))
	}
	testKey := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "sandbox", "scopes": []string{"send", "read"}, "mode": "test",
	})
	payload := sendPayload("To a suppressed address")
	payload["to"] = []string{"blocked@example.com"}
	rec = jsonRequest(t, r, "POST", "/v1/emails", testKey.Key, payload, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("suppressed test send: %d %s", rec.Code, bodyForLog(rec))
	}
	var sent struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Mode   string `json:"mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.Status != "suppressed" || sent.Mode != "test" {
		t.Fatalf("suppressed test send = %+v err=%v, want suppressed/test", sent, err)
	}
	if ids := listEmailIDs(t, r, adminToken, "/v1/emails?mode=test"); !containsID(ids, sent.ID) {
		t.Fatalf("mode=test list = %v, want suppressed sandbox email %s", ids, sent.ID)
	}
}

func TestClearSandbox(t *testing.T) {
	d := deps(testdb.New(t))
	adminToken := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	send := func(token, subject, idem string) string {
		t.Helper()
		var headers map[string]string
		if idem != "" {
			headers = map[string]string{"Idempotency-Key": idem}
		}
		rec := jsonRequest(t, r, "POST", "/v1/emails", token, sendPayload(subject), headers)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("send %q: %d %s", subject, rec.Code, bodyForLog(rec))
		}
		var sent struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
			t.Fatalf("send %q response: %v", subject, err)
		}
		return sent.ID
	}
	deletedCount := func(token string) (int, *httptest.ResponseRecorder) {
		rec := jsonRequest(t, r, "POST", "/v1/emails/clear-sandbox", token, nil, nil)
		var out struct {
			Deleted int `json:"deleted"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Deleted, rec
	}

	testKey := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "sandbox", "scopes": []string{"send", "read"}, "mode": "test",
	})
	readKey := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "reader", "scopes": []string{"read"},
	})
	testAdmin := createKeyThroughAPI(t, r, adminToken, map[string]any{
		"name": "test admin", "scopes": []string{"admin"}, "mode": "test",
	})

	first := send(testKey.Key, "Clear me", "clear-me-1")
	second := send(testKey.Key, "Clear me too", "")
	live := send(adminToken, "Keep me", "")
	if ids := listEmailIDs(t, r, adminToken, "/v1/emails?mode=test"); !containsID(ids, first) || !containsID(ids, second) {
		t.Fatalf("sandbox before clear = %v, want %s and %s", ids, first, second)
	}

	// Another project's sandbox is not this project's to clear.
	_, _, otherToken, err := d.Store.CreateProject(ctx, "other", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	otherTest := createKeyThroughAPI(t, r, otherToken, map[string]any{
		"name": "other sandbox", "scopes": []string{"send"}, "mode": "test",
	})
	other := send(otherTest.Key, "Other project", "")

	// Only a live admin key may clear: read scope is forbidden, and a
	// test-mode credential (even with admin scope) stays sandbox-bound.
	if _, rec := deletedCount(readKey.Key); rec.Code != http.StatusForbidden || apiKeyErrorCode(t, rec) != "forbidden" {
		t.Fatalf("read-scope clear: %d %s, want 403 forbidden", rec.Code, bodyForLog(rec))
	}
	if _, rec := deletedCount(testAdmin.Key); rec.Code != http.StatusForbidden || apiKeyErrorCode(t, rec) != "test_mode_forbidden" {
		t.Fatalf("test-admin clear: %d %s, want 403 test_mode_forbidden", rec.Code, bodyForLog(rec))
	}

	deleted, rec := deletedCount(adminToken)
	if rec.Code != http.StatusOK || deleted != 2 {
		t.Fatalf("clear: %d deleted=%d %s, want 200 deleted=2", rec.Code, deleted, bodyForLog(rec))
	}
	if ids := listEmailIDs(t, r, adminToken, "/v1/emails?mode=test"); len(ids) != 0 {
		t.Fatalf("sandbox after clear = %v, want empty", ids)
	}
	if ids := listEmailIDs(t, r, adminToken, "/v1/emails"); !containsID(ids, live) || containsID(ids, first) {
		t.Fatalf("live list after clear = %v, want only live %s", ids, live)
	}
	if ids := listEmailIDs(t, r, otherToken, "/v1/emails?mode=test"); !containsID(ids, other) {
		t.Fatalf("other project sandbox = %v, want %s untouched", ids, other)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/emails/"+first, adminToken, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get cleared email: %d, want 404", rec.Code)
	}
	var recipients int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM email_recipients WHERE email_id = $1`, first).Scan(&recipients); err != nil || recipients != 0 {
		t.Fatalf("recipients of cleared email = %d err=%v, want 0 (cascade)", recipients, err)
	}

	// The audit log keeps the record: email.test survives the clear.
	rec = jsonRequest(t, r, "GET", "/v1/events?subject_id="+first, adminToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("events of cleared email: %d %s", rec.Code, bodyForLog(rec))
	}
	var events struct {
		Data []struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &events); err != nil || len(events.Data) != 1 || events.Data[0].Type != "email.test" {
		t.Fatalf("events after clear = %+v err=%v, want exactly [email.test]", events.Data, err)
	}

	// The idempotency record went with the email: the same key and payload
	// now create a fresh sandbox email instead of replaying the cleared one.
	fresh := send(testKey.Key, "Clear me", "clear-me-1")
	if fresh == first {
		t.Fatalf("idempotent resend after clear returned cleared id %s", fresh)
	}
	if deleted, rec := deletedCount(adminToken); rec.Code != http.StatusOK || deleted != 1 {
		t.Fatalf("second clear: %d deleted=%d %s, want 200 deleted=1", rec.Code, deleted, bodyForLog(rec))
	}
	if deleted, rec := deletedCount(adminToken); rec.Code != http.StatusOK || deleted != 0 {
		t.Fatalf("empty clear: %d deleted=%d %s, want 200 deleted=0", rec.Code, deleted, bodyForLog(rec))
	}
}
