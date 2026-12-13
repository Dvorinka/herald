package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/smsworker"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type smsSenderResp struct {
	ID             string         `json:"id"`
	Kind           string         `json:"kind"`
	Name           string         `json:"name"`
	Enabled        bool           `json:"enabled"`
	FromNumber     *string        `json:"from_number"`
	CredentialsSet bool           `json:"credentials_set"`
	Token          string         `json:"token"`
	TokenPrefix    string         `json:"token_prefix"`
	Config         map[string]any `json:"config"`
}

type smsMessageResp struct {
	ID                string  `json:"id"`
	SenderID          *string `json:"sender_id"`
	To                string  `json:"to"`
	Body              string  `json:"body"`
	Status            string  `json:"status"`
	Attempts          int     `json:"attempts"`
	ProviderMessageID string  `json:"provider_message_id"`
}

func decodeSMS(t *testing.T, rec *httptest.ResponseRecorder, out any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
}

func createAndroidSender(t *testing.T, r http.Handler, key string, config map[string]any) smsSenderResp {
	t.Helper()
	body := map[string]any{"name": "pixel", "kind": "android"}
	if config != nil {
		body["config"] = config
	}
	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create android sender: %d %s", rec.Code, rec.Body)
	}
	var out smsSenderResp
	decodeSMS(t, rec, &out)
	if out.Token == "" || !strings.HasPrefix(out.Token, "smsd_") {
		t.Fatalf("android sender response lacks one-time token: %+v", out)
	}
	return out
}

func sendSMSMsg(t *testing.T, r http.Handler, key, to, body string, extra map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{"to": to, "body": body}
	for k, v := range extra {
		payload[k] = v
	}
	return jsonRequest(t, r, "POST", "/v1/sms/messages", key, payload, nil)
}

func TestSMSAndroidFlowEndToEnd(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// A long interval makes the interval gate observable without waiting.
	sender := createAndroidSender(t, r, key, map[string]any{"min_interval_seconds": 3600})

	rec := sendSMSMsg(t, r, key, "+1 415-555-0132", "Your code is 1234", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)
	if msg.Status != "queued" || msg.To != "+14155550132" || msg.SenderID == nil || *msg.SenderID != sender.ID {
		t.Fatalf("queued message: %+v", msg)
	}

	device := map[string]string{"Authorization": "Bearer " + sender.Token}
	// Wrong token: 404, nothing enumerated.
	bad := jsonRequest(t, r, "POST", "/v1/sms-gateway/poll", sender.Token+"x", map[string]any{"timeout_seconds": 0}, nil)
	if bad.Code != http.StatusNotFound {
		t.Fatalf("wrong device token: %d %s", bad.Code, bad.Body)
	}
	// Correct device claims it.
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/poll", sender.Token, map[string]any{"timeout_seconds": 1}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("poll: %d %s", rec.Code, rec.Body)
	}
	var claim struct {
		MessageID string `json:"message_id"`
		To        string `json:"to"`
		Body      string `json:"body"`
	}
	decodeSMS(t, rec, &claim)
	if claim.MessageID != msg.ID || claim.To != "+14155550132" || claim.Body != "Your code is 1234" {
		t.Fatalf("claim: %+v", claim)
	}
	// Nothing else queued: short poll times out with 204.
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/poll", sender.Token, map[string]any{"timeout_seconds": 1}, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("second poll while claimed: %d %s", rec.Code, rec.Body)
	}
	// Result completes it.
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/result", sender.Token, map[string]any{
		"message_id": msg.ID, "status": "sent", "provider_message_id": "radio-1",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("result: %d %s", rec.Code, rec.Body)
	}
	decodeSMS(t, rec, &msg)
	if msg.Status != "sent" || msg.Attempts != 1 || msg.ProviderMessageID != "radio-1" {
		t.Fatalf("completed message: %+v", msg)
	}
	_ = device

	// Interval gate: a new message cannot be claimed for an hour.
	rec = sendSMSMsg(t, r, key, "+14155550199", "second", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second send: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/poll", sender.Token, map[string]any{"timeout_seconds": 1}, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("poll inside min interval: %d %s", rec.Code, rec.Body)
	}

	// Heartbeat echoes the interval and stamps telemetry.
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/heartbeat", sender.Token, map[string]any{
		"battery_percent": 77, "signal_dbm": -85, "app_version": "1.2.3",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat: %d %s", rec.Code, rec.Body)
	}
	var hb struct {
		MinIntervalSeconds int `json:"min_interval_seconds"`
	}
	decodeSMS(t, rec, &hb)
	if hb.MinIntervalSeconds != 3600 {
		t.Fatalf("heartbeat echo: %+v", hb)
	}
	rec = jsonRequest(t, r, "GET", "/v1/sms/senders/"+sender.ID, key, nil, nil)
	var after smsSenderResp
	decodeSMS(t, rec, &after)
	if after.Token != "" {
		t.Fatalf("sender read re-shows the token: %+v", after)
	}

	// Rotate: old token dies at once, new one works.
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders/"+sender.ID+"/rotate-token", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", rec.Code, rec.Body)
	}
	var rotated smsSenderResp
	decodeSMS(t, rec, &rotated)
	if rotated.Token == "" || rotated.Token == sender.Token {
		t.Fatalf("rotated token: %+v", rotated)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/poll", sender.Token, map[string]any{"timeout_seconds": 0}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("old token after rotate: %d %s", rec.Code, rec.Body)
	}
}

