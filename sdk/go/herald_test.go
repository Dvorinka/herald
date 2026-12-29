package herald

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSendEmailSendsIdempotencyKeyAndAuth(t *testing.T) {
	var gotKey, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("Idempotency-Key")
		gotAuth = r.Header.Get("Authorization")
		var req SendEmailRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Subject != "hi" {
			t.Errorf("subject = %q", req.Subject)
		}
		if req.MessageID != "<inv-1@example.org>" {
			t.Errorf("message_id = %q", req.MessageID)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"em_1","status":"queued","message_id":"<inv-1@example.org>"}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "hk_test_x")
	out, err := c.SendEmail(context.Background(), SendEmailRequest{
		From: "a@b.co", To: []string{"c@d.co"}, Subject: "hi", Text: "x", MessageID: "<inv-1@example.org>",
	}, "k-1")
	if err != nil {
		t.Fatal(err)
	}
	if out.ID != "em_1" || out.MessageID != "<inv-1@example.org>" {
		t.Errorf("response = %#v", out)
	}
	if gotKey != "k-1" {
		t.Errorf("Idempotency-Key = %q", gotKey)
	}
	if gotAuth != "Bearer hk_test_x" {
		t.Errorf("Authorization = %q", gotAuth)
	}
}

func TestErrorShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"nope","request_id":"req_1"}}`))
	}))
	defer srv.Close()
	_, err := New(srv.URL, "k").GetEmail(context.Background(), "em_nope")
	e, ok := err.(*Error)
	if !ok || e.Code != "not_found" || e.Status != 404 || e.RequestID != "req_1" {
		t.Fatalf("err = %#v", err)
	}
}

type recorded struct {
	method, path, query, project, idem, body string
}

func TestResourceMethods(t *testing.T) {
	var recs []recorded
	mux := http.NewServeMux()
	handle := func(method, pattern, resp string) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			b := make([]byte, 0)
			buf := make([]byte, 4096)
			// record body best-effort
			for {
				n, err := r.Body.Read(buf)
				b = append(b, buf[:n]...)
				if err != nil {
					break
				}
			}
			recs = append(recs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Herald-Project"), r.Header.Get("Idempotency-Key"), string(b)})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(resp))
		})
	}
	_ = handle
	// Single catch-all: assert on recorded method+path afterwards.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b []byte
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			b = append(b, buf[:n]...)
			if err != nil {
				break
			}
		}
		recs = append(recs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Herald-Project"), r.Header.Get("Idempotency-Key"), string(b)})
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/inbound/in_1/raw":
			_, _ = w.Write([]byte("From: a@b.co\r\n\r\nhello"))
		case r.URL.Path == "/v1/search":
			_, _ = w.Write([]byte(`{"emails":[],"inbound":[],"suppressions":[],"domains":[]}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/v1/emails" || r.URL.Path == "/v1/contacts" || r.URL.Path == "/v1/sms/messages"):
			_, _ = w.Write([]byte(`{"data":[],"next_cursor":"cur_x"}`))
		default:
			_, _ = w.Write([]byte(`{"id":"x_1","status":"ok","data":[],"next_cursor":null}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := NewWithOptions(srv.URL, "hk_test_x", WithProject("acme"))
	calls := []struct {
		method, path string
		fn           func() error
	}{
		{"POST", "/v1/emails/em_1/cancel", func() error { _, e := c.CancelEmail(ctx, "em_1"); return e }},
		{"POST", "/v1/emails/em_1/resend", func() error { _, e := c.ResendEmail(ctx, "em_1"); return e }},
		{"POST", "/v1/emails/batch", func() error {
			_, e := c.BatchSend(ctx, []BatchEmailItem{{SendEmailRequest: SendEmailRequest{From: "a@b.co", To: []string{"c@d.co"}, Text: "x"}, IdempotencyKey: "batch-k1"}})
			return e
		}},
		{"GET", "/v1/inbound-sources", func() error { _, e := c.ListInboundSources(ctx); return e }},
		{"GET", "/v1/inbound-sources/src_1", func() error { _, e := c.GetInboundSource(ctx, "src_1"); return e }},
		{"POST", "/v1/inbound-sources", func() error { _, e := c.CreateInboundSource(ctx, map[string]any{}); return e }},
		{"PATCH", "/v1/inbound-sources/src_1", func() error { _, e := c.UpdateInboundSource(ctx, "src_1", map[string]any{}); return e }},
		{"DELETE", "/v1/inbound-sources/src_1", func() error { return c.DeleteInboundSource(ctx, "src_1") }},
		{"POST", "/v1/inbound-sources/src_1/rotate-token", func() error { _, e := c.RotateInboundSourceToken(ctx, "src_1"); return e }},
		{"POST", "/v1/inbound-sources/src_1/test", func() error { _, e := c.TestInboundSource(ctx, "src_1"); return e }},
		{"GET", "/v1/emails/em_1/attachments/0", func() error { _, e := c.GetEmailAttachment(ctx, "em_1", 0); return e }},
		{"GET", "/v1/inbound", func() error { _, e := c.ListInbound(ctx, url.Values{"limit": {"5"}}); return e }},
		{"GET", "/v1/inbound/in_1", func() error { _, e := c.GetInbound(ctx, "in_1"); return e }},
		{"POST", "/v1/inbound/in_1/reprocess", func() error { _, e := c.ReprocessInbound(ctx, "in_1"); return e }},
		{"GET", "/v1/inbound-addresses", func() error { _, e := c.ListInboundAddresses(ctx); return e }},
		{"GET", "/v1/inbound-addresses/in_a_1", func() error { _, e := c.GetInboundAddress(ctx, "in_a_1"); return e }},
		{"POST", "/v1/inbound-addresses", func() error {
			ttl := 3600
			_, e := c.CreateInboundAddress(ctx, CreateInboundAddressRequest{Domain: "in.acme.test", ExpiresIn: &ttl})
			return e
		}},
		{"DELETE", "/v1/inbound-addresses/in_a_1", func() error { return c.DeleteInboundAddress(ctx, "in_a_1") }},
		{"GET", "/v1/domains", func() error { _, e := c.ListDomains(ctx); return e }},
		{"POST", "/v1/domains", func() error { _, e := c.CreateDomain(ctx, CreateDomainRequest{Name: "mail.acme.test"}); return e }},
		{"GET", "/v1/domains/d_1/records", func() error { _, e := c.GetDomainRecords(ctx, "d_1"); return e }},
		{"POST", "/v1/domains/d_1/verify", func() error { _, e := c.VerifyDomain(ctx, "d_1"); return e }},
		{"GET", "/v1/domains/d_1/health-history", func() error { _, e := c.GetDomainHealthHistory(ctx, "d_1", nil); return e }},
		{"GET", "/v1/suppressions", func() error { _, e := c.ListSuppressions(ctx, nil); return e }},
		{"POST", "/v1/suppressions", func() error {
			_, e := c.CreateSuppression(ctx, CreateSuppressionRequest{Reason: "manual block"})
			return e
		}},
		{"DELETE", "/v1/suppressions/s_1", func() error { return c.DeleteSuppression(ctx, "s_1") }},
		{"GET", "/v1/webhook-endpoints", func() error { _, e := c.ListWebhooks(ctx); return e }},
		{"POST", "/v1/webhook-endpoints", func() error {
			_, e := c.CreateWebhook(ctx, CreateWebhookEndpointRequest{URL: "https://x.test/h", Events: []string{"email.sent"}})
			return e
		}},
		{"DELETE", "/v1/webhook-endpoints/we_1", func() error { return c.DeleteWebhook(ctx, "we_1") }},
		{"GET", "/v1/webhook-endpoints/we_1/deliveries", func() error { _, e := c.ListWebhookDeliveries(ctx, "we_1", nil); return e }},
		{"POST", "/v1/webhook-deliveries/wd_1/replay", func() error { _, e := c.ReplayWebhookDelivery(ctx, "wd_1"); return e }},
		{"GET", "/v1/templates", func() error { _, e := c.ListTemplates(ctx); return e }},
		{"POST", "/v1/templates", func() error {
			_, e := c.CreateTemplate(ctx, CreateTemplateRequest{Name: "hi", Subject: "Hi"})
			return e
		}},
		{"POST", "/v1/templates/t_1/preview", func() error { _, e := c.PreviewTemplate(ctx, "t_1", PreviewTemplateRequest{}); return e }},
		{"GET", "/v1/contacts", func() error { _, e := c.ListContacts(ctx, nil); return e }},
		{"POST", "/v1/contacts", func() error { _, e := c.CreateContact(ctx, CreateContactRequest{EmailAddress: "a@b.co"}); return e }},
		{"DELETE", "/v1/contacts/c_1", func() error { return c.DeleteContact(ctx, "c_1") }},
		{"GET", "/v1/broadcasts", func() error { _, e := c.ListBroadcasts(ctx); return e }},
		{"GET", "/v1/broadcasts/b_1", func() error { _, e := c.GetBroadcast(ctx, "b_1"); return e }},
		{"POST", "/v1/broadcasts", func() error { _, e := c.CreateBroadcast(ctx, CreateBroadcastRequest{Name: "n"}); return e }},
		{"PATCH", "/v1/broadcasts/b_1", func() error { _, e := c.UpdateBroadcast(ctx, "b_1", UpdateBroadcastRequest{"topic_id": nil}); return e }},
		{"GET", "/v1/broadcasts/b_1/preflight", func() error { _, e := c.PreflightBroadcast(ctx, "b_1"); return e }},
		{"GET", "/v1/broadcasts/b_1/insights", func() error { _, e := c.GetBroadcastInsights(ctx, "b_1"); return e }},
		{"POST", "/v1/broadcasts/b_1/test", func() error { _, e := c.TestBroadcast(ctx, "b_1", []string{"a@b.co"}); return e }},
		{"POST", "/v1/broadcasts/b_1/start", func() error { _, e := c.StartBroadcast(ctx, "b_1"); return e }},
		{"POST", "/v1/broadcasts/b_1/pause", func() error { _, e := c.PauseBroadcast(ctx, "b_1"); return e }},
		{"POST", "/v1/broadcasts/b_1/resume", func() error { _, e := c.ResumeBroadcast(ctx, "b_1"); return e }},
		{"POST", "/v1/broadcasts/b_1/cancel", func() error { _, e := c.CancelBroadcast(ctx, "b_1"); return e }},
		{"GET", "/v1/settings/campaigns", func() error { _, e := c.GetCampaignSettings(ctx); return e }},
		{"PATCH", "/v1/settings/campaigns", func() error { _, e := c.UpdateCampaignSettings(ctx, CampaignSettingsUpdate{}); return e }},
		{"GET", "/v1/settings/usage-limits", func() error { _, e := c.GetUsageLimits(ctx); return e }},
		{"PATCH", "/v1/settings/usage-limits", func() error { _, e := c.UpdateUsageLimits(ctx, UsageLimitsUpdate{}); return e }},
		{"GET", "/v1/settings/retention", func() error { _, e := c.GetRetentionSettings(ctx); return e }},
		{"PATCH", "/v1/settings/retention", func() error { _, e := c.UpdateRetentionSettings(ctx, RetentionSettingsUpdate{}); return e }},
		{"GET", "/v1/settings/alert-thresholds", func() error { _, e := c.GetAlertThresholds(ctx); return e }},
		{"PATCH", "/v1/settings/alert-thresholds", func() error { _, e := c.UpdateAlertThresholds(ctx, AlertThresholdsUpdate{}); return e }},
		{"GET", "/v1/stats", func() error { _, e := c.GetStats(ctx, url.Values{"range": {"24h"}}); return e }},
		{"GET", "/v1/search", func() error { _, e := c.Search(ctx, "acme"); return e }},
		{"GET", "/v1/audit-log", func() error { _, e := c.GetAuditLog(ctx, nil); return e }},
		{"GET", "/v1/providers", func() error { _, e := c.ListProviders(ctx); return e }},
		{"POST", "/v1/sms/messages", func() error { _, e := c.SendSMS(ctx, SendSMSRequest{To: "+1000", Body: "hi"}, "sms-k1"); return e }},
		{"GET", "/v1/sms/messages", func() error { _, e := c.ListSMS(ctx, nil); return e }},
		{"GET", "/v1/sms/inbound", func() error { _, e := c.ListSMSInbound(ctx, nil); return e }},
		{"POST", "/v1/push/messages", func() error {
			_, e := c.SendPush(ctx, SendPushRequest{SubscriptionID: "ps_1", Title: "t", Body: "b"}, "")
			return e
		}},
		{"GET", "/v1/push/messages", func() error { _, e := c.ListPush(ctx, nil); return e }},
	}
	for _, tc := range calls {
		before := len(recs)
		if err := tc.fn(); err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		if len(recs) != before+1 {
			t.Fatalf("%s %s: recorded %d requests, want 1", tc.method, tc.path, len(recs)-before)
		}
		r := recs[before]
		if r.method != tc.method || r.path != tc.path {
			t.Errorf("request = %s %s, want %s %s", r.method, r.path, tc.method, tc.path)
		}
		if r.project != "acme" {
			t.Errorf("%s %s: Herald-Project = %q, want acme", tc.method, tc.path, r.project)
		}
	}
	// Raw inbound bytes + cursor pagination.
	raw, err := c.GetInboundRaw(ctx, "in_1")
	if err != nil || string(raw) != "From: a@b.co\r\n\r\nhello" {
		t.Fatalf("raw = %q err=%v", raw, err)
	}
	list, err := c.ListEmails(ctx, url.Values{"cursor": {"cur_0"}})
	if err != nil || list.NextCursor == nil || *list.NextCursor != "cur_x" {
		t.Fatalf("list cursor = %+v err=%v", list, err)
	}
	// SMS idempotency header was recorded on the SendSMS call.
	found := false
	for _, r := range recs {
		if r.path == "/v1/sms/messages" && r.method == "POST" && r.idem == "sms-k1" {
			found = true
		}
	}
	if !found {
		t.Errorf("SendSMS Idempotency-Key header not sent: %+v", recs)
	}
	// Batch per-item idempotency_key serialized in the body.
	foundBatch := false
	for _, r := range recs {
		if r.path == "/v1/emails/batch" && r.method == "POST" && strings.Contains(r.body, `"idempotency_key":"batch-k1"`) {
			foundBatch = true
		}
	}
	if !foundBatch {
		t.Errorf("BatchSend per-item idempotency_key not serialized: %+v", recs)
	}
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, fmt.Errorf("body read failed") }
func (failingBody) Close() error             { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGetInboundRawReturnsReadError(t *testing.T) {
	c := New("http://herald.test", "hk_test_x")
	c.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: failingBody{}, Header: make(http.Header)}, nil
	})}
	if _, err := c.GetInboundRaw(context.Background(), "in_1"); err == nil {
		t.Fatal("want error from failing body, got nil")
	}
}

func TestDomainRecordsAndWebhookSecretDecode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/records"), strings.HasSuffix(r.URL.Path, "/verify"):
			_, _ = w.Write([]byte(`{"domain":{"id":"d_1","name":"mail.acme.test","status":"verified"},"records":[],"instructions":[]}`))
		case r.URL.Path == "/v1/webhook-endpoints" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"we_1","url":"https://x.test/h","events":["email.sent"],"status":"enabled","secret":"whsec_created"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "hk_test_x")
	ctx := context.Background()
	recs, err := c.GetDomainRecords(ctx, "d_1")
	if err != nil || recs.Domain.ID != "d_1" || recs.Domain.Name != "mail.acme.test" {
		t.Fatalf("records = %+v err=%v", recs, err)
	}
	ver, err := c.VerifyDomain(ctx, "d_1")
	if err != nil || ver.Domain.Status != "verified" {
		t.Fatalf("verify = %+v err=%v", ver, err)
	}
	wh, err := c.CreateWebhook(ctx, CreateWebhookEndpointRequest{URL: "https://x.test/h", Events: []string{"email.sent"}})
	if err != nil || wh.Secret != "whsec_created" || wh.ID != "we_1" {
		t.Fatalf("webhook = %+v err=%v", wh, err)
	}
}

func signForTest(secret, id, ts string, body []byte) string {
	key, _ := base64.StdEncoding.DecodeString(secret[len("whsec_"):])
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(fmt.Sprintf("%s.%s.", id, ts)))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestVerifyWebhookSignature(t *testing.T) {
	secret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	other := "whsec_" + base64.StdEncoding.EncodeToString([]byte("abcdefghijklmnopqrstuvwxyzabcdef"))
	id := "msg_1"
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	body := []byte(`{"type":"email.sent"}`)
	good := signForTest(secret, id, ts, body)
	rotated := signForTest(other, id, ts, body) + " " + good
	if err := VerifyWebhookSignature(secret, id, ts, body, good, 5*time.Minute); err != nil {
		t.Errorf("valid: %v", err)
	}
	if err := VerifyWebhookSignature(secret, id, ts, body, rotated, 5*time.Minute); err != nil {
		t.Errorf("rotated multi-sig: %v", err)
	}
	if err := VerifyWebhookSignature(secret, id, ts, []byte(`{"type":"tampered"}`), good, 5*time.Minute); err == nil {
		t.Error("tampered body accepted")
	}
	if err := VerifyWebhookSignature(other, id, ts, body, good, 5*time.Minute); err == nil {
		t.Error("wrong secret accepted")
	}
	old := strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)
	oldSig := signForTest(secret, id, old, body)
	if err := VerifyWebhookSignature(secret, id, old, body, oldSig, 5*time.Minute); err == nil {
		t.Error("expired timestamp accepted")
	}
}

func TestEmailDetailHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":"em_1","headers":[{"name":"X-Label","value":"receipt"}],"tags":{"group":"a"},"message_id":"<receipt@example.org>"}`)
	}))
	defer srv.Close()
	got, err := NewWithOptions(srv.URL, "hk_test_x").GetEmail(context.Background(), "em_1")
	if err != nil || len(got.Headers) != 1 || got.Headers[0].Value != "receipt" || got.Tags["group"] != "a" || got.MessageID != "<receipt@example.org>" {
		t.Fatalf("email=%+v err=%v", got, err)
	}
}

