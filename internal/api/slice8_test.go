package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSlice8SNSInboundSMS(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	signer := newSNSTestSigner(t)
	confirmed := []string{}
	d.FeedbackHTTPClient = &http.Client{Transport: snsRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.String(), "ConfirmSubscription") {
			confirmed = append(confirmed, r.URL.String())
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(signer.certPEM)), Header: make(http.Header)}, nil
	})}
	r := New(d)
	ctx := context.Background()

	proj, _, _, err := d.Store.CreateProject(ctx, "sns-sms", "SNS SMS", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	snd, err := d.Store.CreateSMSSender(ctx, store.SMSSender{
		ProjectID:  proj.ID,
		Kind:       "sns",
		Name:       "aws-sns",
		Enabled:    true,
		ConfigJSON: json.RawMessage(`{"topic_arn":"arn:aws:sns:eu-west-1:123456789012:inbound-sms"}`),
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/sms-gateway/sns/" + snd.ID

	postSNS := func(env map[string]string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(env)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Invalid signature rejected with 403.
	badEnv := map[string]string{
		"Type":             "Notification",
		"MessageId":        "msg-bad",
		"TopicArn":         "arn:aws:sns:eu-west-1:123456789012:inbound-sms",
		"Message":          `{"originationNumber":"+420777000111","messageBody":"hello"}`,
		"Timestamp":        "2027-01-01T00:00:00.000Z",
		"SignatureVersion": "1",
		"SigningCertURL":   "https://sns.eu-west-1.amazonaws.com/SimpleNotificationService-test.pem",
		"Signature":        "dGhpcyBpcyBub3QgYSB2YWxpZCBzaWc=",
	}
	if rec := postSNS(badEnv); rec.Code != http.StatusForbidden {
		t.Fatalf("bad sig status=%d body=%s", rec.Code, rec.Body)
	}

	// 2. TopicArn mismatch rejected with 403.
	wrongTopic := signer.signSNS(t, map[string]string{
		"Type":      "Notification",
		"MessageId": "msg-wrong",
		"TopicArn":  "arn:aws:sns:eu-west-1:123456789012:other-topic",
		"Message":   `{"originationNumber":"+420777000111","messageBody":"hello"}`,
		"Timestamp": "2027-01-01T00:00:00.000Z",
	})
	if rec := postSNS(wrongTopic); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong topic status=%d body=%s", rec.Code, rec.Body)
	}

	// 3. SubscriptionConfirmation confirmed via mock client.
	subEnv := signer.signSNS(t, map[string]string{
		"Type":         "SubscriptionConfirmation",
		"MessageId":    "msg-sub",
		"TopicArn":     "arn:aws:sns:eu-west-1:123456789012:inbound-sms",
		"Token":        "tok123",
		"Message":      "You have chosen to subscribe to the topic.",
		"SubscribeURL": "https://sns.eu-west-1.amazonaws.com/?Action=ConfirmSubscription&Token=tok123",
		"Timestamp":    "2027-01-01T00:00:00.000Z",
	})
	if rec := postSNS(subEnv); rec.Code != http.StatusOK || len(confirmed) != 1 {
		t.Fatalf("sub confirm status=%d confirmed=%d body=%s", rec.Code, len(confirmed), rec.Body)
	}

	// 4. Inbound STOP persists message and creates SMS suppression before 200.
	msgEnv := signer.signSNS(t, map[string]string{
		"Type":      "Notification",
		"MessageId": "msg-stop",
		"TopicArn":  "arn:aws:sns:eu-west-1:123456789012:inbound-sms",
		"Message":   `{"originationNumber":"+420777000111","destinationNumber":"+420777000999","messageBody":"STOP","inboundMessageId":"aws-in-1"}`,
		"Timestamp": "2027-01-01T00:00:01.000Z",
	})
	rec := postSNS(msgEnv)
	if rec.Code != http.StatusOK {
		t.Fatalf("inbound stop status=%d body=%s", rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["action"] != "opt_out" || out["id"] == "" {
		t.Fatalf("unexpected inbound response: %v", out)
	}
	sup, err := d.Store.SuppressedAddressesForChannel(ctx, proj.ID, "sms", []string{"+420777000111"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sup) == 0 {
		t.Fatal("expected STOP inbound SMS to create suppression before 200")
	}
}

func TestSlice8WebhookFormatsAndCustomHeaders(t *testing.T) {
	pool := testdb.New(t)
	g, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	d := deps(pool)
	d.WebhookGuard = g
	r := New(d)
	ctx := context.Background()

	_, _, rawKey, err := d.Store.CreateProject(ctx, "wh-conn", "WH Connectors", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Authorization": "Bearer " + rawKey}

	// Reserved header rejected.
	rec, _, _ := doJSON(t, r, http.MethodPost, "/v1/webhook-endpoints", `{"url":"`+srv.URL+`/herald","events":["email.*"],"payload_format":"slack","custom_headers":{"Webhook-Signature":"bad"}}`, hdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("reserved header status=%d body=%s", rec.Code, rec.Body)
	}

	// Invalid payload_format rejected.
	rec, _, _ = doJSON(t, r, http.MethodPost, "/v1/webhook-endpoints", `{"url":"`+srv.URL+`/herald","events":["email.*"],"payload_format":"xml"}`, hdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid format status=%d body=%s", rec.Code, rec.Body)
	}

	// Create with format + custom headers; secret values must never appear in response.
	rec, created, _ := doJSON(t, r, http.MethodPost, "/v1/webhook-endpoints", `{"url":"`+srv.URL+`/slack","events":["email.*"],"payload_format":"slack","custom_headers":{"X-Api-Key":"super-secret-value","Authorization":"Bearer tok-xyz"}}`, hdr)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "super-secret-value") || strings.Contains(rec.Body.String(), "tok-xyz") {
		t.Fatalf("create response leaked custom header value: %s", rec.Body)
	}
	if created["payload_format"] != "slack" {
		t.Fatalf("payload_format=%v want slack", created["payload_format"])
	}
	id, _ := created["id"].(string)

	// GET returns sorted names, no values.
	rec, got, _ := doJSON(t, r, http.MethodGet, "/v1/webhook-endpoints/"+id, "", hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", rec.Code, rec.Body)
	}
	names, _ := got["custom_header_names"].([]any)
	if len(names) != 2 || names[0] != "Authorization" || names[1] != "X-Api-Key" {
		t.Fatalf("custom_header_names=%v want [Authorization X-Api-Key]", names)
	}

	// PATCH format only leaves custom headers intact.
	rec, updated, _ := doJSON(t, r, http.MethodPatch, "/v1/webhook-endpoints/"+id, `{"payload_format":"pagerduty"}`, hdr)
	if rec.Code != http.StatusOK || updated["payload_format"] != "pagerduty" {
		t.Fatalf("patch format status=%d body=%s", rec.Code, rec.Body)
	}
	if names, _ = updated["custom_header_names"].([]any); len(names) != 2 {
		t.Fatalf("patch format wiped custom headers: %v", names)
	}

	// PATCH empty custom_headers clears stored headers.
	rec, cleared, _ := doJSON(t, r, http.MethodPatch, "/v1/webhook-endpoints/"+id, `{"custom_headers":{}}`, hdr)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear headers status=%d body=%s", rec.Code, rec.Body)
	}
	if names, _ = cleared["custom_header_names"].([]any); len(names) != 0 {
		t.Fatalf("expected cleared custom headers, got %v", names)
	}
}
