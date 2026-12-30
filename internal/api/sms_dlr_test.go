package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type smsDLRResp struct {
	ID                string         `json:"id"`
	SenderID          *string        `json:"sender_id"`
	To                string         `json:"to"`
	Body              string         `json:"body"`
	Status            string         `json:"status"`
	ProviderMessageID *string        `json:"provider_message_id"`
	LastError         *string        `json:"last_error"`
	DeliveredAt       *string        `json:"delivered_at"`
	Metadata          map[string]any `json:"metadata"`
}

func postTwilioStatus(t *testing.T, r http.Handler, senderID, sig string, params url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/twilio/"+senderID+"/status", strings.NewReader(params.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if sig != "" {
		req.Header.Set("X-Twilio-Signature", sig)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func twilioStatusURL(senderID string) string {
	return "http://example.com/v1/sms-gateway/twilio/" + senderID + "/status"
}

// seedSentTwilioSMS queues a message on the twilio sender and marks it
// sent with the given provider id, as the worker outcome would.
func seedSentTwilioSMS(t *testing.T, d Deps, r http.Handler, key, senderID, providerID, to string, extra map[string]any) smsDLRResp {
	t.Helper()
	payload := map[string]any{"sender_id": senderID}
	for k, v := range extra {
		payload[k] = v
	}
	rec := sendSMSMsg(t, r, key, to, "hello", payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed send: %d %s", rec.Code, rec.Body)
	}
	var out smsDLRResp
	decodeSMS(t, rec, &out)
	if _, err := d.DB.Exec(context.Background(), `UPDATE sms_messages SET status = 'sent', provider_message_id = $2, sent_at = now() WHERE id = $1`, out.ID, providerID); err != nil {
		t.Fatal(err)
	}
	out.Status = "sent"
	out.ProviderMessageID = &providerID
	return out
}

func getSMSDLR(t *testing.T, r http.Handler, key, id string) smsDLRResp {
	t.Helper()
	rec := jsonRequest(t, r, "GET", "/v1/sms/messages/"+id, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get sms %s: %d %s", id, rec.Code, rec.Body)
	}
	var out smsDLRResp
	decodeSMS(t, rec, &out)
	return out
}

func smsEventCount(t *testing.T, d Deps, id, typ string) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id = $1 AND type = $2`, id, typ).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSMSTwilioStatusCallbackRead(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createTwilioSender(t, r, key, "topsecret")
	msg := seedSentTwilioSMS(t, d, r, key, sender.ID, "SMread001", "+14155550133", nil)

	params := url.Values{}
	params.Set("MessageSid", "SMread001")
	params.Set("MessageStatus", "read")
	sig := twilioFormSignature("topsecret", twilioStatusURL(sender.ID), params)
	for i := 0; i < 2; i++ {
		rec := postTwilioStatus(t, r, sender.ID, sig, params)
		if rec.Code != http.StatusOK {
			t.Fatalf("read callback %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	got := getSMSDLR(t, r, key, msg.ID)
	if got.Status != "delivered" || got.DeliveredAt == nil || *got.DeliveredAt == "" {
		t.Fatalf("state after read: %+v", got)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.read"); n != 1 {
		t.Fatalf("sms.read events = %d, want 1", n)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.delivered"); n != 1 {
		t.Fatalf("sms.delivered events = %d, want 1", n)
	}
	// A later delivered callback is idempotent after read.
	params.Set("MessageStatus", "delivered")
	rec := postTwilioStatus(t, r, sender.ID, twilioFormSignature("topsecret", twilioStatusURL(sender.ID), params), params)
	if rec.Code != http.StatusOK {
		t.Fatalf("delivered after read: %d %s", rec.Code, rec.Body)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.delivered"); n != 1 {
		t.Fatalf("sms.delivered events after delivered callback = %d, want 1", n)
	}
}

func TestSMSTwilioStatusCallbackDelivered(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createTwilioSender(t, r, key, "topsecret")
	msg := seedSentTwilioSMS(t, d, r, key, sender.ID, "SMdlr001", "+14155550132", nil)

	params := url.Values{}
	params.Set("MessageSid", "SMdlr001")
	params.Set("MessageStatus", "delivered")
	sig := twilioFormSignature("topsecret", twilioStatusURL(sender.ID), params)

	// Bad signature: 401, no state change, no event.
	rec := postTwilioStatus(t, r, sender.ID, twilioFormSignature("wrong", twilioStatusURL(sender.ID), params), params)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad sig status callback: %d %s", rec.Code, rec.Body)
	}
	got := getSMSDLR(t, r, key, msg.ID)
	if got.Status != "sent" || got.DeliveredAt != nil {
		t.Fatalf("state after bad sig: %+v", got)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.delivered"); n != 0 {
		t.Fatalf("delivered events after bad sig = %d, want 0", n)
	}

	// Unknown sender: 404 (mirrors inbound).
	rec = postTwilioStatus(t, r, "smsnd_nope1234", twilioFormSignature("topsecret", twilioStatusURL("smsnd_nope1234"), params), params)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown sender status callback: %d %s", rec.Code, rec.Body)
	}

	// Valid: delivered + delivered_at + one event. Duplicate: idempotent.
	for i := 0; i < 2; i++ {
		rec = postTwilioStatus(t, r, sender.ID, sig, params)
		if rec.Code != http.StatusOK {
			t.Fatalf("delivered callback %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	got = getSMSDLR(t, r, key, msg.ID)
	if got.Status != "delivered" || got.DeliveredAt == nil || *got.DeliveredAt == "" {
		t.Fatalf("after delivered callback: %+v", got)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.delivered"); n != 1 {
		t.Fatalf("delivered events = %d, want 1 (duplicate idempotent)", n)
	}

	// Terminal stickiness: late failed and sent callbacks must not move it.
	for _, st := range []string{"failed", "sent", "undelivered"} {
		p := url.Values{}
		p.Set("MessageSid", "SMdlr001")
		p.Set("MessageStatus", st)
		p.Set("ErrorCode", "30006")
		rec = postTwilioStatus(t, r, sender.ID, twilioFormSignature("topsecret", twilioStatusURL(sender.ID), p), p)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s callback after delivered: %d %s", st, rec.Code, rec.Body)
		}
	}
	got = getSMSDLR(t, r, key, msg.ID)
	if got.Status != "delivered" {
		t.Fatalf("delivered regressed to %q", got.Status)
	}
	// The ignored permanent-code failure after delivered suppresses nothing.
	var sup int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM suppressions WHERE type = 'sms' AND address = '+14155550132'`).Scan(&sup); err != nil {
		t.Fatal(err)
	}
	if sup != 0 {
		t.Fatalf("suppressions from ignored callback = %d, want 0", sup)
	}
}