func TestSMSAndroidLeaseExpiryRequeues(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, map[string]any{"min_interval_seconds": 0})
	rec := sendSMSMsg(t, r, key, "+14155550132", "hello", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)

	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/poll", sender.Token, map[string]any{"timeout_seconds": 1}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body)
	}
	// Device "dies": backdate the lease past expiry; the next poll
	// reclaims inline and redelivers the same message, attempts still 0.
	if _, err := d.DB.Exec(ctx, `UPDATE sms_messages SET claimed_at = now() - interval '10 minutes' WHERE id = $1`, msg.ID); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/poll", sender.Token, map[string]any{"timeout_seconds": 1}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reclaim poll: %d %s", rec.Code, rec.Body)
	}
	var claim struct {
		MessageID string `json:"message_id"`
	}
	decodeSMS(t, rec, &claim)
	if claim.MessageID != msg.ID {
		t.Fatalf("reclaimed claim %s want %s", claim.MessageID, msg.ID)
	}
	// Failed result: attempts increments, requeued with backoff.
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/result", sender.Token, map[string]any{
		"message_id": msg.ID, "status": "failed", "error": "radio timeout",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("failed result: %d %s", rec.Code, rec.Body)
	}
	decodeSMS(t, rec, &msg)
	if msg.Status != "queued" || msg.Attempts != 1 {
		t.Fatalf("after failed result: %+v", msg)
	}
	// A result for a message this device no longer holds: 409.
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/result", sender.Token, map[string]any{
		"message_id": msg.ID, "status": "sent",
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("double result: %d %s", rec.Code, rec.Body)
	}
}

func TestSMSProviderSendWorkerDelivers(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`{"sid":"SM777","status":"queued"}`))
	}))
	defer srv.Close()

	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "twilio", "kind": "twilio", "from_number": "+15550001111",
		"credentials": map[string]any{"account_sid": "ACtest", "auth_token": "topsecret"},
		"config":      map[string]any{"base_url": srv.URL},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create twilio sender: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "topsecret") || strings.Contains(rec.Body.String(), "ACtest") {
		t.Fatalf("sender response leaks credentials: %s", rec.Body)
	}
	var sender smsSenderResp
	decodeSMS(t, rec, &sender)
	if !sender.CredentialsSet {
		t.Fatalf("credentials_set=false: %+v", sender)
	}

	// Invalid E.164 is refused before anything queues.
	rec = sendSMSMsg(t, r, key, "415-555-0132", "hi", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-E.164 to: %d %s", rec.Code, rec.Body)
	}
	rec = sendSMSMsg(t, r, key, "+14155550132", "Your code is 1234", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)
	if msg.Status != "queued" {
		t.Fatalf("queued: %+v", msg)
	}

	w := smsworker.New(d.Store, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/sms/messages/"+msg.ID, key, nil, nil)
	decodeSMS(t, rec, &msg)
	if msg.Status != "sent" || msg.ProviderMessageID != "SM777" {
		t.Fatalf("after worker: %+v", msg)
	}
	var sentEvents, queuedEvents int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE type='sms.sent'), count(*) FILTER (WHERE type='sms.queued') FROM events WHERE subject_id = $1`, msg.ID).Scan(&sentEvents, &queuedEvents); err != nil {
		t.Fatal(err)
	}
	if sentEvents != 1 || queuedEvents != 1 {
		t.Fatalf("events sent=%d queued=%d want 1/1", sentEvents, queuedEvents)
	}
}

func TestSMSSuppressionPrecheck(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	proj, err := d.Store.ProjectBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	addr := "+14155550132"
	if _, err := d.Store.CreateSuppression(ctx, proj.ID, "sms", &addr, nil, "operator block", nil); err != nil {
		t.Fatal(err)
	}
	createAndroidSender(t, r, key, nil)
	rec := sendSMSMsg(t, r, key, addr, "hi", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("send to suppressed: %d %s", rec.Code, rec.Body)
	}
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)
	if msg.Status != "suppressed" {
		t.Fatalf("status=%s want suppressed", msg.Status)
	}
	var supEvents int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'sms.suppressed'`, msg.ID).Scan(&supEvents); err != nil {
		t.Fatal(err)
	}
	if supEvents != 1 {
		t.Fatalf("sms.suppressed events=%d want 1", supEvents)
	}
}

