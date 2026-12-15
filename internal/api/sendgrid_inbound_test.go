package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

const sgRawMail = "From: sender@example.com\r\nTo: inbound@example.com\r\nCc: archive@example.com\r\nSubject: SendGrid inbound\r\nMessage-ID: <sg-in-1@example.com>\r\n\r\nhello from SendGrid\r\n"

func createSendGridInboundSource(t *testing.T, r http.Handler, key string, creds map[string]any) inboundSourceResponse {
	t.Helper()
	body := map[string]any{"name": "sg-in", "type": "sendgrid"}
	if creds != nil {
		body["credentials"] = creds
	}
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sendgrid source: %d %s", rec.Code, rec.Body)
	}
	src := decodeSource(t, rec)
	if src.Type != "sendgrid" || src.Token == nil || !strings.HasPrefix(*src.Token, "ins_") {
		t.Fatalf("sendgrid source response: %+v", src)
	}
	return src
}

// sgMultipart builds one Inbound Parse body: scalar fields in order,
// then file parts.
func sgMultipart(t *testing.T, fields [][2]string, files [][3]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, f := range fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		pw, err := w.CreateFormFile(f[0], f[1])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pw.Write([]byte(f[2])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), w.FormDataContentType()
}

func postSendGridInbound(t *testing.T, r http.Handler, token string, body []byte, contentType string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/inbound/sendgrid/"+token, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func sgAcceptedID(t *testing.T, rec *httptest.ResponseRecorder) (string, bool) {
	t.Helper()
	var accepted struct {
		Status    string `json:"status"`
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		t.Fatalf("sendgrid inbound response %q: %v", rec.Body, err)
	}
	return accepted.ID, accepted.Duplicate
}

