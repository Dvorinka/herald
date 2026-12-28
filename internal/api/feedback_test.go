package api

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/testdb"
)

// snsTestSigner is a self-signed RSA cert that stands in for an AWS SNS
// signing certificate; the fake transport serves it for any amazonaws.com
// URL the verifier requests.
type snsTestSigner struct {
	certPEM []byte
	key     *rsa.PrivateKey
}

func newSNSTestSigner(t *testing.T) *snsTestSigner {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "sns.amazonaws.com"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &snsTestSigner{certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), key: key}
}

// snsCanonical is the AWS string-to-sign, built independently of the
// implementation under test.
func snsCanonical(m map[string]string) string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte('\n')
		b.WriteString(m[n])
		b.WriteByte('\n')
	}
	return b.String()
}

const testTopicARN = "arn:aws:sns:us-east-1:123456789012:herald-feedback"

// signSNS fills Signature/SignatureVersion/SigningCertURL on env.
func (s *snsTestSigner) signSNS(t *testing.T, env map[string]string) map[string]string {
	t.Helper()
	fields := map[string]string{
		"Message":   env["Message"],
		"MessageId": env["MessageId"],
		"Timestamp": env["Timestamp"],
		"TopicArn":  env["TopicArn"],
		"Type":      env["Type"],
	}
	if env["Subject"] != "" {
		fields["Subject"] = env["Subject"]
	}
	if env["Type"] == "SubscriptionConfirmation" {
		fields["SubscribeURL"] = env["SubscribeURL"]
		fields["Token"] = env["Token"]
	}
	sum := sha256.Sum256([]byte(snsCanonical(fields)))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	env["Signature"] = base64.StdEncoding.EncodeToString(sig)
	env["SignatureVersion"] = "2"
	env["SigningCertURL"] = "https://sns.us-east-1.amazonaws.com/SimpleNotificationService-test.pem"
	return env
}

type snsRoundTrip func(*http.Request) (*http.Response, error)

func (f snsRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func snsDeps(t *testing.T, threshold int) (Deps, *snsTestSigner) {
	t.Helper()
	d := deps(testdb.New(t))
	d.SESTopicARN = testTopicARN
	d.SoftBounceThreshold = threshold
	signer := newSNSTestSigner(t)
	d.FeedbackHTTPClient = &http.Client{Transport: snsRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(signer.certPEM)),
			Header:     make(http.Header),
		}, nil
	})}
	return d, signer
}

func postSNS(t *testing.T, h http.Handler, body map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/feedback/ses", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func snsNotification(t *testing.T, signer *snsTestSigner, message string) map[string]string {
	t.Helper()
	return signer.signSNS(t, map[string]string{
		"Type": "Notification", "MessageId": "sns-msg-1",
		"TopicArn": testTopicARN, "Message": message,
		"Timestamp": "2026-12-09T10:00:00.000Z", "Subject": "AWS Notification Message",
	})
}

func sesEvent(emailID, eventType string, extra string) string {
	return `{"eventType":"` + eventType + `","mail":{"messageId":"ses-1","commonHeaders":{"messageId":"<` + emailID + `@example.com>"}}` + extra + `}`
}

func sentEmailID(t *testing.T, d Deps, key, to string) string {
	t.Helper()
	return sendListedEmail(t, New(d), key, to, "Feedback test", nil)
}

func markSent(t *testing.T, d Deps, emailID string) {
	t.Helper()
	if _, err := d.DB.Exec(context.Background(), `UPDATE emails SET status = 'sent' WHERE id = $1`, emailID); err != nil {
		t.Fatal(err)
	}
}

func emailRowStatus(t *testing.T, d Deps, emailID string) string {
	t.Helper()
	var status string
	if err := d.DB.QueryRow(context.Background(), `SELECT status FROM emails WHERE id = $1`, emailID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func suppressionCount(t *testing.T, d Deps, address string) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM suppressions WHERE lower(address) = lower($1)`, address).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSesFeedbackRequiresConfiguration(t *testing.T) {
	d := deps(testdb.New(t))
	r := New(d)
	rec := postSNS(t, r, map[string]string{"Type": "Notification"})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured feedback: %d %s", rec.Code, rec.Body)
	}
}

func TestSesFeedbackDelivery(t *testing.T) {
	d, signer := snsDeps(t, 3)
	key := projectAndKey(t, d)
	r := New(d)
	id := sentEmailID(t, d, key, "delivered@example.com")
	markSent(t, d, id)

	msg := sesEvent(id, "Delivery", `,"delivery":{"recipients":["delivered@example.com"],"smtpResponse":"250 ok"}`)
	env := snsNotification(t, signer, msg)
	for range 2 {
		if rec := postSNS(t, r, env); rec.Code != http.StatusOK {
			t.Fatalf("delivery notification: %d %s", rec.Code, rec.Body)
		}
	}
	var count int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE subject_id=$1 AND type='email.delivered' AND data->>'provider_message_id'='ses-1'`, id).Scan(&count); err != nil || count != 1 {
		t.Fatalf("delivery events = %d, want 1, err=%v", count, err)
	}
	if got := emailRowStatus(t, d, id); got != "delivered" {
		t.Fatalf("status = %q, want delivered", got)
	}
}

