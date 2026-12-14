package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type smsInboundResp struct {
	ID                string   `json:"id"`
	SenderID          *string  `json:"sender_id"`
	FromNumber        string   `json:"from_number"`
	ToNumber          *string  `json:"to_number"`
	Body              string   `json:"body"`
	MediaURLs         []string `json:"media_urls"`
	Keyword           *string  `json:"keyword"`
	Action            string   `json:"action"`
	SuppressionID     *string  `json:"suppression_id"`
	ProviderMessageID *string  `json:"provider_message_id"`
}

func postGatewayInbound(t *testing.T, r http.Handler, token, from, body string) *httptest.ResponseRecorder {
	t.Helper()
	return jsonRequest(t, r, "POST", "/v1/sms-gateway/inbound", token, map[string]any{
		"from_number": from, "body": body,
	}, nil)
}

func decodeInbound(t *testing.T, rec *httptest.ResponseRecorder) smsInboundResp {
	t.Helper()
	var out smsInboundResp
	decodeSMS(t, rec, &out)
	return out
}

func TestSMSKeywordFor(t *testing.T) {
	cases := []struct {
		body, keyword, action string
	}{
		{"STOP", "STOP", "opt_out"},
		{"stop", "STOP", "opt_out"},
		{"Stop.", "STOP", "opt_out"},
		{"  STOP  ", "STOP", "opt_out"},
		{"stop!", "STOP", "opt_out"},
		{"STOPALL", "STOPALL", "opt_out"},
		{"unsubscribe", "UNSUBSCRIBE", "opt_out"},
		{"Cancel", "CANCEL", "opt_out"},
		{"END", "END", "opt_out"},
		{"quit,", "QUIT", "opt_out"},
		{"START", "START", "opt_in"},
		{"unstop", "UNSTOP", "opt_in"},
		{"YES", "YES", "opt_in"},
		{"subscribe.", "SUBSCRIBE", "opt_in"},
		// First-token rule: a keyword later in the sentence does not count.
		{"please STOP calling", "", "ignored"},
		{"say STOP", "", "ignored"},
		{"hello there", "", "ignored"},
		{"", "", "ignored"},
		{"STOPPED", "", "ignored"},
	}
	for _, tc := range cases {
		kw, act := store.SMSKeywordFor(tc.body)
		if kw != tc.keyword || act != tc.action {
			t.Errorf("SMSKeywordFor(%q) = %q/%s, want %q/%s", tc.body, kw, act, tc.keyword, tc.action)
		}
	}
}

