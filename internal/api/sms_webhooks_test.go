package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func plivoV2Sig(authToken, fullURL, nonce string) string {
	mac := hmac.New(sha256.New, []byte(authToken))
	mac.Write([]byte(fullURL + nonce))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func plivoV3PostSig(authToken, baseURL, nonce string, params url.Values) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		vals := append([]string{}, params[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			b.WriteString(k + v)
		}
	}
	base := baseURL
	if b.Len() > 0 {
		base += "?" + b.String()
	}
	mac := hmac.New(sha256.New, []byte(authToken))
	mac.Write([]byte(base + "." + nonce))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestSMSReceivedEventEmittedForAllInbound(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, nil)

	// Ignored normal message still emits sms.received.
	rec := postGatewayInbound(t, r, sender.Token, "+14155550201", "Hello there")
	if rec.Code != http.StatusCreated {
		t.Fatalf("inbound normal: %d %s", rec.Code, rec.Body)
	}
	normal := decodeInbound(t, rec)
	if n := smsEventCount(t, d, normal.ID, "sms.received"); n != 1 {
		t.Fatalf("sms.received for normal = %d, want 1", n)
	}

	// Opt-out message emits both sms.received and sms.opted_out.
	rec = postGatewayInbound(t, r, sender.Token, "+14155550202", "STOP")
	if rec.Code != http.StatusCreated {
		t.Fatalf("inbound STOP: %d %s", rec.Code, rec.Body)
	}
	stop := decodeInbound(t, rec)
	if n := smsEventCount(t, d, stop.ID, "sms.received"); n != 1 {
		t.Fatalf("sms.received for STOP = %d, want 1", n)
	}
	if n := smsEventCount(t, d, stop.ID, "sms.opted_out"); n != 1 {
		t.Fatalf("sms.opted_out for STOP = %d, want 1", n)
	}
	_ = ctx
}

func TestSMSInboundLongPollAndValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, nil)

	rec := jsonRequest(t, r, "GET", "/v1/sms/inbound?wait=99", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid wait: %d %s, want 400", rec.Code, rec.Body)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- jsonRequest(t, r, "GET", "/v1/sms/inbound?wait=5&from_number=%2B14155550210", key, nil, nil)
	}()
	time.Sleep(150 * time.Millisecond)
	if post := postGatewayInbound(t, r, sender.Token, "+14155550210", "arrived late"); post.Code != http.StatusCreated {
		t.Fatalf("concurrent inbound: %d %s", post.Code, post.Body)
	}
	select {
	case resp := <-done:
		if resp.Code != http.StatusOK {
			t.Fatalf("long poll status: %d %s", resp.Code, resp.Body)
		}
		var list struct {
			Data []smsInboundResp `json:"data"`
		}
		decodeSMS(t, resp, &list)
		if len(list.Data) != 1 || list.Data[0].Body != "arrived late" {
			t.Fatalf("long poll returned %+v", list.Data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("long poll timed out waiting for inbound SMS")
	}
}

func TestSMSConversationsMergeAndSuppression(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createAndroidSender(t, r, key, nil)

	rec := sendSMSMsg(t, r, key, "+14155550220", "First outbound", map[string]any{"sender_id": sender.ID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("send first: %d %s", rec.Code, rec.Body)
	}
	time.Sleep(10 * time.Millisecond)
	if p := postGatewayInbound(t, r, sender.Token, "+14155550220", "First reply"); p.Code != http.StatusCreated {
		t.Fatalf("inbound reply: %d %s", p.Code, p.Body)
	}
	time.Sleep(10 * time.Millisecond)
	if p := postGatewayInbound(t, r, sender.Token, "+14155550220", "STOP"); p.Code != http.StatusCreated {
		t.Fatalf("inbound stop: %d %s", p.Code, p.Body)
	}
	// Separate conversation for search filtering.
	if s2 := sendSMSMsg(t, r, key, "+14155550221", "Unrelated notice", map[string]any{"sender_id": sender.ID}); s2.Code != http.StatusCreated {
		t.Fatalf("send second: %d %s", s2.Code, s2.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/sms/conversations", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list conversations: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			PeerNumber    string `json:"peer_number"`
			LastDirection string `json:"last_direction"`
			LastBody      string `json:"last_body"`
			MessageCount  int    `json:"message_count"`
			OutboundCount int    `json:"outbound_count"`
			InboundCount  int    `json:"inbound_count"`
			Suppressed    bool   `json:"suppressed"`
		} `json:"data"`
	}
	decodeSMS(t, rec, &list)
	if len(list.Data) != 2 {
		t.Fatalf("conversations = %d, want 2 (%s)", len(list.Data), rec.Body)
	}
	var conv1Found bool
	for _, c := range list.Data {
		if c.PeerNumber == "+14155550220" {
			conv1Found = true
			if c.MessageCount != 3 || c.OutboundCount != 1 || c.InboundCount != 2 || !c.Suppressed || c.LastBody != "STOP" || c.LastDirection != "inbound" {
				t.Fatalf("unexpected conv summary: %+v", c)
			}
		}
	}
	if !conv1Found {
		t.Fatalf("missing conversation +14155550220 in %+v", list.Data)
	}

	rec = jsonRequest(t, r, "GET", "/v1/sms/conversations?q=0220", key, nil, nil)
	decodeSMS(t, rec, &list)
	if len(list.Data) != 1 || list.Data[0].PeerNumber != "+14155550220" {
		t.Fatalf("filtered conversations = %+v", list.Data)
	}

	rec = jsonRequest(t, r, "GET", "/v1/sms/conversations/"+url.PathEscape("+14155550220"), key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get conversation: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		PeerNumber string `json:"peer_number"`
		Suppressed bool   `json:"suppressed"`
		Messages   []struct {
			Direction string `json:"direction"`
			Body      string `json:"body"`
		} `json:"messages"`
	}
	decodeSMS(t, rec, &detail)
	if detail.PeerNumber != "+14155550220" || !detail.Suppressed || len(detail.Messages) != 3 {
		t.Fatalf("conversation detail = %+v", detail)
	}
	if detail.Messages[0].Direction != "outbound" || detail.Messages[0].Body != "First outbound" ||
		detail.Messages[1].Direction != "inbound" || detail.Messages[1].Body != "First reply" ||
		detail.Messages[2].Direction != "inbound" || detail.Messages[2].Body != "STOP" {
		t.Fatalf("conversation ordering = %+v", detail.Messages)
	}
}

func TestSMSVonageInboundWebhook(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	sender := createVonageSender(t, r, key, "vnsec")

	payload := []byte(`{"msisdn":"420777111222","to":"420777000000","text":"Hi from Vonage","messageId":"VN-IN-1"}`)
	// Bad secret -> 401.
	req := httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/vonage/"+sender.ID+"?secret=bad", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("vonage bad secret: %d %s", rec.Code, rec.Body)
	}

	// Good secret -> 200 and persisted.
	req = httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/vonage/"+sender.ID+"?secret=vnsec", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("vonage inbound: %d %s", rec.Code, rec.Body)
	}
	listRec := jsonRequest(t, r, "GET", "/v1/sms/inbound?sender_id="+sender.ID, key, nil, nil)
	var list struct {
		Data []smsInboundResp `json:"data"`
	}
	decodeSMS(t, listRec, &list)
	if len(list.Data) != 1 || list.Data[0].Body != "Hi from Vonage" {
		t.Fatalf("vonage inbound stored = %+v", list.Data)
	}
}