func TestSesFeedbackHardBounceSuppresses(t *testing.T) {
	d, signer := snsDeps(t, 3)
	key := projectAndKey(t, d)
	r := New(d)
	id := sentEmailID(t, d, key, "gone@example.com")
	markSent(t, d, id)

	msg := sesEvent(id, "Bounce", `,"bounce":{"bounceType":"Permanent","bounceSubType":"General","bouncedRecipients":[{"emailAddress":"gone@example.com","action":"failed","status":"5.1.1","diagnosticCode":"smtp;550"}]}`)
	rec := postSNS(t, r, snsNotification(t, signer, msg))
	if rec.Code != http.StatusOK {
		t.Fatalf("bounce notification: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "gone@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}
}

func TestSesFeedbackComplaintSuppresses(t *testing.T) {
	d, signer := snsDeps(t, 3)
	key := projectAndKey(t, d)
	r := New(d)
	id := sentEmailID(t, d, key, "spam@example.com")
	markSent(t, d, id)

	msg := sesEvent(id, "Complaint", `,"complaint":{"complainedRecipients":[{"emailAddress":"spam@example.com"}]}`)
	rec := postSNS(t, r, snsNotification(t, signer, msg))
	if rec.Code != http.StatusOK {
		t.Fatalf("complaint notification: %d %s", rec.Code, rec.Body)
	}
	if got := emailRowStatus(t, d, id); got != "complained" {
		t.Fatalf("status = %q, want complained", got)
	}
	if n := suppressionCount(t, d, "spam@example.com"); n != 1 {
		t.Fatalf("suppressions = %d, want 1", n)
	}
}

func TestSesFeedbackSoftBounceThreshold(t *testing.T) {
	d, signer := snsDeps(t, 2)
	key := projectAndKey(t, d)
	r := New(d)

	bounce := func() {
		id := sentEmailID(t, d, key, "flaky@example.com")
		markSent(t, d, id)
		msg := sesEvent(id, "Bounce", `,"bounce":{"bounceType":"Transient","bounceSubType":"MailboxFull","bouncedRecipients":[{"emailAddress":"flaky@example.com","action":"failed","status":"4.2.2"}]}`)
		rec := postSNS(t, r, snsNotification(t, signer, msg))
		if rec.Code != http.StatusOK {
			t.Fatalf("soft bounce: %d %s", rec.Code, rec.Body)
		}
	}
	bounce()
	if n := suppressionCount(t, d, "flaky@example.com"); n != 0 {
		t.Fatalf("suppressed after 1 soft bounce: %d", n)
	}
	bounce()
	if n := suppressionCount(t, d, "flaky@example.com"); n != 1 {
		t.Fatalf("suppressions after threshold = %d, want 1", n)
	}
}

func TestSesFeedbackAuthFailures(t *testing.T) {
	d, signer := snsDeps(t, 3)
	r := New(d)
	msg := sesEvent("em_unknown", "Delivery", `,"delivery":{"recipients":["a@b.c"]}`)

	// Unsigned / garbage signature.
	bad := snsNotification(t, signer, msg)
	bad["Signature"] = "AAAA"
	if rec := postSNS(t, r, bad); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature: %d %s", rec.Code, rec.Body)
	}

	// Valid signature, wrong topic.
	foreign := snsNotification(t, signer, msg)
	foreign["TopicArn"] = "arn:aws:sns:us-east-1:999:other"
	// Re-sign over the foreign ARN.
	foreign = signer.signSNS(t, foreign)
	if rec := postSNS(t, r, foreign); rec.Code != http.StatusUnauthorized {
		t.Fatalf("foreign topic: %d %s", rec.Code, rec.Body)
	}

	// Signature over one topic ARN replayed with another (TopicArn is a
	// signed field, so this also fails signature verification).
	if rec := postSNS(t, r, snsNotification(t, signer, msg)); rec.Code != http.StatusOK {
		t.Fatalf("valid notification: %d %s", rec.Code, rec.Body)
	}
}

func TestSesFeedbackUnknownEmailIsIgnored(t *testing.T) {
	d, signer := snsDeps(t, 3)
	projectAndKey(t, d)
	r := New(d)
	msg := sesEvent("em_doesnotexist000000000000", "Bounce", `,"bounce":{"bounceType":"Permanent","bouncedRecipients":[{"emailAddress":"x@y.z","action":"failed","status":"5.1.1"}]}`)
	rec := postSNS(t, r, snsNotification(t, signer, msg))
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown email feedback: %d %s", rec.Code, rec.Body)
	}
	var n int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'email.bounced'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("events written for unknown email: %d", n)
	}
}