func TestSendGridInboundRawPostStoresMail(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createSendGridInboundSource(t, r, key, nil)
	if src.CredentialsSet {
		t.Fatalf("no-key sendgrid source reports credentials_set: %+v", src)
	}

	body, ct := sgMultipart(t, [][2]string{
		{"to", "Team Inbox <inbound@example.com>"},
		{"cc", "archive@example.com"},
		{"from", "sender@example.com"},
		{"subject", "SendGrid inbound"},
		{"email", sgRawMail},
	}, [][3]string{
		// An attachment part alongside the raw field must not break
		// ingest (it is ignored: the raw MIME already carries it).
		{"attachment1", "notes.txt", "separate attachment copy"},
	})
	rec := postSendGridInbound(t, r, *src.Token, body, ct, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("sendgrid inbound post: %d %s", rec.Code, rec.Body)
	}
	id, duplicate := sgAcceptedID(t, rec)
	if duplicate {
		t.Fatalf("first post reports duplicate: %s", rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+id, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get stored inbound: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		Source     string   `json:"source"`
		Recipients []string `json:"recipients"`
		Subject    string   `json:"subject"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Source != "sendgrid" || detail.Subject != "SendGrid inbound" {
		t.Fatalf("stored inbound: %+v", detail)
	}
	// Envelope from the to field (display name parsed away) plus cc.
	if len(detail.Recipients) != 2 || detail.Recipients[0] != "inbound@example.com" || detail.Recipients[1] != "archive@example.com" {
		t.Fatalf("envelope recipients = %v, want to+cc fields", detail.Recipients)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+id+"/raw", key, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != sgRawMail {
		t.Fatalf("raw round trip: %d %q", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/inbound-sources/"+src.ID, key, nil, nil); decodeSource(t, rec).LastUsedAt == nil {
		t.Fatalf("last_used_at after sendgrid post: %s", rec.Body)
	}
}

func TestSendGridInboundSignedAcceptedBadRejected(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	priv, pub := sendgridWebhookKeys(t)
	src := createSendGridInboundSource(t, r, key, map[string]any{"public_key": pub})
	if !src.CredentialsSet {
		t.Fatalf("signed sendgrid source should report credentials_set: %+v", src)
	}

	body, ct := sgMultipart(t, [][2]string{
		{"to", "inbound@example.com"},
		{"email", sgRawMail},
	}, nil)
	ts := "1700000000"
	sig := signSendGridWebhook(t, priv, ts, body)

	// Unsigned (no headers) and wrongly signed posts store nothing.
	if rec := postSendGridInbound(t, r, *src.Token, body, ct, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned post: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	if rec := postSendGridInbound(t, r, *src.Token, body, ct, map[string]string{
		"X-Twilio-Email-Event-Webhook-Timestamp": ts,
		"X-Twilio-Email-Event-Webhook-Signature": "AAAA",
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature post: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	// A signature over different bytes (tampered body) also fails.
	tampered, _ := sgMultipart(t, [][2]string{
		{"to", "victim@example.com"},
		{"email", sgRawMail},
	}, nil)
	if rec := postSendGridInbound(t, r, *src.Token, tampered, ct, map[string]string{
		"X-Twilio-Email-Event-Webhook-Timestamp": ts,
		"X-Twilio-Email-Event-Webhook-Signature": sig,
	}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered post: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 0 {
		t.Fatalf("stored %d messages after signature failures, want 0", n)
	}

	rec := postSendGridInbound(t, r, *src.Token, body, ct, map[string]string{
		"X-Twilio-Email-Event-Webhook-Timestamp": ts,
		"X-Twilio-Email-Event-Webhook-Signature": sig,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("signed post: %d %s", rec.Code, rec.Body)
	}
	id, _ := sgAcceptedID(t, rec)
	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+id+"/raw", key, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != sgRawMail {
		t.Fatalf("signed raw round trip: %d %q", rec.Code, rec.Body)
	}
}

func TestSendGridInboundDuplicateDeduped(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createSendGridInboundSource(t, r, key, nil)

	body, ct := sgMultipart(t, [][2]string{
		{"to", "inbound@example.com"},
		{"email", sgRawMail},
	}, nil)
	rec := postSendGridInbound(t, r, *src.Token, body, ct, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("first post: %d %s", rec.Code, rec.Body)
	}
	id1, dup1 := sgAcceptedID(t, rec)

	// Same raw mail in a fresh multipart envelope (new boundary).
	body2, ct2 := sgMultipart(t, [][2]string{
		{"to", "inbound@example.com"},
		{"email", sgRawMail},
	}, nil)
	rec = postSendGridInbound(t, r, *src.Token, body2, ct2, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("duplicate post: %d %s", rec.Code, rec.Body)
	}
	id2, dup2 := sgAcceptedID(t, rec)
	if dup1 || !dup2 || id1 != id2 {
		t.Fatalf("duplicate flags/ids: first %q %v, second %q %v", id1, dup1, id2, dup2)
	}
	if n := inboundCount(t, r, key); n != 1 {
		t.Fatalf("stored %d messages after duplicate post, want 1", n)
	}
}

func TestSendGridInboundFieldsReassembly(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createSendGridInboundSource(t, r, key, nil)

	body, ct := sgMultipart(t, [][2]string{
		{"from", "sender@example.com"},
		{"to", "inbound@example.com"},
		{"cc", "archive@example.com"},
		{"subject", "Parsed fields mail"},
		{"text", "hello from fields"},
		{"html", "<p>hello from fields</p>"},
	}, [][3]string{
		{"attachment1", "hello.txt", "attachment body"},
	})
	rec := postSendGridInbound(t, r, *src.Token, body, ct, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("fields post: %d %s", rec.Code, rec.Body)
	}
	id, duplicate := sgAcceptedID(t, rec)
	if duplicate {
		t.Fatalf("fields post reports duplicate: %s", rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+id, key, nil, nil)
	var detail struct {
		Recipients []string `json:"recipients"`
		Subject    string   `json:"subject"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Subject != "Parsed fields mail" || len(detail.Recipients) != 2 {
		t.Fatalf("reassembled detail: %+v", detail)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+id+"/raw", key, nil, nil)
	raw := rec.Body.String()
	for _, want := range []string{
		"From: sender@example.com",
		"Subject: Parsed fields mail",
		base64.StdEncoding.EncodeToString([]byte("hello from fields")),
		base64.StdEncoding.EncodeToString([]byte("attachment body")),
		"hello.txt",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("reassembled raw missing %q:\n%s", want, raw)
		}
	}
}

func TestSendGridInboundMissingRawAndFields(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createSendGridInboundSource(t, r, key, nil)

	body, ct := sgMultipart(t, [][2]string{{"unrelated", "nothing usable"}}, nil)
	if rec := postSendGridInbound(t, r, *src.Token, body, ct, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty post: %d, want 400 (%s)", rec.Code, rec.Body)
	}
	// Fields without any recipient cannot be reassembled either.
	body, ct = sgMultipart(t, [][2]string{{"subject", "no recipients"}, {"text", "hi"}}, nil)
	if rec := postSendGridInbound(t, r, *src.Token, body, ct, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("recipientless post: %d, want 400 (%s)", rec.Code, rec.Body)
	}
	// Not multipart at all.
	if rec := postSendGridInbound(t, r, *src.Token, []byte(sgRawMail), "message/rfc822", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-multipart post: %d, want 400 (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 0 {
		t.Fatalf("stored %d messages after invalid posts, want 0", n)
	}
}

func TestSendGridInboundSourceCredentialsAndToken(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	_, pub := sendgridWebhookKeys(t)

	// A garbage public key is refused at create time.
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "bad-key", "type": "sendgrid",
		"credentials": map[string]any{"public_key": "not-a-key"},
	}, nil); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_request" {
		t.Fatalf("sendgrid with garbage public_key: %d %s, want 400 invalid_request", rec.Code, rec.Body)
	}

	src := createSendGridInboundSource(t, r, key, map[string]any{"public_key": pub})
	var sealed []byte
	if err := d.DB.QueryRow(context.Background(), `SELECT credentials_encrypted FROM inbound_sources WHERE id = $1`, src.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if len(sealed) == 0 || strings.Contains(string(sealed), pub) {
		t.Fatalf("public key not sealed at rest: %q", sealed)
	}
	// The create/list/get responses never return the key itself.
	for _, path := range []string{"/v1/inbound-sources", "/v1/inbound-sources/" + src.ID} {
		rec := jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), pub) {
			t.Fatalf("GET %s leaked the public key: %d %s", path, rec.Code, rec.Body)
		}
	}

	body, ct := sgMultipart(t, [][2]string{{"to", "inbound@example.com"}, {"email", sgRawMail}}, nil)

	// Unknown, malformed and foreign-type tokens answer 404.
	if rec := postSendGridInbound(t, r, "ins_unknowntoken00000000000000", body, ct, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown token: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	if rec := postSendGridInbound(t, r, "not-a-token", body, ct, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("malformed token: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{"name": "pusher", "type": "push"}, nil)
	push := decodeSource(t, rec)
	if rec := postSendGridInbound(t, r, *push.Token, body, ct, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("push token on sendgrid endpoint: %d, want 404 (%s)", rec.Code, rec.Body)
	}

	// Rotation replaces the endpoint token at once.
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources/"+src.ID+"/rotate-token", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate sendgrid token: %d %s", rec.Code, rec.Body)
	}
	var rotated struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil || !strings.HasPrefix(rotated.Token, "ins_") || rotated.Token == *src.Token {
		t.Fatalf("rotated token response: %s", rec.Body)
	}
	if rec := postSendGridInbound(t, r, *src.Token, body, ct, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("old token after rotation: %d, want 404", rec.Code)
	}

	// Clearing the public key (explicit empty on PATCH) returns the
	// source to token-only authentication, merged onto the stored blob.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{
		"credentials": map[string]any{"public_key": pub},
	}, nil)
	if rec.Code != http.StatusOK || !decodeSource(t, rec).CredentialsSet {
		t.Fatalf("patch public_key back: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT credentials_encrypted FROM inbound_sources WHERE id = $1`, src.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, err := secret.Open(d.SecretKey, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		t.Fatal(err)
	}
	if creds.WebhookPublicKey != pub {
		t.Fatalf("sealed sendgrid credentials: %+v", creds)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{
		"credentials": map[string]any{"public_key": ""},
	}, nil)
	if rec.Code != http.StatusOK || decodeSource(t, rec).CredentialsSet {
		t.Fatalf("clear public_key: %d %s", rec.Code, rec.Body)
	}
	if rec := postSendGridInbound(t, r, rotated.Token, body, ct, nil); rec.Code != http.StatusOK {
		t.Fatalf("token-only post after clearing key: %d %s", rec.Code, rec.Body)
	}

	// Disabling the source answers its token exactly like an unknown one.
	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{"enabled": false}, nil); rec.Code != http.StatusOK {
		t.Fatalf("disable sendgrid source: %d %s", rec.Code, rec.Body)
	}
	if rec := postSendGridInbound(t, r, rotated.Token, body, ct, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("disabled sendgrid source: %d, want 404", rec.Code)
	}
}

