package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// fakeReceiptS3 is a path-style S3 stand-in for the bucket SES receipt
// rules write to: GET /<bucket>/<key> serves a programmed object.
type fakeReceiptS3 struct {
	mu       sync.Mutex
	objects  map[string][]byte
	fail500  bool
	requests int
	auth     string
	path     string
}

func (f *fakeReceiptS3) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests++
		f.auth = r.Header.Get("Authorization")
		f.path = r.URL.Path
		if f.fail500 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.Method == http.MethodHead && !strings.Contains(strings.Trim(r.URL.Path, "/"), "/") {
			w.WriteHeader(http.StatusOK)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)
		if len(parts) != 2 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data, ok := f.objects[parts[1]]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(data)
	})
}

func (f *fakeReceiptS3) seen() (int, string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests, f.auth, f.path
}

type sesInboundSetup struct {
	d         Deps
	signer    *snsTestSigner
	s3        *fakeReceiptS3
	confirmed []string
}

func newSESInboundSetup(t *testing.T) *sesInboundSetup {
	t.Helper()
	s := &sesInboundSetup{s3: &fakeReceiptS3{objects: map[string][]byte{}}}
	s3srv := httptest.NewServer(s.s3.handler())
	t.Cleanup(s3srv.Close)
	d := deps(testdb.New(t))
	d.SESS3Endpoint = s3srv.URL
	s.signer = newSNSTestSigner(t)
	d.FeedbackHTTPClient = &http.Client{Transport: snsRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.String(), "ConfirmSubscription") {
			s.confirmed = append(s.confirmed, r.URL.String())
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(s.signer.certPEM)), Header: make(http.Header)}, nil
	})}
	s.d = d
	return s
}

func (s *sesInboundSetup) createSES(t *testing.T, r http.Handler, key string) inboundSourceResponse {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "ses-in", "type": "ses",
		"credentials": map[string]any{"access_key_id": "AKIDEXAMPLE", "secret_access_key": "test-secret", "region": "eu-west-1"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ses source: %d %s", rec.Code, rec.Body)
	}
	src := decodeSource(t, rec)
	if src.Type != "ses" || src.Token == nil || !strings.HasPrefix(*src.Token, "ins_") || !src.CredentialsSet {
		t.Fatalf("ses source response: %+v", src)
	}
	if strings.Contains(rec.Body.String(), "test-secret") {
		t.Fatalf("create response leaked the AWS secret: %s", rec.Body)
	}
	return src
}

func (s *sesInboundSetup) post(t *testing.T, r http.Handler, token string, env map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/inbound/ses/"+token, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func (s *sesInboundSetup) notification(t *testing.T, message string) map[string]string {
	t.Helper()
	return s.signer.signSNS(t, map[string]string{
		"Type": "Notification", "MessageId": "sns-in-1",
		"TopicArn": testTopicARN, "Message": message,
		"Timestamp": "2026-12-09T10:00:00.000Z", "Subject": "AWS Notification Message",
	})
}

func sesReceiptMessage(recipients, bucket, key string) string {
	return `{"notificationType":"Received","mail":{"messageId":"ses-msg-1","destination":["header-only@example.com"]},"receipt":{"recipients":[` + recipientList(recipients) + `],"action":{"type":"S3","bucketName":"` + bucket + `","objectKeyPrefix":"inbound","objectKey":"` + key + `"}}}`
}

func recipientList(csv string) string {
	parts := strings.Split(csv, ",")
	for i, p := range parts {
		parts[i] = `"` + strings.TrimSpace(p) + `"`
	}
	return strings.Join(parts, ",")
}

func inboundCount(t *testing.T, r http.Handler, key string) int {
	t.Helper()
	rec := jsonRequest(t, r, "GET", "/v1/inbound", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list inbound: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []struct {
			ID         string   `json:"id"`
			Source     string   `json:"source"`
			Recipients []string `json:"recipients"`
			Subject    string   `json:"subject"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("list inbound body %q: %v", rec.Body, err)
	}
	return len(list.Data)
}

const sesRawMail = "From: sender@example.com\r\nTo: inbound@example.com\r\nSubject: SES inbound\r\nMessage-ID: <ses-in-1@example.com>\r\n\r\nhello from SES\r\n"

func TestSESInboundSourceProbe(t *testing.T) {
	s := newSESInboundSetup(t)
	d := s.d
	r := New(d)
	key := projectAndKey(t, d)

	// Create a pinned SES source and probe its bucket.
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "ses-probe", "type": "ses",
		"credentials": map[string]any{
			"access_key_id": "AKIDEXAMPLE", "secret_access_key": "test-secret",
			"region": "eu-west-1", "bucket_name": "receipt-bucket",
		},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	src := decodeSource(t, rec)
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources/"+src.ID+"/test", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("probe: %d %s", rec.Code, rec.Body)
	}
	var result struct {
		ID     string `json:"id"`
		Type   string `json:"type"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.ID != src.ID || result.Type != "ses" || !strings.Contains(result.Detail, "receipt-bucket") {
		t.Fatalf("probe result: %+v", result)
	}

	// A source without a bucket allowlist reports actionable guidance.
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "ses-unpinned", "type": "ses",
		"credentials": map[string]any{"access_key_id": "AKIDEXAMPLE", "secret_access_key": "test-secret"},
	}, nil)
	unpinned := decodeSource(t, rec)
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources/"+unpinned.ID+"/test", key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) || !strings.Contains(rec.Body.String(), "S3 bucket allowlist") {
		t.Fatalf("unpinned probe: %d %s", rec.Code, rec.Body)
	}

	// Token-only source types have no outbound bucket to probe.
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{"name": "push-only", "type": "push"}, nil)
	push := decodeSource(t, rec)
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources/"+push.ID+"/test", key, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("push probe: %d %s", rec.Code, rec.Body)
	}
}

