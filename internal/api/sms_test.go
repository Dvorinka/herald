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
	"github.com/Dvorinka/herald/internal/netguard"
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
	ID                string         `json:"id"`
	SenderID          *string        `json:"sender_id"`
	To                string         `json:"to"`
	Body              string         `json:"body"`
	MediaURLs         []string       `json:"media_urls"`
	Metadata          map[string]any `json:"metadata"`
	Status            string         `json:"status"`
	Attempts          int            `json:"attempts"`
	ProviderMessageID string         `json:"provider_message_id"`
}

func TestSMSPartialSearchAndPagination(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{"name": "Sales line", "kind": "android"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sender: %d %s", rec.Code, rec.Body)
	}
	var sender smsSenderResp
	decodeSMS(t, rec, &sender)

	for _, m := range []struct{ to, body string }{{"+420777000111", "Winter sale started"}, {"+420602111222", "Order shipped today"}} {
		if rec := sendSMSMsg(t, r, key, m.to, m.body, nil); rec.Code != http.StatusCreated {
			t.Fatalf("send %s: %d %s", m.to, rec.Code, rec.Body)
		}
	}
	list := func(query string) ([]map[string]any, string) {
		t.Helper()
		rec := jsonRequest(t, r, "GET", "/v1/sms/messages"+query, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list %s: %d %s", query, rec.Code, rec.Body)
		}
		var out struct {
			Data       []map[string]any `json:"data"`
			NextCursor *string          `json:"next_cursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		next := ""
		if out.NextCursor != nil {
			next = *out.NextCursor
		}
		return out.Data, next
	}
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"?q=777000", 1},
		{"?q=SHIPPED", 1},
		{"?q=sales%20line", 2},
		{"?to=777000", 0},
		{"?to=%2B420777000111", 1},
	} {
		if rows, _ := list(tc.query); len(rows) != tc.want {
			t.Errorf("%s returned %d rows, want %d", tc.query, len(rows), tc.want)
		}
	}
	first, cursor := list("?limit=1")
	if len(first) != 1 || cursor == "" {
		t.Fatalf("first page: %d rows, cursor %q", len(first), cursor)
	}
	second, _ := list("?limit=1&cursor=" + cursor)
	if len(second) != 1 || second[0]["id"] == first[0]["id"] {
		t.Fatalf("second page: %v (first %v)", second, first[0])
	}

	// Inbound list gets the same partial q search while from_number stays exact.
	for _, m := range []struct{ from, body string }{{"+420777000111", "STOP"}, {"+420602111222", "Thanks for the update"}} {
		if rec := postGatewayInbound(t, r, sender.Token, m.from, m.body); rec.Code != http.StatusCreated {
			t.Fatalf("gateway inbound %s: %d %s", m.from, rec.Code, rec.Body)
		}
	}
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"?q=777000", 1},
		{"?q=update", 1},
		{"?from_number=777000", 0},
		{"?from_number=%2B420602111222", 1},
	} {
		rec := jsonRequest(t, r, "GET", "/v1/sms/inbound"+tc.query, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("inbound %s: %d %s", tc.query, rec.Code, rec.Body)
		}
		var out struct {
			Data []map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Data) != tc.want {
			t.Errorf("inbound %s returned %d rows, want %d", tc.query, len(out.Data), tc.want)
		}
	}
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

	w := smsworker.New(d.Store, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)), smsworker.WithHTTPClient(srv.Client()))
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

// TestSMSSenderIDRulesPerKind covers the per-kind from_number matrix on
// create: twilio/sns accept E.164 or a 1–11 char alphanumeric Sender ID
// ("INVICO" ✓), sns must start with a letter, twilio must contain a
// letter, android is E.164-only, http keeps the ≤32 generic allowance.
func TestSMSSenderIDRulesPerKind(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	twilioBody := func(from string) map[string]any {
		return map[string]any{
			"name": "tw-" + from, "kind": "twilio", "from_number": from,
			"credentials": map[string]any{"account_sid": "ACx", "auth_token": "tok-twilio-secret"},
		}
	}
	vonageBody := func(from string) map[string]any {
		return map[string]any{
			"name": "von-" + from, "kind": "vonage", "from_number": from,
			"credentials": map[string]any{"api_key": "vn-key", "api_secret": "vn-secret-value"},
		}
	}
	snsBody := func(from string, cfg map[string]any) map[string]any {
		if cfg == nil {
			cfg = map[string]any{"region": "eu-west-1", "sms_type": "transactional"}
		}
		return map[string]any{
			"name": "sns-" + from, "kind": "sns", "from_number": from,
			"credentials": map[string]any{"access_key_id": "AKIAEXAMPLE", "secret_access_key": "sns-secret-value"},
			"config":      cfg,
		}
	}
	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"twilio INVICO", twilioBody("INVICO"), http.StatusCreated},
		{"twilio E.164", twilioBody("+15550001111"), http.StatusCreated},
		{"twilio 12-char sender-id", twilioBody("INVICOABCDEF"), http.StatusBadRequest},
		{"twilio digits only sender-id", twilioBody("1234567"), http.StatusBadRequest},
		{"sns INVICO", snsBody("INVICO", nil), http.StatusCreated},
		{"sns E.164", snsBody("+420777123456", nil), http.StatusCreated},
		{"sns space-leading", snsBody(" INVICO", nil), http.StatusBadRequest},
		{"sns digit-leading", snsBody("1NVICO", nil), http.StatusBadRequest},
		{"sns 12-char sender-id", snsBody("INVICOABCDEF", nil), http.StatusBadRequest},
		{"sns missing region", snsBody("INVICO", map[string]any{"sms_type": "transactional"}), http.StatusBadRequest},
		{"sns bad sms_type", snsBody("INVICO", map[string]any{"region": "eu-west-1", "sms_type": "bulk"}), http.StatusBadRequest},
		{"sns bad max_price", snsBody("INVICO", map[string]any{"region": "eu-west-1", "max_price": "-1"}), http.StatusBadRequest},
		{"vonage INVICO", vonageBody("INVICO"), http.StatusCreated},
		{"vonage E.164", vonageBody("+420777123456"), http.StatusCreated},
		{"vonage 12-char sender-id", vonageBody("INVICOABCDEF"), http.StatusBadRequest},
		{"vonage digits only sender-id", vonageBody("1234567"), http.StatusBadRequest},
		{"vonage space-leading", vonageBody(" INVICO"), http.StatusBadRequest},
		{"android alphanumeric", map[string]any{"name": "and-alpha", "kind": "android", "from_number": "INVICO"}, http.StatusBadRequest},
		{"android E.164", map[string]any{"name": "and-e164", "kind": "android", "from_number": "+420777123456"}, http.StatusCreated},
		{"http short sender-id", map[string]any{
			"name": "http-id", "kind": "http", "from_number": "INVICO-GW-1234567890",
			"config":      map[string]any{"endpoint": "https://gw.example/sms"},
			"credentials": map[string]any{"api_key": "gw-key"},
		}, http.StatusCreated},
		{"http 33-char sender-id", map[string]any{
			"name": "http-long", "kind": "http", "from_number": strings.Repeat("A", 33),
			"config":      map[string]any{"endpoint": "https://gw.example/sms"},
			"credentials": map[string]any{"api_key": "gw-key"},
		}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, tc.body, nil)
			if rec.Code != tc.want {
				t.Fatalf("create: %d %s (want %d)", rec.Code, rec.Body, tc.want)
			}
			// Credentials are write-only on every path.
			if strings.Contains(rec.Body.String(), "tok-twilio-secret") || strings.Contains(rec.Body.String(), "sns-secret-value") || strings.Contains(rec.Body.String(), "vn-secret-value") {
				t.Fatalf("credentials leaked in create response: %s", rec.Body)
			}
			if tc.want == http.StatusCreated && rec.Code == http.StatusCreated {
				var out smsSenderResp
				decodeSMS(t, rec, &out)
				if !out.CredentialsSet && out.Kind != "android" {
					t.Fatalf("created sender should report credentials_set: %+v", out)
				}
				get := jsonRequest(t, r, "GET", "/v1/sms/senders/"+out.ID, key, nil, nil)
				if strings.Contains(get.Body.String(), "sns-secret-value") || strings.Contains(get.Body.String(), "AKIAEXAMPLE") || strings.Contains(get.Body.String(), "vn-secret-value") {
					t.Fatalf("credentials leaked in get response: %s", get.Body)
				}
			}
		})
	}

	// SNS without the secret key is refused even with a valid Sender ID.
	missingSecret := snsBody("INVICO", nil)
	missingSecret["credentials"] = map[string]any{"access_key_id": "AKIAEXAMPLE"}
	if rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, missingSecret, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("sns missing secret: %d %s", rec.Code, rec.Body)
	}
}

// TestSMSSenderIDPatchRules covers patch-time validation: a patched
// from_number must satisfy the kind's rules, a bad sns sms_type patch
// is refused, and a legacy (pre-rule) from_number keeps working when
// only other fields are patched — no migration of stored rows.
func TestSMSSenderIDPatchRules(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Twilio Sender ID patching.
	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "tw", "kind": "twilio", "from_number": "INVICO",
		"credentials": map[string]any{"account_sid": "ACx", "auth_token": "t"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create twilio INVICO: %d %s", rec.Code, rec.Body)
	}
	var tw smsSenderResp
	decodeSMS(t, rec, &tw)
	if rec := jsonRequest(t, r, "PATCH", "/v1/sms/senders/"+tw.ID, key, map[string]any{"from_number": "INVICOABCDEF"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch twilio to 12-char sender-id: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/sms/senders/"+tw.ID, key, map[string]any{"from_number": "BRAND2"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch twilio to BRAND2: %d %s", rec.Code, rec.Body)
	}
	var patched smsSenderResp
	decodeSMS(t, rec, &patched)
	if patched.FromNumber == nil || *patched.FromNumber != "BRAND2" {
		t.Fatalf("patched from_number = %v", patched.FromNumber)
	}

	// SNS space-leading patch is refused; a bad sms_type patch too.
	rec = jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "sns", "kind": "sns", "from_number": "INVICO",
		"credentials": map[string]any{"access_key_id": "AKIAEXAMPLE", "secret_access_key": "s"},
		"config":      map[string]any{"region": "eu-west-1"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sns INVICO: %d %s", rec.Code, rec.Body)
	}
	var sns smsSenderResp
	decodeSMS(t, rec, &sns)
	if rec := jsonRequest(t, r, "PATCH", "/v1/sms/senders/"+sns.ID, key, map[string]any{"from_number": " INVICO"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch sns space-leading: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "PATCH", "/v1/sms/senders/"+sns.ID, key, map[string]any{"config": map[string]any{"sms_type": "bulk"}}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch sns bad sms_type: %d %s", rec.Code, rec.Body)
	}
	// Credential patch merges (session token) without leaking on read.
	rec = jsonRequest(t, r, "PATCH", "/v1/sms/senders/"+sns.ID, key, map[string]any{
		"credentials": map[string]any{"session_token": "sess-secret-value"},
	}, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sess-secret-value") {
		t.Fatalf("patch sns session token: %d %s", rec.Code, rec.Body)
	}

	// Android alphanumeric patch is refused.
	android := createAndroidSender(t, r, key, nil)
	if rec := jsonRequest(t, r, "PATCH", "/v1/sms/senders/"+android.ID, key, map[string]any{"from_number": "INVICO"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch android to alphanumeric: %d %s", rec.Code, rec.Body)
	}

	// Legacy row stored before the 11-char rule (inserted directly):
	// a name-only patch still works; writing the same from_number back
	// through the API is refused by the new rule.
	legacyFrom := "INVICOABCDEF" // 12 chars
	legacy, err := d.Store.CreateSMSSender(ctx, store.SMSSender{
		ProjectID: proj.ID, Kind: "twilio", Name: "legacy", Enabled: true, FromNumber: &legacyFrom,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "PATCH", "/v1/sms/senders/"+legacy.ID, key, map[string]any{"name": "legacy-renamed"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("name-only patch on legacy sender: %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "PATCH", "/v1/sms/senders/"+legacy.ID, key, map[string]any{"from_number": legacyFrom}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch legacy sender-id back: %d %s", rec.Code, rec.Body)
	}
}

// TestSMSSenderProbeGuarded: the connection probe goes through the
// netguard-guarded client — a loopback provider base_url is refused
// unless the operator allowlists it, and admitted when allowlisted.
func TestSMSSenderProbeGuarded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`{"friendly_name":"ok"}`))
	}))
	defer srv.Close()

	probe := func(t *testing.T, allowlist string) int {
		t.Helper()
		d := deps(testdb.New(t))
		if allowlist != "" {
			g, err := netguard.New(allowlist)
			if err != nil {
				t.Fatal(err)
			}
			d.WebhookGuard = g
		}
		key := projectAndKey(t, d)
		r := New(d)
		rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
			"name": "twilio", "kind": "twilio", "from_number": "+15550001111",
			"credentials": map[string]any{"account_sid": "ACtest", "auth_token": "topsecret"},
			"config":      map[string]any{"base_url": srv.URL},
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create twilio sender: %d %s", rec.Code, rec.Body)
		}
		var sender smsSenderResp
		decodeSMS(t, rec, &sender)
		rec = jsonRequest(t, r, "POST", "/v1/sms/senders/"+sender.ID+"/test", key, nil, nil)
		return rec.Code
	}

	if code := probe(t, ""); code != http.StatusServiceUnavailable {
		t.Fatalf("loopback probe without allowlist: %d, want 503 (sms_probe_failed)", code)
	}
	if code := probe(t, "127.0.0.1"); code != http.StatusOK {
		t.Fatalf("allowlisted loopback probe: %d, want 200", code)
	}
}

func TestSMSDevicePollRechecksSuppressionAtHandoff(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, nil)
	to := "+14155550132"

	// A voice DNC row for the same number must not block SMS.
	rec := jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "voice", "address": to, "reason": "voice dnc",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create voice suppression: %d %s", rec.Code, rec.Body)
	}
	rec = sendSMSMsg(t, r, key, to, "hello", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("send: %d %s", rec.Code, rec.Body)
	}
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)

	// An SMS opt-out lands after the message was queued: the device poll
	// must mark it suppressed and never hand it to the phone.
	rec = jsonRequest(t, r, "POST", "/v1/suppressions", key, map[string]any{
		"type": "sms", "address": to, "reason": "STOP",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sms suppression: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms-gateway/poll", sender.Token, map[string]any{"timeout_seconds": 0}, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("poll suppressed: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/sms/messages/"+msg.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get message: %d %s", rec.Code, rec.Body)
	}
	decodeSMS(t, rec, &msg)
	if msg.Status != "suppressed" {
		t.Fatalf("message status=%q, want suppressed", msg.Status)
	}
}
