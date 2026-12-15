package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/smsworker"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func replyPayload(extra map[string]any) map[string]any {
	p := map[string]any{"body": "reply body"}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func TestSMSReplyDefaultsAndMetadata(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, nil)

	rec := postGatewayInbound(t, r, sender.Token, "+14155550155", "hi there")
	if rec.Code != http.StatusCreated {
		t.Fatalf("gateway inbound: %d %s", rec.Code, rec.Body)
	}
	inbound := decodeInbound(t, rec)

	// Reply with neither to nor sender_id: both default from the
	// inbound row, and metadata.reply_to names the source.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, replyPayload(map[string]any{
		"in_reply_to": inbound.ID,
	}), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("reply: %d %s", rec.Code, rec.Body)
	}
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)
	if msg.To != "+14155550155" || msg.SenderID == nil || *msg.SenderID != sender.ID || msg.Status != "queued" {
		t.Fatalf("reply defaults not applied: %+v", msg)
	}
	if msg.Metadata["reply_to"] != inbound.ID {
		t.Fatalf("metadata.reply_to = %v, want %s (metadata %v)", msg.Metadata["reply_to"], inbound.ID, msg.Metadata)
	}

	// Repeating the defaults explicitly (to in a formatted variant) works.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, replyPayload(map[string]any{
		"in_reply_to": inbound.ID, "to": "+1 415-555-0155", "sender_id": sender.ID,
		"body": "second reply",
	}), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("reply with equal explicit to/sender: %d %s", rec.Code, rec.Body)
	}
	decodeSMS(t, rec, &msg)
	if msg.To != "+14155550155" {
		t.Fatalf("second reply to = %s", msg.To)
	}
}

func TestSMSReplyValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, nil)
	other := createAndroidSender(t, r, key, nil)

	rec := postGatewayInbound(t, r, sender.Token, "+14155550155", "hi there")
	inbound := decodeInbound(t, rec)

	// A different `to` conflicts with the reply defaults.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, replyPayload(map[string]any{
		"in_reply_to": inbound.ID, "to": "+14155559999",
	}), nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("reply with mismatched to: %d %s", rec.Code, rec.Body)
	}
	// A different sender_id likewise.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, replyPayload(map[string]any{
		"in_reply_to": inbound.ID, "sender_id": other.ID,
	}), nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("reply with mismatched sender_id: %d %s", rec.Code, rec.Body)
	}
	// Unknown inbound id: standard 404 shape.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, replyPayload(map[string]any{
		"in_reply_to": "smsin_nope1234",
	}), nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "sms_inbound_not_found") {
		t.Fatalf("reply to unknown inbound: %d %s", rec.Code, rec.Body)
	}
}