func TestSMSInboundGatewayOptOutAndOptIn(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, nil)

	// STOP creates a suppression, an event, and blocks later sends.
	rec := postGatewayInbound(t, r, sender.Token, "+14155550101", "STOP")
	if rec.Code != http.StatusCreated {
		t.Fatalf("gateway inbound STOP: %d %s", rec.Code, rec.Body)
	}
	first := decodeInbound(t, rec)
	if first.Action != "opt_out" || first.Keyword == nil || *first.Keyword != "STOP" {
		t.Fatalf("STOP row: %+v", first)
	}
	if first.SuppressionID == nil || first.SenderID == nil || *first.SenderID != sender.ID {
		t.Fatalf("STOP row links: %+v", first)
	}
	var supType, supReason string
	proj, err := d.Store.ProjectBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.DB.QueryRow(ctx, `SELECT type, reason FROM suppressions WHERE project_id = $1 AND address = '+14155550101'`, proj.ID).Scan(&supType, &supReason); err != nil {
		t.Fatalf("suppression after STOP: %v", err)
	}
	if supType != "sms" || !strings.Contains(supReason, "STOP") {
		t.Fatalf("suppression type=%q reason=%q", supType, supReason)
	}
	var optedOut int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'sms.opted_out' AND subject_type = 'sms_inbound'`, first.ID).Scan(&optedOut); err != nil {
		t.Fatal(err)
	}
	if optedOut != 1 {
		t.Fatalf("sms.opted_out events = %d, want 1", optedOut)
	}
	// A later send to the opted-out number is suppressed at queue time.
	rec = sendSMSMsg(t, r, key, "+14155550101", "hello again", nil)
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)
	if rec.Code != http.StatusCreated || msg.Status != "suppressed" {
		t.Fatalf("send after STOP: %d %+v", rec.Code, msg)
	}

	// Normalization variants (case, surrounding space, trailing punctuation).
	for i, tc := range []struct{ from, body, kw string }{
		{"+14155550102", "stop.", "STOP"},
		{"+14155550103", "  Stop  ", "STOP"},
		{"+14155550104", "STOPALL now please", "STOPALL"},
	} {
		_ = i
		rec = postGatewayInbound(t, r, sender.Token, tc.from, tc.body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("inbound %q: %d %s", tc.body, rec.Code, rec.Body)
		}
		row := decodeInbound(t, rec)
		if row.Action != "opt_out" || row.Keyword == nil || *row.Keyword != tc.kw {
			t.Fatalf("inbound %q row: %+v", tc.body, row)
		}
	}

	// First-token rule: STOP mid-sentence is stored only, no suppression.
	rec = postGatewayInbound(t, r, sender.Token, "+14155550105", "please STOP calling")
	row := decodeInbound(t, rec)
	if row.Action != "ignored" || row.Keyword != nil || row.SuppressionID != nil {
		t.Fatalf("mid-sentence STOP row: %+v", row)
	}
	var n int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE project_id = $1 AND address = '+14155550105'`, proj.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("suppressions for mid-sentence STOP = %d, want 0", n)
	}

	// START opts back in: suppression removed, event emitted, sends queue.
	rec = postGatewayInbound(t, r, sender.Token, "+14155550101", "START")
	if rec.Code != http.StatusCreated {
		t.Fatalf("gateway inbound START: %d %s", rec.Code, rec.Body)
	}
	row = decodeInbound(t, rec)
	if row.Action != "opt_in" || row.Keyword == nil || *row.Keyword != "START" {
		t.Fatalf("START row: %+v", row)
	}
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE project_id = $1 AND address = '+14155550101'`, proj.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("suppressions after START = %d, want 0", n)
	}
	var optedIn int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND type = 'sms.opted_in'`, row.ID).Scan(&optedIn); err != nil {
		t.Fatal(err)
	}
	if optedIn != 1 {
		t.Fatalf("sms.opted_in events = %d, want 1", optedIn)
	}
	rec = sendSMSMsg(t, r, key, "+14155550101", "welcome back", nil)
	decodeSMS(t, rec, &msg)
	if rec.Code != http.StatusCreated || msg.Status != "queued" {
		t.Fatalf("send after START: %d %+v", rec.Code, msg)
	}

	// Wrong device token: 404, nothing stored.
	rec = postGatewayInbound(t, r, sender.Token+"x", "+14155550109", "STOP")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("wrong token inbound: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM sms_inbound_messages WHERE from_number = '+14155550109'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("rows stored under wrong token = %d, want 0", n)
	}

	// Read side: list filter + get one + unknown id.
	rec = jsonRequest(t, r, "GET", "/v1/sms/inbound?action=opt_out&limit=50", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list inbound: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []smsInboundResp `json:"data"`
	}
	decodeSMS(t, rec, &list)
	if len(list.Data) != 4 {
		t.Fatalf("opt_out rows = %d, want 4 (%s)", len(list.Data), rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/sms/inbound/"+first.ID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get inbound: %d %s", rec.Code, rec.Body)
	}
	if got := decodeInbound(t, rec); got.ID != first.ID {
		t.Fatalf("get inbound row = %+v, want %s", got, first.ID)
	}
	rec = jsonRequest(t, r, "GET", "/v1/sms/inbound/smsin_nope1234", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get unknown inbound: %d %s", rec.Code, rec.Body)
	}
}