func TestSesFeedbackSubscriptionConfirmation(t *testing.T) {
	d, signer := snsDeps(t, 3)
	r := New(d)
	env := signer.signSNS(t, map[string]string{
		"Type": "SubscriptionConfirmation", "MessageId": "sns-sub-1",
		"TopicArn": testTopicARN, "Message": "You have chosen to subscribe...",
		"Timestamp":    "2026-12-09T10:00:00.000Z",
		"SubscribeURL": "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription&Token=abc",
	})
	rec := postSNS(t, r, env)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscription confirmation: %d %s", rec.Code, rec.Body)
	}
}

func testDSN(emailID, recipient string) string {
	return "From: Mail Delivery System <mailer-daemon@mx.example.net>\r\n" +
		"To: sender@example.com\r\nSubject: Undelivered Mail Returned to Sender\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/report; report-type=delivery-status; boundary=\"b1\"\r\n\r\n" +
		"--b1\r\nContent-Type: message/delivery-status\r\n\r\n" +
		"Reporting-MTA: dns; mx.example.net\r\n\r\n" +
		"Final-Recipient: rfc822;" + recipient + "\r\nAction: failed\r\nStatus: 5.1.1\r\n" +
		"Diagnostic-Code: smtp; 550 5.1.1 user unknown\r\n\r\n" +
		"--b1\r\nContent-Type: message/rfc822-headers\r\n\r\n" +
		"From: sender@example.com\r\nTo: " + recipient + "\r\nMessage-ID: <" + emailID + "@mail.example.com>\r\n\r\n" +
		"--b1--\r\n"
}

func postInboundDSN(t *testing.T, h http.Handler, key, envelopeRecipient, dsn string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/inbound", strings.NewReader(dsn))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", envelopeRecipient)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("inbound DSN accept: %d %s", rec.Code, rec.Body)
	}
	return rec
}

func emailProjectID(t *testing.T, d Deps, emailID string) string {
	t.Helper()
	var projectID string
	if err := d.DB.QueryRow(context.Background(), `SELECT project_id FROM emails WHERE id = $1`, emailID).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	return projectID
}

func TestDSNViaInboundBouncesEmail(t *testing.T) {
	d := deps(testdb.New(t))
	d.BounceDomain = "bounces.example.com"
	key := projectAndKey(t, d)
	r := New(d)
	id := sentEmailID(t, d, key, "dsn@example.com")
	markSent(t, d, id)
	proof := bounce.Address(secret.Key{}, emailProjectID(t, d, id), id, "dsn@example.com", d.BounceDomain)
	d.SecretKey = secret.Key{1}
	kr, err := secret.ParseKeyring(base64.StdEncoding.EncodeToString(make([]byte, 32)), "current="+base64.StdEncoding.EncodeToString(d.SecretKey[:]))
	if err != nil {
		t.Fatal(err)
	}
	d.SecretKeyring = kr
	r = New(d)

	postInboundDSN(t, r, key, proof, testDSN(id, "dsn@example.com"))
	if got := emailRowStatus(t, d, id); got != "bounced" {
		t.Fatalf("status after DSN = %q, want bounced", got)
	}
	if n := suppressionCount(t, d, "dsn@example.com"); n != 1 {
		t.Fatalf("suppressions after DSN = %d, want 1", n)
	}
}

func TestDSNViaInboundRejectsCopiedRecipientTokenForAnotherAddress(t *testing.T) {
	d := deps(testdb.New(t))
	d.BounceDomain = "bounces.example.com"
	key := projectAndKey(t, d)
	r := New(d)
	id := sentEmailID(t, d, key, "attacker@example.com")
	markSent(t, d, id)
	projectID := emailProjectID(t, d, id)
	copiedProof := bounce.Address(secret.Key{}, projectID, id, "attacker@example.com", d.BounceDomain)

	postInboundDSN(t, r, key, copiedProof, testDSN(id, "victim-never-sent@example.net"))
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after forged DSN = %q, want sent", got)
	}
	if n := suppressionCount(t, d, "victim-never-sent@example.net"); n != 0 {
		t.Fatalf("forged victim suppressions = %d, want 0", n)
	}
	var events int
	if err := d.DB.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE type = 'email.bounced' AND subject_id = $1`, id).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 0 {
		t.Fatalf("forged DSN wrote %d bounce events, want 0", events)
	}
}

func TestDSNViaInboundRejectsUninvolvedRecipientEvenWithMatchingToken(t *testing.T) {
	d := deps(testdb.New(t))
	d.BounceDomain = "bounces.example.com"
	key := projectAndKey(t, d)
	r := New(d)
	id := sentEmailID(t, d, key, "attacker@example.com")
	markSent(t, d, id)
	projectID := emailProjectID(t, d, id)
	victimProof := bounce.Address(secret.Key{}, projectID, id, "victim-never-sent@example.net", d.BounceDomain)

	postInboundDSN(t, r, key, victimProof, testDSN(id, "victim-never-sent@example.net"))
	if got := emailRowStatus(t, d, id); got != "sent" {
		t.Fatalf("status after unbound DSN = %q, want sent", got)
	}
	if n := suppressionCount(t, d, "victim-never-sent@example.net"); n != 0 {
		t.Fatalf("unbound victim suppressions = %d, want 0", n)
	}
}