func TestSMSReplyAlphanumericSender409(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "twilio alpha", "kind": "twilio", "from_number": "INVICO",
		"credentials": map[string]any{"account_sid": "ACtest", "auth_token": "topsecret"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create twilio INVICO sender: %d %s", rec.Code, rec.Body)
	}
	var sender smsSenderResp
	decodeSMS(t, rec, &sender)

	proj, err := d.Store.ProjectBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	inbound, err := d.Store.RecordSMSInbound(ctx, store.RecordSMSInboundInput{
		ProjectID: proj.ID, SenderID: &sender.ID, FromNumber: "+14155550166", Body: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}

	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, replyPayload(map[string]any{
		"in_reply_to": inbound.ID,
	}), nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "sms_reply_not_possible") {
		t.Fatalf("reply on alphanumeric sender: %d %s", rec.Code, rec.Body)
	}
	var n int
	if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM sms_messages WHERE project_id = $1`, proj.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("sms_messages after 409 reply = %d, want 0", n)
	}
}

func TestSMSReplyAfterStopSuppressed(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, nil)

	rec := postGatewayInbound(t, r, sender.Token, "+14155550177", "STOP")
	if rec.Code != http.StatusCreated {
		t.Fatalf("gateway STOP: %d %s", rec.Code, rec.Body)
	}
	inbound := decodeInbound(t, rec)
	if inbound.Action != "opt_out" {
		t.Fatalf("STOP row action = %s", inbound.Action)
	}

	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, replyPayload(map[string]any{
		"in_reply_to": inbound.ID,
	}), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("reply after STOP: %d %s", rec.Code, rec.Body)
	}
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)
	if msg.Status != "suppressed" {
		t.Fatalf("reply after STOP status = %s, want suppressed (%+v)", msg.Status, msg)
	}
	if msg.Metadata["reply_to"] != inbound.ID {
		t.Fatalf("suppressed reply metadata.reply_to = %v, want %s", msg.Metadata["reply_to"], inbound.ID)
	}
}

func TestSMSReplyScope(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	r := New(d)

	seedReply := func(slug string, scopes []apikey.Scope) (string, string, string) {
		t.Helper()
		proj, _, k, err := d.Store.CreateProject(ctx, slug, slug, scopes)
		if err != nil {
			t.Fatal(err)
		}
		snd, err := d.Store.CreateSMSSender(ctx, store.SMSSender{
			ProjectID: proj.ID, Kind: "android", Name: "dev", Enabled: true,
		}, store.EventActor{})
		if err != nil {
			t.Fatal(err)
		}
		inbound, err := d.Store.RecordSMSInbound(ctx, store.RecordSMSInboundInput{
			ProjectID: proj.ID, SenderID: &snd.ID, FromNumber: "+14155550188", Body: "hello",
		})
		if err != nil {
			t.Fatal(err)
		}
		return k, snd.ID, inbound.ID
	}

	sendKey, _, inboundID := seedReply("reply-send", []apikey.Scope{apikey.SMSSend})
	rec := jsonRequest(t, r, "POST", "/v1/sms/messages", sendKey, replyPayload(map[string]any{
		"in_reply_to": inboundID,
	}), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("sms:send reply: %d %s", rec.Code, rec.Body)
	}

	readKey, _, readInboundID := seedReply("reply-read", []apikey.Scope{apikey.SMSRead})
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", readKey, replyPayload(map[string]any{
		"in_reply_to": readInboundID,
	}), nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("sms:read reply: %d %s, want 403", rec.Code, rec.Body)
	}
}

func TestSMSMediaValidationAndUnsupportedKind(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	android := createAndroidSender(t, r, key, nil)
	media := []any{"https://example.com/cat.jpg", "https://example.com/dog.jpg"}

	// Explicit android sender + media: 400 unsupported_media.
	rec := jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550132", "body": "pets", "sender_id": android.ID, "media_urls": media,
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unsupported_media") {
		t.Fatalf("media on android sender: %d %s", rec.Code, rec.Body)
	}
	// Automatic assignment lands on the same android sender: also 400.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550132", "body": "pets", "media_urls": media,
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unsupported_media") {
		t.Fatalf("media with automatic android assignment: %d %s", rec.Code, rec.Body)
	}

	// Shape validation: more than 10 URLs and non-http(s) URLs.
	many := make([]any, 0, 11)
	for i := 0; i < 11; i++ {
		many = append(many, "https://example.com/x.jpg")
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550132", "body": "pets", "media_urls": many,
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Fatalf("11 media urls: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550132", "body": "pets", "media_urls": []any{"ftp://example.com/x.jpg"},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("ftp media url: %d %s", rec.Code, rec.Body)
	}
}

func TestSMSMediaTwilioWorkerAndResend(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	var gotForm url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		gotForm, _ = url.ParseQuery(string(body))
		_, _ = w.Write([]byte(`{"sid":"SMmedia1","status":"queued"}`))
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

	media := []string{"https://example.com/cat.jpg", "https://example.com/dog.jpg"}
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550132", "body": "look at these", "media_urls": media,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("media send: %d %s", rec.Code, rec.Body)
	}
	var msg smsMessageResp
	decodeSMS(t, rec, &msg)
	if len(msg.MediaURLs) != 2 || msg.MediaURLs[0] != media[0] || msg.MediaURLs[1] != media[1] {
		t.Fatalf("message media_urls = %v, want %v", msg.MediaURLs, media)
	}

	w := smsworker.New(d.Store, secret.Key{}, slog.New(slog.NewTextHandler(io.Discard, nil)), smsworker.WithHTTPClient(srv.Client()))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	gotMedia := gotForm["MediaUrl"]
	if len(gotMedia) != 2 || gotMedia[0] != media[0] || gotMedia[1] != media[1] {
		t.Fatalf("twilio form MediaUrl = %v, want %v (form %v)", gotMedia, media, gotForm)
	}
	rec = jsonRequest(t, r, "GET", "/v1/sms/messages/"+msg.ID, key, nil, nil)
	decodeSMS(t, rec, &msg)
	if msg.Status != "sent" || msg.ProviderMessageID != "SMmedia1" {
		t.Fatalf("after worker: %+v", msg)
	}

	// Resend copies the media.
	rec = jsonRequest(t, r, "POST", "/v1/sms/messages/"+msg.ID+"/resend", key, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("resend media message: %d %s", rec.Code, rec.Body)
	}
	var resent smsMessageResp
	decodeSMS(t, rec, &resent)
	if len(resent.MediaURLs) != 2 || resent.MediaURLs[0] != media[0] {
		t.Fatalf("resent media_urls = %v, want %v", resent.MediaURLs, media)
	}
}

func TestSMSTwilioInboundMMSStored(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createTwilioSender(t, r, key, "topsecret")

	params := url.Values{}
	params.Set("From", "+14155550199")
	params.Set("To", "+15550001111")
	params.Set("Body", "see attached")
	params.Set("MessageSid", "MM123abc")
	params.Set("NumMedia", "2")
	params.Set("MediaUrl0", "https://api.twilio.com/media/1.jpg")
	params.Set("MediaUrl1", "https://api.twilio.com/media/2.jpg")
	fullURL := "http://example.com/v1/sms-gateway/twilio/" + sender.ID
	sig := twilioFormSignature("topsecret", fullURL, params)

	rec := postTwilioInbound(t, r, sender.ID, sig, params)
	if rec.Code != http.StatusOK {
		t.Fatalf("twilio MMS inbound: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/sms/inbound?from_number=%2B14155550199", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list inbound: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []smsInboundResp `json:"data"`
	}
	decodeSMS(t, rec, &list)
	if len(list.Data) != 1 {
		t.Fatalf("inbound rows = %d, want 1 (%s)", len(list.Data), rec.Body)
	}
	got := list.Data[0]
	want := []string{"https://api.twilio.com/media/1.jpg", "https://api.twilio.com/media/2.jpg"}
	if len(got.MediaURLs) != 2 || got.MediaURLs[0] != want[0] || got.MediaURLs[1] != want[1] {
		t.Fatalf("inbound media_urls = %v, want %v", got.MediaURLs, want)
	}

	rec = jsonRequest(t, r, "GET", "/v1/sms/inbound/"+got.ID, key, nil, nil)
	if row := decodeInbound(t, rec); len(row.MediaURLs) != 2 {
		t.Fatalf("get inbound media_urls = %v, want 2", row.MediaURLs)
	}
}
