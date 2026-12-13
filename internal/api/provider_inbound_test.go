package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

const (
	mailgunTestKey  = "mg-signing-key-test"
	mailgunTestTS   = "1700000000"
	mailgunTestTok  = "route-token-1"
	mailgunRawJane  = "From: sender@example.com\r\nTo: inbound@example.com\r\nSubject: Mailgun inbound\r\nMessage-ID: <mg-in-1@example.com>\r\n\r\nhello from Mailgun\r\n"
	postmarkRawJane = "From: sender@example.com\r\nTo: inbound@example.com\r\nSubject: Postmark inbound\r\nMessage-ID: <pm-in-1@example.com>\r\n\r\nhello from Postmark\r\n"
)

func mailgunSign(key, ts, tok string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(ts + tok))
	return hex.EncodeToString(mac.Sum(nil))
}

func createMailgunSource(t *testing.T, r http.Handler, key, name string) inboundSourceResponse {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": name, "type": "mailgun",
		"credentials": map[string]any{"signing_key": mailgunTestKey},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create mailgun source: %d %s", rec.Code, rec.Body)
	}
	src := decodeSource(t, rec)
	if src.Type != "mailgun" || src.Token == nil || !strings.HasPrefix(*src.Token, "ins_") || !src.CredentialsSet {
		t.Fatalf("mailgun source response: %+v", src)
	}
	if strings.Contains(rec.Body.String(), mailgunTestKey) {
		t.Fatalf("create response leaked the signing key: %s", rec.Body)
	}
	return src
}

func createPostmarkSource(t *testing.T, r http.Handler, key, name, user, pass string) inboundSourceResponse {
	t.Helper()
	body := map[string]any{"name": name, "type": "postmark"}
	if user != "" || pass != "" {
		body["credentials"] = map[string]any{"webhook_username": user, "webhook_password": pass}
	}
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create postmark source: %d %s", rec.Code, rec.Body)
	}
	src := decodeSource(t, rec)
	if src.Type != "postmark" || src.Token == nil || !strings.HasPrefix(*src.Token, "ins_") {
		t.Fatalf("postmark source response: %+v", src)
	}
	if pass != "" && strings.Contains(rec.Body.String(), pass) {
		t.Fatalf("create response leaked the webhook password: %s", rec.Body)
	}
	return src
}

// postMailgun sends one Routes-shaped multipart post. Form signature
// fields are added unless sigTS is empty and formSig is false (then the
// caller passes header signature via headers).
func postMailgun(t *testing.T, r http.Handler, token string, fields [][2]string, formSig bool, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, f := range fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			t.Fatal(err)
		}
	}
	if formSig {
		_ = w.WriteField("timestamp", mailgunTestTS)
		_ = w.WriteField("token", mailgunTestTok)
		_ = w.WriteField("signature", mailgunSign(mailgunTestKey, mailgunTestTS, mailgunTestTok))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/inbound/mailgun/"+token, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func mailgunRawFields() [][2]string {
	return [][2]string{
		{"recipient", "Archive <archive@example.com>"},
		{"sender", "sender@example.com"},
		{"subject", "Mailgun inbound"},
		{"body-plain", "hello from Mailgun\r\n"},
		{"message", mailgunRawJane},
	}
}

func postPostmark(t *testing.T, r http.Handler, token, user, pass string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/inbound/postmark/"+token, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func postmarkPayload(raw string) map[string]any {
	return map[string]any{
		"RawEmail":  base64.StdEncoding.EncodeToString([]byte(raw)),
		"From":      "sender@example.com",
		"To":        "Inbound <inbound@example.com>",
		"Cc":        "copy@example.com",
		"Subject":   "Postmark inbound",
		"MessageID": "<pm-in-1@example.com>",
		"TextBody":  "hello from Postmark\r\n",
	}
}

func acceptedID(t *testing.T, rec *httptest.ResponseRecorder) (string, bool) {
	t.Helper()
	var out struct {
		Status    string `json:"status"`
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("accepted response %q: %v", rec.Body, err)
	}
	return out.ID, out.Duplicate
}