func seedSendGridBasicAuth(t *testing.T, d Deps, sourceID, user, pass string) {
	t.Helper()
	plain, err := store.InboundSourceCredentials{WebhookUsername: user, WebhookPassword: pass}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secret.Seal(d.SecretKey, plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(context.Background(), `UPDATE inbound_sources SET credentials_encrypted = $1 WHERE id = $2`, sealed, sourceID); err != nil {
		t.Fatal(err)
	}
}

func TestSendGridInboundBasicAuth(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createSendGridInboundSource(t, r, key, nil)
	seedSendGridBasicAuth(t, d, src.ID, "herald", "sg-pass")

	body, ct := sgMultipart(t, [][2]string{{"to", "inbound@example.com"}, {"email", sgRawMail}}, nil)
	basic := func(user, pass string) map[string]string {
		return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))}
	}
	if rec := postSendGridInbound(t, r, *src.Token, body, ct, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no basic auth: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	if rec := postSendGridInbound(t, r, *src.Token, body, ct, basic("herald", "wrong")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong basic auth: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	if rec := postSendGridInbound(t, r, *src.Token, body, ct, basic("other", "sg-pass")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong user: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 0 {
		t.Fatalf("stored %d messages after basic-auth failures, want 0", n)
	}
	rec := postSendGridInbound(t, r, *src.Token, body, ct, basic("herald", "sg-pass"))
	if rec.Code != http.StatusOK {
		t.Fatalf("correct basic auth: %d, want 200 (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 1 {
		t.Fatalf("stored %d messages after correct basic auth, want 1", n)
	}
}