func TestSMSPlivoInboundDLRAndMedia(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "plivo", "kind": "plivo", "from_number": "+15550002222",
		"credentials": map[string]any{"account_sid": "MAPLIVO1", "auth_token": "plivotoken"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create plivo: %d %s", rec.Code, rec.Body)
	}
	var sender smsSenderResp
	decodeSMS(t, rec, &sender)

	// Outbound MMS accepted on plivo.
	msgRec := jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550230", "body": "mms check", "sender_id": sender.ID,
		"media_urls": []string{"https://example.com/a.png"},
	}, nil)
	if msgRec.Code != http.StatusCreated {
		t.Fatalf("plivo MMS send: %d %s", msgRec.Code, msgRec.Body)
	}
	var msg smsDLRResp
	decodeSMS(t, msgRec, &msg)
	if _, err := d.DB.Exec(context.Background(), `UPDATE sms_messages SET status = 'sent', provider_message_id = 'PLV-1', sent_at = now() WHERE id = $1`, msg.ID); err != nil {
		t.Fatal(err)
	}

	// Inbound V2 sig check (bad -> 401, good -> 200 with Media0).
	params := url.Values{}
	params.Set("From", "+14155550230")
	params.Set("To", "+15550002222")
	params.Set("Text", "reply pic")
	params.Set("MessageUUID", "PLV-IN-1")
	params.Set("Media0", "https://example.com/pic.jpg")
	inURL := "http://example.com/v1/sms-gateway/plivo/" + sender.ID
	req := httptest.NewRequest("POST", inURL, strings.NewReader(params.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Plivo-Signature-V2", "bad")
	req.Header.Set("X-Plivo-Signature-V2-Nonce", "n1")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("plivo bad sig: %d %s", rec.Code, rec.Body)
	}

	req = httptest.NewRequest("POST", inURL, strings.NewReader(params.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Plivo-Signature-V2", plivoV2Sig("plivotoken", inURL, "n1"))
	req.Header.Set("X-Plivo-Signature-V2-Nonce", "n1")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("plivo valid inbound: %d %s", rec.Code, rec.Body)
	}
	listRec := jsonRequest(t, r, "GET", "/v1/sms/inbound?sender_id="+sender.ID, key, nil, nil)
	var list struct {
		Data []smsInboundResp `json:"data"`
	}
	decodeSMS(t, listRec, &list)
	if len(list.Data) != 1 || len(list.Data[0].MediaURLs) != 1 || list.Data[0].MediaURLs[0] != "https://example.com/pic.jpg" {
		t.Fatalf("plivo inbound stored = %+v", list.Data)
	}

	// Status DLR with V3 signature.
	dlr := url.Values{}
	dlr.Set("MessageUUID", "PLV-1")
	dlr.Set("Status", "delivered")
	dlrURL := "http://example.com/v1/sms-gateway/plivo/" + sender.ID + "/status"
	req = httptest.NewRequest("POST", dlrURL, strings.NewReader(dlr.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Plivo-Signature-V3", plivoV3PostSig("plivotoken", dlrURL, "n3", dlr))
	req.Header.Set("X-Plivo-Signature-V3-Nonce", "n3")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("plivo valid dlr: %d %s", rec.Code, rec.Body)
	}
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "delivered" {
		t.Fatalf("plivo dlr status = %q, want delivered", got.Status)
	}
}

func TestSMSTelnyxInboundDLRAndMedia(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "telnyx", "kind": "telnyx", "from_number": "+15550003333",
		"credentials": map[string]any{"api_key": "KEY_TEST"},
		"config":      map[string]any{"webhook_public_key": pubB64},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create telnyx: %d %s", rec.Code, rec.Body)
	}
	var sender smsSenderResp
	decodeSMS(t, rec, &sender)

	// Outbound MMS accepted on telnyx.
	msgRec := jsonRequest(t, r, "POST", "/v1/sms/messages", key, map[string]any{
		"to": "+14155550240", "body": "telnyx mms", "sender_id": sender.ID,
		"media_urls": []string{"https://example.com/t.png"},
	}, nil)
	if msgRec.Code != http.StatusCreated {
		t.Fatalf("telnyx MMS send: %d %s", msgRec.Code, msgRec.Body)
	}
	var msg smsDLRResp
	decodeSMS(t, msgRec, &msg)
	if _, err := d.DB.Exec(context.Background(), `UPDATE sms_messages SET status = 'sent', provider_message_id = 'TLX-1', sent_at = now() WHERE id = $1`, msg.ID); err != nil {
		t.Fatal(err)
	}

	sign := func(raw []byte) (string, string) {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		sig := ed25519.Sign(priv, append([]byte(ts+"|"), raw...))
		return ts, base64.StdEncoding.EncodeToString(sig)
	}

	inRaw, _ := json.Marshal(map[string]any{
		"data": map[string]any{
			"event_type": "message.received",
			"payload": map[string]any{
				"id":    "TLX-IN-1",
				"text":  "hello from telnyx",
				"from":  map[string]any{"phone_number": "+14155550240"},
				"to":    []map[string]any{{"phone_number": "+15550003333"}},
				"media": []map[string]any{{"url": "https://example.com/in.jpg"}},
			},
		},
	})
	// Missing signature -> 401.
	req := httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/telnyx/"+sender.ID, bytes.NewReader(inRaw))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("telnyx unsigned: %d %s", rec.Code, rec.Body)
	}

	ts, sig := sign(inRaw)
	req = httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/telnyx/"+sender.ID, bytes.NewReader(inRaw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Telnyx-Timestamp", ts)
	req.Header.Set("Telnyx-Signature-Ed25519", sig)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("telnyx valid inbound: %d %s", rec.Code, rec.Body)
	}
	listRec := jsonRequest(t, r, "GET", "/v1/sms/inbound?sender_id="+sender.ID, key, nil, nil)
	var list struct {
		Data []smsInboundResp `json:"data"`
	}
	decodeSMS(t, listRec, &list)
	if len(list.Data) != 1 || len(list.Data[0].MediaURLs) != 1 {
		t.Fatalf("telnyx inbound stored = %+v", list.Data)
	}

	dlrRaw, _ := json.Marshal(map[string]any{
		"data": map[string]any{
			"event_type": "message.finalized",
			"payload": map[string]any{
				"id": "TLX-1",
				"to": []map[string]any{{"phone_number": "+14155550240", "status": "delivered"}},
			},
		},
	})
	ts, sig = sign(dlrRaw)
	req = httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/telnyx/"+sender.ID+"/status", bytes.NewReader(dlrRaw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Telnyx-Timestamp", ts)
	req.Header.Set("Telnyx-Signature-Ed25519", sig)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("telnyx dlr: %d %s", rec.Code, rec.Body)
	}
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "delivered" {
		t.Fatalf("telnyx dlr status = %q, want delivered", got.Status)
	}
}