func TestSMSTwilioStatusCallbackFailedAndUnknown(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createTwilioSender(t, r, key, "topsecret")
	msg := seedSentTwilioSMS(t, d, r, key, sender.ID, "SMdlr002", "+14155550133", nil)

	// Unknown MessageSid: 200 ignored, no state change anywhere.
	p := url.Values{}
	p.Set("MessageSid", "SMnope999")
	p.Set("MessageStatus", "delivered")
	rec := postTwilioStatus(t, r, sender.ID, twilioFormSignature("topsecret", twilioStatusURL(sender.ID), p), p)
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown sid callback: %d %s", rec.Code, rec.Body)
	}
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "sent" {
		t.Fatalf("unknown sid changed state: %+v", got)
	}

	// queued/sending/unknown statuses: no-op 200.
	for _, st := range []string{"queued", "sending", "carrier_pigeon"} {
		p = url.Values{}
		p.Set("MessageSid", "SMdlr002")
		p.Set("MessageStatus", st)
		rec = postTwilioStatus(t, r, sender.ID, twilioFormSignature("topsecret", twilioStatusURL(sender.ID), p), p)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s callback: %d %s", st, rec.Code, rec.Body)
		}
		if got := getSMSDLR(t, r, key, msg.ID); got.Status != "sent" {
			t.Fatalf("%s callback changed state: %+v", st, got)
		}
	}

	// undelivered with a permanent code: failed + event + suppression.
	p = url.Values{}
	p.Set("MessageSid", "SMdlr002")
	p.Set("MessageStatus", "undelivered")
	p.Set("ErrorCode", "30006")
	p.Set("ErrorMessage", "Unknown destination handset")
	sig := twilioFormSignature("topsecret", twilioStatusURL(sender.ID), p)
	for i := 0; i < 2; i++ {
		rec = postTwilioStatus(t, r, sender.ID, sig, p)
		if rec.Code != http.StatusOK {
			t.Fatalf("undelivered callback %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	got := getSMSDLR(t, r, key, msg.ID)
	if got.Status != "failed" || got.LastError == nil || !strings.Contains(*got.LastError, "30006") {
		t.Fatalf("after undelivered: %+v", got)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.failed"); n != 1 {
		t.Fatalf("failed events = %d, want 1", n)
	}
	var sup int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM suppressions WHERE type = 'sms' AND address = '+14155550133'`).Scan(&sup); err != nil {
		t.Fatal(err)
	}
	if sup != 1 {
		t.Fatalf("suppressions after permanent code = %d, want 1", sup)
	}

	// Failed is terminal: a late delivered callback is ignored.
	p = url.Values{}
	p.Set("MessageSid", "SMdlr002")
	p.Set("MessageStatus", "delivered")
	rec = postTwilioStatus(t, r, sender.ID, twilioFormSignature("topsecret", twilioStatusURL(sender.ID), p), p)
	if rec.Code != http.StatusOK {
		t.Fatalf("late delivered callback: %d %s", rec.Code, rec.Body)
	}
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "failed" {
		t.Fatalf("failed resurrected to %q", got.Status)
	}
}

func createVonageSender(t *testing.T, r http.Handler, key string, callbackSecret string) smsSenderResp {
	t.Helper()
	body := map[string]any{
		"name": "vonage", "kind": "vonage", "from_number": "INVICO",
		"credentials": map[string]any{"api_key": "vn-key", "api_secret": "vn-secret-value"},
	}
	if callbackSecret != "" {
		body["config"] = map[string]any{"callback_secret": callbackSecret}
	}
	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create vonage sender: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "vn-secret-value") || strings.Contains(rec.Body.String(), callbackSecret) && callbackSecret != "" {
		t.Fatalf("credentials leaked in create response: %s", rec.Body)
	}
	var out smsSenderResp
	decodeSMS(t, rec, &out)
	return out
}

func postVonageStatus(t *testing.T, r http.Handler, senderID, secret string, params url.Values) *httptest.ResponseRecorder {
	t.Helper()
	path := "/v1/sms-gateway/vonage/" + senderID + "/status"
	if secret != "" {
		path += "?secret=" + secret
	}
	req := httptest.NewRequest("POST", "http://example.com"+path, strings.NewReader(params.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestSMSVonageStatusCallbackDelivered(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createVonageSender(t, r, key, "cbsecret")
	msg := seedSentTwilioSMS(t, d, r, key, sender.ID, "0B00000127FDBC63", "+420777123457", nil)

	params := url.Values{}
	params.Set("messageId", "0B00000127FDBC63")
	params.Set("status", "delivered")
	params.Set("err-code", "0")
	params.Set("msisdn", "420777123457")

	// Wrong or missing callback secret: 401, no state change, no event.
	for _, secret := range []string{"wrong", ""} {
		rec := postVonageStatus(t, r, sender.ID, secret, params)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("bad secret %q status callback: %d %s", secret, rec.Code, rec.Body)
		}
	}
	got := getSMSDLR(t, r, key, msg.ID)
	if got.Status != "sent" || got.DeliveredAt != nil {
		t.Fatalf("state after bad secret: %+v", got)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.delivered"); n != 0 {
		t.Fatalf("delivered events after bad secret = %d, want 0", n)
	}

	// Unknown sender: 404.
	rec := postVonageStatus(t, r, "smsnd_nope1234", "cbsecret", params)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown sender status callback: %d %s", rec.Code, rec.Body)
	}

	// Valid: delivered + delivered_at + one event. Duplicate: idempotent.
	for i := 0; i < 2; i++ {
		rec = postVonageStatus(t, r, sender.ID, "cbsecret", params)
		if rec.Code != http.StatusOK {
			t.Fatalf("delivered callback %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	got = getSMSDLR(t, r, key, msg.ID)
	if got.Status != "delivered" || got.DeliveredAt == nil || *got.DeliveredAt == "" {
		t.Fatalf("after delivered callback: %+v", got)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.delivered"); n != 1 {
		t.Fatalf("delivered events = %d, want 1 (duplicate idempotent)", n)
	}

	// Terminal stickiness: a late rejected callback (even with a
	// suppressing err-code) must not move it or suppress anything.
	p := url.Values{}
	p.Set("messageId", "0B00000127FDBC63")
	p.Set("status", "rejected")
	p.Set("err-code", "9")
	rec = postVonageStatus(t, r, sender.ID, "cbsecret", p)
	if rec.Code != http.StatusOK {
		t.Fatalf("rejected callback after delivered: %d %s", rec.Code, rec.Body)
	}
	got = getSMSDLR(t, r, key, msg.ID)
	if got.Status != "delivered" {
		t.Fatalf("delivered regressed to %q", got.Status)
	}
	var sup int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM suppressions WHERE type = 'sms' AND address = '+420777123457'`).Scan(&sup); err != nil {
		t.Fatal(err)
	}
	if sup != 0 {
		t.Fatalf("suppressions from ignored callback = %d, want 0", sup)
	}
}

func TestSMSVonageStatusCallbackFailedAndNoSecret(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	// No callback_secret configured: the path sender id is the only
	// credential (documented optional-auth stance).
	sender := createVonageSender(t, r, key, "")
	msg := seedSentTwilioSMS(t, d, r, key, sender.ID, "0B00000127FDBC64", "+420777123458", nil)

	// Unknown messageId: 200 ignored, no state change anywhere.
	p := url.Values{}
	p.Set("messageId", "0Bnope999999")
	p.Set("status", "delivered")
	rec := postVonageStatus(t, r, sender.ID, "", p)
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown messageId callback: %d %s", rec.Code, rec.Body)
	}
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "sent" {
		t.Fatalf("unknown messageId changed state: %+v", got)
	}

	// buffered is a no-op.
	p.Set("messageId", "0B00000127FDBC64")
	p.Set("status", "buffered")
	rec = postVonageStatus(t, r, sender.ID, "", p)
	if rec.Code != http.StatusOK {
		t.Fatalf("buffered callback: %d %s", rec.Code, rec.Body)
	}
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "sent" {
		t.Fatalf("buffered callback changed state: %+v", got)
	}

	// rejected with err-code 9 (illegal number): failed + event +
	// suppression, detail prefixed with the provider name.
	p = url.Values{}
	p.Set("messageId", "0B00000127FDBC64")
	p.Set("status", "rejected")
	p.Set("err-code", "9")
	for i := 0; i < 2; i++ {
		rec = postVonageStatus(t, r, sender.ID, "", p)
		if rec.Code != http.StatusOK {
			t.Fatalf("rejected callback %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	got := getSMSDLR(t, r, key, msg.ID)
	if got.Status != "failed" || got.LastError == nil || !strings.Contains(*got.LastError, "vonage 9") {
		t.Fatalf("after rejected: %+v", got)
	}
	if n := smsEventCount(t, d, msg.ID, "sms.failed"); n != 1 {
		t.Fatalf("failed events = %d, want 1", n)
	}
	var sup int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE type = 'sms' AND address = '+420777123458'`).Scan(&sup); err != nil {
		t.Fatal(err)
	}
	if sup != 1 {
		t.Fatalf("suppressions after err-code 9 = %d, want 1", sup)
	}

	// Failed is terminal: a late delivered callback is ignored.
	p = url.Values{}
	p.Set("messageId", "0B00000127FDBC64")
	p.Set("status", "delivered")
	rec = postVonageStatus(t, r, sender.ID, "", p)
	if rec.Code != http.StatusOK {
		t.Fatalf("late delivered callback: %d %s", rec.Code, rec.Body)
	}
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "failed" {
		t.Fatalf("failed resurrected to %q", got.Status)
	}

	// accepted stamps sent_at on a sent message that lacks one.
	msg2 := seedSentTwilioSMS(t, d, r, key, sender.ID, "0B00000127FDBC65", "+420777123459", nil)
	if _, err := d.DB.Exec(ctx, `UPDATE sms_messages SET sent_at = NULL WHERE id = $1`, msg2.ID); err != nil {
		t.Fatal(err)
	}
	p = url.Values{}
	p.Set("messageId", "0B00000127FDBC65")
	p.Set("status", "accepted")
	rec = postVonageStatus(t, r, sender.ID, "", p)
	if rec.Code != http.StatusOK {
		t.Fatalf("accepted callback: %d %s", rec.Code, rec.Body)
	}
	type sentResp struct {
		Status string  `json:"status"`
		SentAt *string `json:"sent_at"`
	}
	rec = jsonRequest(t, r, "GET", "/v1/sms/messages/"+msg2.ID, key, nil, nil)
	var sr sentResp
	decodeSMS(t, rec, &sr)
	if sr.Status != "sent" || sr.SentAt == nil || *sr.SentAt == "" {
		t.Fatalf("after accepted: %+v", sr)
	}
}

func TestSMSResend(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	proj, err := d.Store.ProjectBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	_ = proj
	sender := createTwilioSender(t, r, key, "topsecret")
	msg := seedSentTwilioSMS(t, d, r, key, sender.ID, "SMdlr003", "+14155550134", map[string]any{
		"metadata": map[string]any{"campaign": "spring"},
	})

	// Happy path: new message, copied fields, resend_of link.
	rec := jsonRequest(t, r, "POST", "/v1/sms/messages/"+msg.ID+"/resend", key, map[string]any{}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("resend: %d %s", rec.Code, rec.Body)
	}
	var fresh smsDLRResp
	decodeSMS(t, rec, &fresh)
	if fresh.ID == "" || fresh.ID == msg.ID {
		t.Fatalf("resend id = %q, want a new id", fresh.ID)
	}
	if fresh.To != msg.To || fresh.Body != msg.Body || fresh.Status != "queued" {
		t.Fatalf("resend copy: %+v (want queued copy of %+v)", fresh, msg)
	}
	if fresh.SenderID == nil || *fresh.SenderID != sender.ID {
		t.Fatalf("resend sender = %v, want %s", fresh.SenderID, sender.ID)
	}
	if fresh.Metadata["resend_of"] != msg.ID || fresh.Metadata["campaign"] != "spring" {
		t.Fatalf("resend metadata = %v, want resend_of=%s plus campaign", fresh.Metadata, msg.ID)
	}
	if n := smsEventCount(t, d, fresh.ID, "sms.queued"); n != 1 {
		t.Fatalf("resend queued events = %d, want 1", n)
	}
	// The original is untouched.
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "sent" {
		t.Fatalf("original after resend: %+v", got)
	}

	// 409 cases: queued (the fresh copy), canceled, suppressed.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+fresh.ID+"/resend", key, map[string]any{}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "sms_not_resendable") {
		t.Fatalf("resend queued: %d %s, want 409 sms_not_resendable", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+fresh.ID+"/cancel", key, map[string]any{}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel fresh: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+fresh.ID+"/resend", key, map[string]any{}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "sms_not_resendable") {
		t.Fatalf("resend canceled: %d %s, want 409", rec.Code, rec.Body)
	}
	// A suppressed original (send to a suppressed number lands suppressed).
	if _, err := d.DB.Exec(ctx, `INSERT INTO suppressions (id, project_id, type, address, reason) VALUES ('sup_dlrtest1', $1, 'sms', '+14155550135', 'test')`, proj.ID); err != nil {
		t.Fatal(err)
	}
	rec = sendSMSMsg(t, r, key, "+14155550135", "hi", map[string]any{"sender_id": sender.ID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("suppressed seed send: %d %s", rec.Code, rec.Body)
	}
	var supMsg smsDLRResp
	decodeSMS(t, rec, &supMsg)
	if supMsg.Status != "suppressed" {
		t.Fatalf("seed status = %q, want suppressed", supMsg.Status)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+supMsg.ID+"/resend", key, map[string]any{}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "sms_not_resendable") {
		t.Fatalf("resend suppressed: %d %s, want 409", rec.Code, rec.Body)
	}

	// Unknown id 404; scope: sms:read-only key 403.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/sms_nope12345/resend", key, map[string]any{}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("resend unknown: %d %s", rec.Code, rec.Body)
	}
	_, _, readKey, err := d.Store.CreateProject(ctx, "dlrread", "DLR Read", []apikey.Scope{apikey.SMSRead})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+msg.ID+"/resend", readKey, map[string]any{}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("resend with sms:read key: %d %s, want 403", rec.Code, rec.Body)
	}
}