func TestSMSIdempotency(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	createAndroidSender(t, r, key, nil)
	payload := map[string]any{"to": "+14155550132", "body": "hi"}
	hdr := map[string]string{"Idempotency-Key": "order-1"}
	first := jsonRequest(t, r, "POST", "/v1/sms/messages", key, payload, hdr)
	if first.Code != http.StatusCreated {
		t.Fatalf("first: %d %s", first.Code, first.Body)
	}
	var a smsMessageResp
	decodeSMS(t, first, &a)
	second := jsonRequest(t, r, "POST", "/v1/sms/messages", key, payload, hdr)
	if second.Code != http.StatusOK {
		t.Fatalf("replay: %d %s", second.Code, second.Body)
	}
	var b smsMessageResp
	decodeSMS(t, second, &b)
	if a.ID != b.ID {
		t.Fatalf("replay ids %s vs %s", a.ID, b.ID)
	}
	// Body-field key works too, and the header wins when both are sent.
	bodyKey := map[string]any{"to": "+14155550132", "body": "hi2", "idempotency_key": "order-2"}
	rec := jsonRequest(t, r, "POST", "/v1/sms/messages", key, bodyKey, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("body key first: %d %s", rec.Code, rec.Body)
	}
	var c smsMessageResp
	decodeSMS(t, rec, &c)
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{"to": "+14155550132", "body": "changed", "idempotency_key": "order-2"}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("body key conflict: %d %s", rec.Code, rec.Body)
	}
	// Same key, different payload -> 409.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{"to": "+14155550132", "body": "changed"}, hdr)
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflict: %d %s", rec.Code, rec.Body)
	}
}

func TestSMSScopes(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	r := New(d)
	// Seed an android sender directly; the sms:send key must not need admin.
	proj, _, sendKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.SMSSend})
	if err != nil {
		t.Fatal(err)
	}
	_, tokHash := func() (string, []byte) { tok, _, h := apikey.NewDeviceToken(); return tok, h }()
	_ = tokHash
	if _, err := d.Store.CreateSMSSender(ctx, store.SMSSender{
		ProjectID: proj.ID, Kind: "android", Name: "dev", Enabled: true,
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	rec := sendSMSMsg(t, r, sendKey, "+14155550132", "hi", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("sms:send key send: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/v1/sms/messages", "/v1/sms/senders"} {
		rec = jsonRequest(t, r, "GET", path, sendKey, nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("sms:send-only key GET %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	// Legacy bundles never imply sms:*.
	for name, scopes := range map[string][]apikey.Scope{
		"send": {apikey.Send}, "read": {apikey.Read}, "inbound": {apikey.Inbound},
	} {
		_, _, legacyKey, err := d.Store.CreateProject(ctx, name+"proj", name, scopes)
		if err != nil {
			t.Fatal(err)
		}
		rec = sendSMSMsg(t, r, legacyKey, "+14155550132", "hi", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("legacy %s key send: %d %s", name, rec.Code, rec.Body)
		}
		rec = jsonRequest(t, r, "GET", "/v1/sms/messages", legacyKey, nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("legacy %s key list: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestSMSSenderValidationAndDeleteInUse(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// Twilio without credentials/from is refused.
	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{"name": "t", "kind": "twilio"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("twilio missing creds: %d %s", rec.Code, rec.Body)
	}
	// HTTP without endpoint is refused.
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "h", "kind": "http", "from_number": "+15550001111",
		"credentials": map[string]any{"api_key": "k"},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("http missing endpoint: %d %s", rec.Code, rec.Body)
	}

	sender := createAndroidSender(t, r, key, nil)
	// Test probe on android is invalid_request.
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders/"+sender.ID+"/test", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("android test probe: %d %s", rec.Code, rec.Body)
	}
	// Queue a message, then delete must refuse while active.
	rec = sendSMSMsg(t, r, key, "+14155550132", "hi", nil)
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)
	rec = jsonRequest(t, r, "DELETE", "/v1/sms/senders/"+sender.ID, key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete in use: %d %s", rec.Code, rec.Body)
	}
	// Cancel works only from queued.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+msg.ID+"/cancel", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+msg.ID+"/cancel", key, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second cancel: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/v1/sms/senders/"+sender.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete after cancel: %d %s", rec.Code, rec.Body)
	}
	// Rotate on a non-android sender is 400.
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "tw", "kind": "twilio", "from_number": "+15550001111",
		"credentials": map[string]any{"account_sid": "ACx", "auth_token": "t"},
	}, nil)
	var tw smsSenderResp
	decodeSMS(t, rec, &tw)
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders/"+tw.ID+"/rotate-token", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("rotate twilio: %d %s", rec.Code, rec.Body)
	}
}