func TestInboundDomainAndWebhookParity(t *testing.T) {
	wantBytes := []byte{0x25, 0x50, 0x44, 0x46, 0x00, 0xff}
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/inbound/in_1":
			fmt.Fprint(w, `{"id":"in_1","status":"stored","source":"smtp","from":"a@b.co","to":["in@example.org"],"recipients":["in@example.org"],"subject":"hi","size_bytes":42,"message_id":"<m1@b.co>","sha256":"abc","text":"body","raw_present":true}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/inbound/in_1/attachments/1.2":
			_, _ = w.Write(wantBytes)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/domains/dom_1/health-history":
			fmt.Fprint(w, `{"data":[{"id":"hc_1","domain_id":"dom_1","records_found":null,"records_required":2,"dns_drift":false,"blocklisted":["dbl.spamhaus.org"]}],"next_cursor":null}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/domains/dom_1":
			fmt.Fprint(w, `{"id":"dom_1","name":"in.example.org","status":"verified"}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/domains/dom_1":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/webhook-endpoints/we_1":
			fmt.Fprint(w, `{"id":"we_1","url":"https://x.test/h","description":"prod","events":["inbound.received"],"inbound_include":["parsed"],"status":"enabled"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/webhook-endpoints/we_1/rotate-secret":
			fmt.Fprint(w, `{"secret":"whsec_rotated"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "hk_test_x")
	ctx := context.Background()
	in, err := c.GetInbound(ctx, "in_1")
	if err != nil || in.Source != "smtp" || in.MessageID != "<m1@b.co>" || in.SHA256 != "abc" || in.Text != "body" || !in.RawPresent {
		t.Fatalf("inbound = %+v err=%v", in, err)
	}
	att, err := c.GetInboundAttachment(ctx, "in_1", "1.2")
	if err != nil || string(att) != string(wantBytes) {
		t.Fatalf("att = %x err=%v", att, err)
	}
	hc, err := c.GetDomainHealthHistory(ctx, "dom_1", nil)
	if err != nil || len(hc.Data) != 1 || hc.Data[0].RecordsFound != nil || len(hc.Data[0].Blocklisted) != 1 || hc.Data[0].Blocklisted[0] != "dbl.spamhaus.org" {
		t.Fatalf("health = %+v err=%v", hc, err)
	}
	mode := "testing"
	if _, err := c.UpdateDomain(ctx, "dom_1", UpdateDomainRequest{MTASTSMode: &mode}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteDomain(ctx, "dom_1"); err != nil {
		t.Fatal(err)
	}
	desc := "prod"
	wh, err := c.UpdateWebhook(ctx, "we_1", UpdateWebhookEndpointRequest{Description: &desc})
	if err != nil || wh.Description != "prod" || len(wh.InboundInclude) != 1 || wh.InboundInclude[0] != "parsed" {
		t.Fatalf("wh = %+v err=%v", wh, err)
	}
	rot, err := c.RotateWebhookSecret(ctx, "we_1")
	if err != nil || rot.Secret != "whsec_rotated" {
		t.Fatalf("rot = %+v err=%v", rot, err)
	}
	if len(seen) != 7 {
		t.Fatalf("seen = %v", seen)
	}
}