func storedInbound(t *testing.T, r http.Handler, key, id string) (source string, recipients []string, subject string) {
	t.Helper()
	rec := jsonRequest(t, r, "GET", "/v1/inbound/"+id, key, nil, nil)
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
	return detail.Source, detail.Recipients, detail.Subject
}

func TestMailgunInboundStoresRawMessage(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createMailgunSource(t, r, key, "mg-in")

	// Header-carried signature (some Mailgun senders sign into headers).
	rec := postMailgun(t, r, *src.Token, mailgunRawFields(), false, map[string]string{
		"signature": mailgunSign(mailgunTestKey, mailgunTestTS, mailgunTestTok),
		"timestamp": mailgunTestTS,
		"token":     mailgunTestTok,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("mailgun post: %d %s", rec.Code, rec.Body)
	}
	id, dup := acceptedID(t, rec)
	if dup {
		t.Fatalf("first mailgun post reported duplicate")
	}
	source, recipients, subject := storedInbound(t, r, key, id)
	if source != "mailgun" || subject != "Mailgun inbound" {
		t.Fatalf("stored inbound source=%q subject=%q", source, subject)
	}
	// Envelope comes from the posted recipient field, not the raw To.
	if len(recipients) != 1 || recipients[0] != "archive@example.com" {
		t.Fatalf("envelope recipients = %v, want the posted recipient", recipients)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+id+"/raw", key, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != mailgunRawJane {
		t.Fatalf("raw round trip not byte-identical: %d %q", rec.Code, rec.Body)
	}

	// A byte-identical retry (form-field signature this time) dedupes.
	rec = postMailgun(t, r, *src.Token, mailgunRawFields(), true, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mailgun retry: %d %s", rec.Code, rec.Body)
	}
	if id2, dup := acceptedID(t, rec); !dup || id2 != id {
		t.Fatalf("retry = id %q duplicate %v, want same id deduped", id2, dup)
	}
	if n := inboundCount(t, r, key); n != 1 {
		t.Fatalf("stored %d messages after retry, want 1", n)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/inbound-sources/"+src.ID, key, nil, nil); decodeSource(t, rec).LastUsedAt == nil {
		t.Fatalf("last_used_at after mailgun post: %s", rec.Body)
	}
}

func TestMailgunInboundReconstructsWithoutRawField(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createMailgunSource(t, r, key, "mg-recon")

	rec := postMailgun(t, r, *src.Token, [][2]string{
		{"recipient", "inbound@example.com"},
		{"sender", "sender@example.com"},
		{"subject", "Reconstructed subject"},
		{"body-plain", "plain body from mailgun\r\n"},
		{"body-html", "<p>html body</p>\r\n"},
	}, true, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mailgun reconstructed post: %d %s", rec.Code, rec.Body)
	}
	id, _ := acceptedID(t, rec)
	source, recipients, subject := storedInbound(t, r, key, id)
	if source != "mailgun" || subject != "Reconstructed subject" || len(recipients) != 1 || recipients[0] != "inbound@example.com" {
		t.Fatalf("stored reconstructed: source=%q subject=%q recipients=%v", source, subject, recipients)
	}
	rawRec := jsonRequest(t, r, "GET", "/v1/inbound/"+id+"/raw", key, nil, nil)
	if rawRec.Code != http.StatusOK || !strings.Contains(rawRec.Body.String(), "plain body from mailgun") || !strings.Contains(rawRec.Body.String(), "From: sender@example.com") {
		t.Fatalf("reconstructed raw: %d %q", rawRec.Code, rawRec.Body)
	}
}

func TestMailgunInboundBadSignatureNotStored(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createMailgunSource(t, r, key, "mg-auth")

	// Wrong signature (form fields).
	bad := append(mailgunRawFields(),
		[2]string{"timestamp", mailgunTestTS},
		[2]string{"token", mailgunTestTok},
		[2]string{"signature", mailgunSign("wrong-key", mailgunTestTS, mailgunTestTok)},
	)
	if rec := postMailgun(t, r, *src.Token, bad, false, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong signature: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	// Missing signature entirely.
	if rec := postMailgun(t, r, *src.Token, mailgunRawFields(), false, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing signature: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	// Unknown and malformed tokens answer 404 like SES.
	if rec := postMailgun(t, r, "ins_unknowntoken00000000000000", mailgunRawFields(), true, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown token: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	if rec := postMailgun(t, r, "not-a-token", mailgunRawFields(), true, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("malformed token: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	// A postmark source's token does not name a mailgun endpoint.
	pm := createPostmarkSource(t, r, key, "pm-other", "", "")
	if rec := postMailgun(t, r, *pm.Token, mailgunRawFields(), true, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("postmark token on mailgun endpoint: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 0 {
		t.Fatalf("stored %d messages after auth failures, want 0", n)
	}
}

func TestMailgunInboundSourceValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	for name, body := range map[string]map[string]any{
		"bare":        {"name": "bare", "type": "mailgun"},
		"empty-creds": {"name": "empty-creds", "type": "mailgun", "credentials": map[string]any{}},
		"empty-key":   {"name": "empty-key", "type": "mailgun", "credentials": map[string]any{"signing_key": ""}},
	} {
		if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, body, nil); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_request" {
			t.Fatalf("%s: %d %s, want 400 invalid_request", name, rec.Code, rec.Body)
		}
	}
	src := createMailgunSource(t, r, key, "mg-validated")
	// Credentials are never returned by reads either.
	rec := jsonRequest(t, r, "GET", "/v1/inbound-sources/"+src.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), mailgunTestKey) {
		t.Fatalf("get mailgun source leaks signing key: %d %s", rec.Code, rec.Body)
	}
	// Blanking the key on PATCH is refused (merged key must stay non-empty).
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{
		"credentials": map[string]any{"signing_key": ""},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch mailgun empty signing_key: %d %s, want 400", rec.Code, rec.Body)
	}
	// Token rotation replaces the endpoint token at once.
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources/"+src.ID+"/rotate-token", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate mailgun token: %d %s", rec.Code, rec.Body)
	}
	var rotated struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil || !strings.HasPrefix(rotated.Token, "ins_") {
		t.Fatalf("rotated token response: %s", rec.Body)
	}
	if rec := postMailgun(t, r, *src.Token, mailgunRawFields(), true, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("old token after rotation: %d, want 404", rec.Code)
	}
}

func TestPostmarkInboundStoresRawMessage(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createPostmarkSource(t, r, key, "pm-in", "herald", "s3cret-pass")

	rec := postPostmark(t, r, *src.Token, "herald", "s3cret-pass", postmarkPayload(postmarkRawJane))
	if rec.Code != http.StatusOK {
		t.Fatalf("postmark post: %d %s", rec.Code, rec.Body)
	}
	id, dup := acceptedID(t, rec)
	if dup {
		t.Fatalf("first postmark post reported duplicate")
	}
	source, recipients, subject := storedInbound(t, r, key, id)
	if source != "postmark" || subject != "Postmark inbound" {
		t.Fatalf("stored inbound source=%q subject=%q", source, subject)
	}
	// Envelope is To + Cc parsed from the payload.
	if len(recipients) != 2 || recipients[0] != "inbound@example.com" || recipients[1] != "copy@example.com" {
		t.Fatalf("envelope recipients = %v, want payload To+Cc", recipients)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+id+"/raw", key, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != postmarkRawJane {
		t.Fatalf("raw round trip not byte-identical: %d %q", rec.Code, rec.Body)
	}
	// Byte-identical retry dedupes without a second row.
	rec = postPostmark(t, r, *src.Token, "herald", "s3cret-pass", postmarkPayload(postmarkRawJane))
	if rec.Code != http.StatusOK {
		t.Fatalf("postmark retry: %d %s", rec.Code, rec.Body)
	}
	if id2, dup := acceptedID(t, rec); !dup || id2 != id {
		t.Fatalf("retry = id %q duplicate %v, want same id deduped", id2, dup)
	}
	if n := inboundCount(t, r, key); n != 1 {
		t.Fatalf("stored %d messages after retry, want 1", n)
	}
}

func TestPostmarkInboundBasicAuthMismatchNotStored(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	src := createPostmarkSource(t, r, key, "pm-auth", "herald", "s3cret-pass")

	for name, pair := range map[string][2]string{
		"missing": {"", ""},
		"wrong":   {"herald", "nope"},
		"other":   {"someone", "s3cret-pass"},
	} {
		user, pass := pair[0], pair[1]
		if rec := postPostmark(t, r, *src.Token, user, pass, postmarkPayload(postmarkRawJane)); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s basic auth: %d, want 401 (%s)", name, rec.Code, rec.Body)
		}
	}
	// Correct credentials still store.
	if rec := postPostmark(t, r, *src.Token, "herald", "s3cret-pass", postmarkPayload(postmarkRawJane)); rec.Code != http.StatusOK {
		t.Fatalf("correct basic auth: %d %s", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 1 {
		t.Fatalf("stored %d messages, want only the authenticated one", n)
	}
	// Unknown token answers 404 (checked even without auth).
	if rec := postPostmark(t, r, "ins_unknowntoken00000000000000", "", "", postmarkPayload(postmarkRawJane)); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown token: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	// Missing RawEmail stores nothing.
	noRaw := postmarkPayload(postmarkRawJane)
	delete(noRaw, "RawEmail")
	if rec := postPostmark(t, r, *src.Token, "herald", "s3cret-pass", noRaw); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing RawEmail: %d, want 400 (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 1 {
		t.Fatalf("stored %d messages after missing RawEmail, want 1", n)
	}
}

func TestPostmarkInboundSourceValidation(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	// Half a Basic Auth pair is refused at creation.
	for name, creds := range map[string]map[string]any{
		"user-only": {"webhook_username": "herald"},
		"pass-only": {"webhook_password": "s3cret-pass"},
	} {
		body := map[string]any{"name": name, "type": "postmark", "credentials": creds}
		if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, body, nil); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_request" {
			t.Fatalf("%s: %d %s, want 400 invalid_request", name, rec.Code, rec.Body)
		}
	}
	// No pair at all is fine: the token alone authenticates.
	open := createPostmarkSource(t, r, key, "pm-open", "", "")
	if rec := postPostmark(t, r, *open.Token, "", "", postmarkPayload(postmarkRawJane)); rec.Code != http.StatusOK {
		t.Fatalf("postmark without basic pair: %d %s", rec.Code, rec.Body)
	}
	// A pair is sealed and never returned.
	src := createPostmarkSource(t, r, key, "pm-validated", "herald", "s3cret-pass")
	rec := jsonRequest(t, r, "GET", "/v1/inbound-sources/"+src.ID, key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "s3cret-pass") || !strings.Contains(rec.Body.String(), `"credentials_set":true`) {
		t.Fatalf("get postmark source: %d %s", rec.Code, rec.Body)
	}
	// Clearing only one half on PATCH leaves a half pair -> 400.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{
		"credentials": map[string]any{"webhook_password": ""},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch postmark half pair: %d %s, want 400", rec.Code, rec.Body)
	}
}

func TestMailgunInboundStorageFailureAnswers5xx(t *testing.T) {
	// The handler holds a concrete *store.Store, so there is no fake-store
	// seam: closing the pool makes every store read fail, which must
	// answer 5xx (provider retries) rather than acking or storing. The
	// store-failure branch in storeProviderInbound (AcceptPushed error ->
	// 503) is exercised by the same 503 contract; this covers the
	// lookup-failure half of it end to end.
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	mg := createMailgunSource(t, r, key, "mg-fail")
	pm := createPostmarkSource(t, r, key, "pm-fail", "", "")
	d.DB.Close()
	if rec := postMailgun(t, r, *mg.Token, mailgunRawFields(), true, nil); rec.Code < 500 || rec.Code > 599 {
		t.Fatalf("mailgun with dead store: %d, want 5xx (%s)", rec.Code, rec.Body)
	}
	if rec := postPostmark(t, r, *pm.Token, "", "", postmarkPayload(postmarkRawJane)); rec.Code < 500 || rec.Code > 599 {
		t.Fatalf("postmark with dead store: %d, want 5xx (%s)", rec.Code, rec.Body)
	}
}