func TestSESInboundNotificationStoresMail(t *testing.T) {
	s := newSESInboundSetup(t)
	s.s3.objects["inbound/mail1"] = []byte(sesRawMail)
	key := projectAndKey(t, s.d)
	r := New(s.d)
	src := s.createSES(t, r, key)

	msg := sesReceiptMessage("inbound@example.com,archive@example.com", "mail-bucket", "inbound/mail1")
	rec := s.post(t, r, *src.Token, s.notification(t, msg))
	if rec.Code != http.StatusOK {
		t.Fatalf("ses notification: %d %s", rec.Code, rec.Body)
	}
	var accepted struct {
		Status    string `json:"status"`
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" || accepted.Duplicate {
		t.Fatalf("ses notification response %q: %v", rec.Body, err)
	}

	// The S3 fetch used the source's credentials against the notification's
	// bucket and full object key.
	n, auth, path := s.s3.seen()
	if n != 1 || path != "/mail-bucket/inbound/mail1" {
		t.Fatalf("s3 fetch: %d requests path %q", n, path)
	}
	for _, want := range []string{"AWS4-HMAC-SHA256", "Credential=AKIDEXAMPLE/", "eu-west-1/s3/aws4_request"} {
		if !strings.Contains(auth, want) {
			t.Fatalf("s3 Authorization %q missing %q", auth, want)
		}
	}

	// Stored through the one accept path: source names the transport,
	// envelope recipients are the receipt's (not mail.destination's).
	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID, key, nil, nil)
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
	if detail.Source != "ses" || detail.Subject != "SES inbound" {
		t.Fatalf("stored inbound: %+v", detail)
	}
	if len(detail.Recipients) != 2 || detail.Recipients[0] != "inbound@example.com" || detail.Recipients[1] != "archive@example.com" {
		t.Fatalf("envelope recipients = %v, want the receipt recipients", detail.Recipients)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID+"/raw", key, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != sesRawMail {
		t.Fatalf("raw round trip: %d %q", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/inbound-sources/"+src.ID, key, nil, nil); decodeSource(t, rec).LastUsedAt == nil {
		t.Fatalf("last_used_at after ses notification: %s", rec.Body)
	}
}

func TestSESInboundAuthFailures(t *testing.T) {
	s := newSESInboundSetup(t)
	s.s3.objects["inbound/mail1"] = []byte(sesRawMail)
	key := projectAndKey(t, s.d)
	r := New(s.d)
	src := s.createSES(t, r, key)
	msg := sesReceiptMessage("inbound@example.com", "mail-bucket", "inbound/mail1")

	if rec := s.post(t, r, "ins_unknowntoken00000000000000", s.notification(t, msg)); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown token: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	if rec := s.post(t, r, "not-a-token", s.notification(t, msg)); rec.Code != http.StatusNotFound {
		t.Fatalf("malformed token: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	bad := s.notification(t, msg)
	bad["Signature"] = "AAAA"
	if rec := s.post(t, r, *src.Token, bad); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	tampered := s.notification(t, msg)
	tampered["Message"] = sesReceiptMessage("victim@example.com", "mail-bucket", "inbound/mail1")
	if rec := s.post(t, r, *src.Token, tampered); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered message: %d, want 401 (%s)", rec.Code, rec.Body)
	}
	// A push source's token does not name a ses endpoint.
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{"name": "pusher", "type": "push"}, nil)
	push := decodeSource(t, rec)
	if rec := s.post(t, r, *push.Token, s.notification(t, msg)); rec.Code != http.StatusNotFound {
		t.Fatalf("push token on ses endpoint: %d, want 404 (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 0 {
		t.Fatalf("stored %d messages after auth failures, want 0", n)
	}
	if n, _, _ := s.s3.seen(); n != 0 {
		t.Fatalf("s3 fetched %d times after auth failures, want 0", n)
	}
}

func TestSESInboundSubscriptionConfirmation(t *testing.T) {
	s := newSESInboundSetup(t)
	key := projectAndKey(t, s.d)
	r := New(s.d)
	src := s.createSES(t, r, key)
	env := s.signer.signSNS(t, map[string]string{
		"Type": "SubscriptionConfirmation", "MessageId": "sns-sub-1",
		"TopicArn": testTopicARN, "Message": "You have chosen to subscribe to the topic.",
		"Timestamp":    "2026-12-09T10:00:00.000Z",
		"SubscribeURL": "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription&Token=abc123",
		"Token":        "abc123",
	})
	rec := s.post(t, r, *src.Token, env)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscription confirmation: %d %s", rec.Code, rec.Body)
	}
	if len(s.confirmed) != 1 || !strings.Contains(s.confirmed[0], "ConfirmSubscription") {
		t.Fatalf("subscribe URL fetches = %v, want one confirmation GET", s.confirmed)
	}
}

func TestSESInboundS3FailureStoresNothing(t *testing.T) {
	s := newSESInboundSetup(t)
	key := projectAndKey(t, s.d)
	r := New(s.d)
	src := s.createSES(t, r, key)
	msg := sesReceiptMessage("inbound@example.com", "mail-bucket", "inbound/missing")

	rec := s.post(t, r, *src.Token, s.notification(t, msg))
	if rec.Code < 500 || rec.Code > 599 {
		t.Fatalf("missing S3 object: %d, want 5xx so SNS retries (%s)", rec.Code, rec.Body)
	}
	s.s3.fail500 = true
	s.s3.objects["inbound/mail1"] = []byte(sesRawMail)
	msg = sesReceiptMessage("inbound@example.com", "mail-bucket", "inbound/mail1")
	rec = s.post(t, r, *src.Token, s.notification(t, msg))
	if rec.Code < 500 || rec.Code > 599 {
		t.Fatalf("S3 500: %d, want 5xx so SNS retries (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 0 {
		t.Fatalf("stored %d messages after S3 failures, want 0", n)
	}
}

func TestSESInboundSetupNotificationIgnored(t *testing.T) {
	s := newSESInboundSetup(t)
	key := projectAndKey(t, s.d)
	r := New(s.d)
	src := s.createSES(t, r, key)
	msg := `{"notificationType":"Received","mail":{"messageId":"AMAZON_SES_SETUP_NOTIFICATION"},"receipt":{"recipients":["inbound@example.com"],"action":{"type":"S3","bucketName":"mail-bucket","objectKey":"inbound/nope"}}}`
	rec := s.post(t, r, *src.Token, s.notification(t, msg))
	if rec.Code != http.StatusOK {
		t.Fatalf("setup notification: %d %s", rec.Code, rec.Body)
	}
	if n, _, _ := s.s3.seen(); n != 0 {
		t.Fatalf("setup notification fetched S3 %d times, want 0", n)
	}
	if n := inboundCount(t, r, key); n != 0 {
		t.Fatalf("stored %d messages from setup notification, want 0", n)
	}
}

func TestSESInboundSourceCredentialsAndToken(t *testing.T) {
	s := newSESInboundSetup(t)
	key := projectAndKey(t, s.d)
	r := New(s.d)

	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{"name": "bare", "type": "ses"}, nil); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_request" {
		t.Fatalf("ses without credentials: %d %s, want 400 invalid_request", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "half", "type": "ses", "credentials": map[string]any{"access_key_id": "AKIDEXAMPLE"},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("ses with only access key: %d %s, want 400", rec.Code, rec.Body)
	}

	src := s.createSES(t, r, key)
	var sealed []byte
	if err := s.d.DB.QueryRow(context.Background(), `SELECT credentials_encrypted FROM inbound_sources WHERE id = $1`, src.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if len(sealed) == 0 || strings.Contains(string(sealed), "test-secret") {
		t.Fatalf("AWS secret not sealed at rest: %q", sealed)
	}

	// A partial credential update merges: rotating the secret keeps the
	// access key id and region.
	rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{
		"credentials": map[string]any{"secret_access_key": "rotated-secret"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch ses credentials: %d %s", rec.Code, rec.Body)
	}
	if err := s.d.DB.QueryRow(context.Background(), `SELECT credentials_encrypted FROM inbound_sources WHERE id = $1`, src.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, err := secret.Open(s.d.SecretKey, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		t.Fatal(err)
	}
	if creds.AccessKeyID != "AKIDEXAMPLE" || creds.SecretAccessKey != "rotated-secret" || creds.Region != "eu-west-1" {
		t.Fatalf("merged ses credentials: %+v", creds)
	}

	// Rotation replaces the endpoint token at once.
	setup := `{"notificationType":"Received","mail":{"messageId":"AMAZON_SES_SETUP_NOTIFICATION"}}`
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources/"+src.ID+"/rotate-token", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate ses token: %d %s", rec.Code, rec.Body)
	}
	var rotated struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil || !strings.HasPrefix(rotated.Token, "ins_") || rotated.Token == *src.Token {
		t.Fatalf("rotated token response: %s", rec.Body)
	}
	if rec := s.post(t, r, *src.Token, s.notification(t, setup)); rec.Code != http.StatusNotFound {
		t.Fatalf("old token after rotation: %d, want 404", rec.Code)
	}
	if rec := s.post(t, r, rotated.Token, s.notification(t, setup)); rec.Code != http.StatusOK {
		t.Fatalf("new token after rotation: %d %s", rec.Code, rec.Body)
	}

	// Disabling the source answers its token exactly like an unknown one.
	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{"enabled": false}, nil); rec.Code != http.StatusOK {
		t.Fatalf("disable ses source: %d %s", rec.Code, rec.Body)
	}
	if rec := s.post(t, r, rotated.Token, s.notification(t, setup)); rec.Code != http.StatusNotFound {
		t.Fatalf("disabled ses source: %d, want 404", rec.Code)
	}
}

func seedSESTopicARN(t *testing.T, d Deps, sourceID, topicARN string) {
	t.Helper()
	plain, err := json.Marshal(map[string]any{
		"access_key_id": "AKIDEXAMPLE", "secret_access_key": "test-secret",
		"region": "eu-west-1", "topic_arn": topicARN,
	})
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

func TestSESInboundTopicARNPin(t *testing.T) {
	s := newSESInboundSetup(t)
	s.s3.objects["inbound/mail1"] = []byte(sesRawMail)
	key := projectAndKey(t, s.d)
	r := New(s.d)
	src := s.createSES(t, r, key)
	msg := sesReceiptMessage("inbound@example.com", "mail-bucket", "inbound/mail1")

	// Pinned to a different topic: the (validly signed) notification from
	// testTopicARN is rejected 403 with no S3 read and nothing stored.
	seedSESTopicARN(t, s.d, src.ID, "arn:aws:sns:us-east-1:123456789012:other-topic")
	if rec := s.post(t, r, *src.Token, s.notification(t, msg)); rec.Code != http.StatusForbidden {
		t.Fatalf("mismatched topic notification: %d, want 403 (%s)", rec.Code, rec.Body)
	}
	if n, _, _ := s.s3.seen(); n != 0 {
		t.Fatalf("s3 fetched %d times after topic mismatch, want 0", n)
	}
	if n := inboundCount(t, r, key); n != 0 {
		t.Fatalf("stored %d messages after topic mismatch, want 0", n)
	}

	// A subscription confirmation from the wrong topic is likewise
	// rejected without confirming the SubscribeURL.
	env := s.signer.signSNS(t, map[string]string{
		"Type": "SubscriptionConfirmation", "MessageId": "sns-sub-2",
		"TopicArn": testTopicARN, "Message": "You have chosen to subscribe to the topic.",
		"Timestamp":    "2026-12-09T10:00:00.000Z",
		"SubscribeURL": "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription&Token=abc123",
		"Token":        "abc123",
	})
	if rec := s.post(t, r, *src.Token, env); rec.Code != http.StatusForbidden {
		t.Fatalf("mismatched topic subscription: %d, want 403 (%s)", rec.Code, rec.Body)
	}
	if len(s.confirmed) != 0 {
		t.Fatalf("subscribe URLs confirmed after topic mismatch: %v, want none", s.confirmed)
	}

	// An unreadable credential blob must never silently turn off topic pinning.
	if _, err := s.d.DB.Exec(context.Background(), `UPDATE inbound_sources SET credentials_encrypted='invalid' WHERE id=$1`, src.ID); err != nil {
		t.Fatal(err)
	}
	if rec := s.post(t, r, *src.Token, env); rec.Code != http.StatusServiceUnavailable || len(s.confirmed) != 0 {
		t.Fatalf("unreadable pin: status=%d confirmations=%d", rec.Code, len(s.confirmed))
	}

	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{"credentials": map[string]string{"region": "eu-west-1"}}, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("merge with unreadable credentials: %d", rec.Code)
	}

	// Pinned to the signing topic: the same notification stores.
	seedSESTopicARN(t, s.d, src.ID, testTopicARN)
	rec := s.post(t, r, *src.Token, s.notification(t, msg))
	if rec.Code != http.StatusOK {
		t.Fatalf("pinned-topic notification: %d, want 200 (%s)", rec.Code, rec.Body)
	}
	if n := inboundCount(t, r, key); n != 1 {
		t.Fatalf("stored %d messages after pinned-topic post, want 1", n)
	}
}