func twilioFormSignature(authToken, fullURL string, params url.Values) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(fullURL)
	for _, k := range keys {
		for _, v := range params[k] {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func postTwilioInbound(t *testing.T, r http.Handler, senderID, sig string, params url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/twilio/"+senderID, strings.NewReader(params.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if sig != "" {
		req.Header.Set("X-Twilio-Signature", sig)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func createTwilioSender(t *testing.T, r http.Handler, key, authToken string) smsSenderResp {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "twilio", "kind": "twilio", "from_number": "+15550001111",
		"credentials": map[string]any{"account_sid": "ACtest", "auth_token": authToken},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create twilio sender: %d %s", rec.Code, rec.Body)
	}
	var out smsSenderResp
	decodeSMS(t, rec, &out)
	return out
}

func TestSMSTwilioInboundSignature(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createTwilioSender(t, r, key, "topsecret")

	params := url.Values{}
	params.Set("From", "+14155550120")
	params.Set("To", "+15550001111")
	params.Set("Body", "STOP")
	params.Set("MessageSid", "SM123abc")
	fullURL := "http://example.com/v1/sms-gateway/twilio/" + sender.ID
	sig := twilioFormSignature("topsecret", fullURL, params)

	// Bad signature and missing signature: 401, nothing stored.
	for _, bad := range []string{twilioFormSignature("wrongtoken", fullURL, params), ""} {
		rec := postTwilioInbound(t, r, sender.ID, bad, params)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("bad twilio signature %q: %d %s", bad, rec.Code, rec.Body)
		}
	}
	proj, err := d.Store.ProjectBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM sms_inbound_messages WHERE project_id = $1`, proj.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("rows stored under bad signatures = %d, want 0", n)
	}

	// Unknown sender: 404 even with a self-consistent signature.
	rec := postTwilioInbound(t, r, "smsnd_nope1234", twilioFormSignature("topsecret", "http://example.com/v1/sms-gateway/twilio/smsnd_nope1234", params), params)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown twilio sender: %d %s", rec.Code, rec.Body)
	}

	// Valid signature: stored, keyword-processed (suppression created), 200.
	rec = postTwilioInbound(t, r, sender.ID, sig, params)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid twilio inbound: %d %s", rec.Code, rec.Body)
	}
	var action, prov string
	var kw *string
	if err := d.DB.QueryRow(ctx, `SELECT action, provider_message_id, keyword FROM sms_inbound_messages WHERE project_id = $1 AND from_number = '+14155550120'`, proj.ID).Scan(&action, &prov, &kw); err != nil {
		t.Fatalf("twilio row: %v", err)
	}
	if action != "opt_out" || prov != "SM123abc" || kw == nil || *kw != "STOP" {
		t.Fatalf("twilio row action=%q prov=%q kw=%v", action, prov, kw)
	}
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE project_id = $1 AND type = 'sms' AND address = '+14155550120'`, proj.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("suppressions after twilio STOP = %d, want 1", n)
	}
}

func TestSMSInboundStorageFailureAnswers5xx(t *testing.T) {
	// Pool-close pattern (house style from the provider-inbound tests):
	// with the store dead every read fails and both inbound paths must
	// answer 5xx (so Twilio/the device retry) instead of acking.
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	android := createAndroidSender(t, r, key, nil)
	twilio := createTwilioSender(t, r, key, "topsecret")
	d.DB.Close()

	rec := postGatewayInbound(t, r, android.Token, "+14155550130", "STOP")
	if rec.Code < 500 || rec.Code > 599 {
		t.Fatalf("gateway inbound with dead store: %d, want 5xx (%s)", rec.Code, rec.Body)
	}
	params := url.Values{}
	params.Set("From", "+14155550130")
	params.Set("Body", "STOP")
	rec = postTwilioInbound(t, r, twilio.ID, twilioFormSignature("topsecret", "http://example.com/v1/sms-gateway/twilio/"+twilio.ID, params), params)
	if rec.Code < 500 || rec.Code > 599 {
		t.Fatalf("twilio inbound with dead store: %d, want 5xx (%s)", rec.Code, rec.Body)
	}
}