func TestSMSHTTPInboundAndDLRWebhook(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "http-gw", "kind": "http", "from_number": "+15550004444",
		"credentials": map[string]any{"api_key": "gwkey"},
		"config":      map[string]any{"endpoint": "https://gw.example/sms", "auth_style": "bearer", "callback_secret": "cbsec"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create http sender: %d %s", rec.Code, rec.Body)
	}
	var sender smsSenderResp
	decodeSMS(t, rec, &sender)

	inBody := []byte(`{"from_number":"+14155550250","to_number":"+15550004444","body":"HTTP inbound hi","provider_message_id":"HTTP-IN-1"}`)
	req := httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/http/"+sender.ID, bytes.NewReader(inBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("http missing secret: %d %s", rec.Code, rec.Body)
	}

	req = httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/http/"+sender.ID, bytes.NewReader(inBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer cbsec")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("http valid inbound: %d %s", rec.Code, rec.Body)
	}

	msgRec := sendSMSMsg(t, r, key, "+14155550250", "outbound http", map[string]any{"sender_id": sender.ID})
	var msg smsDLRResp
	decodeSMS(t, msgRec, &msg)
	if _, err := d.DB.Exec(context.Background(), `UPDATE sms_messages SET status = 'sent', provider_message_id = 'HTTP-OUT-1', sent_at = now() WHERE id = $1`, msg.ID); err != nil {
		t.Fatal(err)
	}
	dlrBody := []byte(`{"provider_message_id":"HTTP-OUT-1","status":"delivered"}`)
	req = httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/http/"+sender.ID+"/status?secret=cbsec", bytes.NewReader(dlrBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("http valid dlr: %d %s", rec.Code, rec.Body)
	}
	if got := getSMSDLR(t, r, key, msg.ID); got.Status != "delivered" {
		t.Fatalf("http dlr status = %q, want delivered", got.Status)
	}
}

func TestSMSNewInboundWebhooks5xxOnStoreFailure(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	vonage := createVonageSender(t, r, key, "vnsec")
	d.DB.Close()

	req := httptest.NewRequest("POST", "http://example.com/v1/sms-gateway/vonage/"+vonage.ID+"?secret=vnsec", strings.NewReader("msisdn=420777111222&text=hi"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code < 500 || rec.Code > 599 {
		t.Fatalf("vonage inbound dead store: %d %s, want 5xx", rec.Code, rec.Body)
	}
}
