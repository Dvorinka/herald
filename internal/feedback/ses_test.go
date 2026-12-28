package feedback

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

// testSigner is a self-signed RSA cert plus the key that signs SNS
// envelopes, so tests exercise the real verify path through a fake transport.
type testSigner struct {
	certPEM []byte
	key     *rsa.PrivateKey
}

func newTestSigner(t *testing.T) *testSigner {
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
	return &testSigner{certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), key: key}
}

// canonicalStringToSign builds the SNS string-to-sign independently of the
// implementation, following the documented AWS field order, so a wrong
// field selection in snsStringToSign fails the test.
func canonicalStringToSign(env SNSEnvelope) string {
	values := map[string]string{
		"Message":   env.Message,
		"MessageId": env.MessageID,
		"Timestamp": env.Timestamp,
		"TopicArn":  env.TopicARN,
		"Type":      env.Type,
	}
	// AWS signs fields sorted by name; Subject only when present, and
	// SubscribeURL/Token on a SubscriptionConfirmation.
	names := []string{"Message", "MessageId", "Timestamp", "TopicArn", "Type"}
	if env.Subject != "" {
		values["Subject"] = env.Subject
		names = append(names, "Subject")
	}
	if env.Type == "SubscriptionConfirmation" {
		values["SubscribeURL"] = env.SubscribeURL
		values["Token"] = env.Token
		names = append(names, "SubscribeURL", "Token")
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte('\n')
		b.WriteString(values[n])
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *testSigner) sign(t *testing.T, env *SNSEnvelope) {
	t.Helper()
	sum := sha256.Sum256([]byte(canonicalStringToSign(*env)))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	env.Signature = base64.StdEncoding.EncodeToString(sig)
	env.SignatureVersion = "2"
	env.SigningCertURL = "https://sns.us-east-1.amazonaws.com/SimpleNotificationService-test.pem"
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testHTTPClient(certPEM []byte) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(string(certPEM))),
			Header:     make(http.Header),
		}, nil
	})}
}

func sampleEnvelope() SNSEnvelope {
	return SNSEnvelope{
		Type:         "Notification",
		MessageID:    "msg-1",
		TopicARN:     "arn:aws:sns:us-east-1:123456789012:herald-events",
		Message:      `{"eventType":"Delivery"}`,
		Timestamp:    "2025-01-01T00:00:00.000Z",
		Subject:      "AWS Notification Message",
		SubscribeURL: "",
	}
}

func TestVerifySNSSignatureAcceptsValid(t *testing.T) {
	s := newTestSigner(t)
	env := sampleEnvelope()
	s.sign(t, &env)
	if err := verifySNSSignature(context.Background(), testHTTPClient(s.certPEM), env); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
}

func TestVerifySNSSignatureRejectsTampering(t *testing.T) {
	s := newTestSigner(t)
	env := sampleEnvelope()
	s.sign(t, &env)
	env.Message = `{"eventType":"Bounce"}` // tamper after signing
	if err := verifySNSSignature(context.Background(), testHTTPClient(s.certPEM), env); err == nil {
		t.Fatal("tampered message accepted")
	}
}

// TestVerifySNSSignatureDoesNotFollowRedirects: a 3xx from the cert
// URL must be treated as a failed fetch, never followed to another host.
func TestVerifySNSSignatureDoesNotFollowRedirects(t *testing.T) {
	s := newTestSigner(t)
	env := sampleEnvelope()
	s.sign(t, &env)
	var hits []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hits = append(hits, r.URL.String())
		hdr := make(http.Header)
		hdr.Set("Location", "https://evil.example.com/cert.pem")
		return &http.Response{
			StatusCode: http.StatusFound,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     hdr,
			Request:    r,
		}, nil
	})}
	if err := verifySNSSignature(context.Background(), client, env); err == nil {
		t.Fatal("redirecting cert fetch accepted")
	}
	for _, h := range hits {
		if strings.Contains(h, "evil.example.com") {
			t.Fatalf("redirect was followed to %s", h)
		}
	}
	if client.CheckRedirect != nil {
		t.Fatal("caller's client was mutated by noRedirectClient")
	}
}

func TestVerifySNSSignatureRejectsWrongKey(t *testing.T) {
	s := newTestSigner(t)
	other := newTestSigner(t)
	env := sampleEnvelope()
	other.sign(t, &env) // signed by a different key
	if err := verifySNSSignature(context.Background(), testHTTPClient(s.certPEM), env); err == nil {
		t.Fatal("signature from wrong key accepted")
	}
}

func TestVerifySNSSignatureRejectsNonAWSHost(t *testing.T) {
	s := newTestSigner(t)
	env := sampleEnvelope()
	s.sign(t, &env)
	env.SigningCertURL = "https://evil.example.com/cert.pem"
	if err := verifySNSSignature(context.Background(), testHTTPClient(s.certPEM), env); err == nil {
		t.Fatal("non-AWS cert URL accepted")
	}
	env.SigningCertURL = "http://sns.us-east-1.amazonaws.com/cert.pem" // not https
	if err := verifySNSSignature(context.Background(), testHTTPClient(s.certPEM), env); err == nil {
		t.Fatal("plain-http cert URL accepted")
	}
	env.SigningCertURL = "https://tenant-bucket.s3.us-east-1.amazonaws.com/cert.pem"
	if err := verifySNSSignature(context.Background(), testHTTPClient(s.certPEM), env); err == nil {
		t.Fatal("tenant-controlled AWS cert URL accepted")
	}
	env.SigningCertURL = "https://sns.us-east-1.amazonaws.com/cert.txt"
	if err := verifySNSSignature(context.Background(), testHTTPClient(s.certPEM), env); err == nil {
		t.Fatal("non-PEM SNS cert URL accepted")
	}
}

func TestVerifySNSSignatureRejectsUnsupportedVersion(t *testing.T) {
	s := newTestSigner(t)
	env := sampleEnvelope()
	s.sign(t, &env)
	env.SignatureVersion = "9"
	if err := verifySNSSignature(context.Background(), testHTTPClient(s.certPEM), env); err == nil {
		t.Fatal("unsupported signature version accepted")
	}
}

func TestSNSHost(t *testing.T) {
	cases := map[string]bool{
		"https://sns.us-east-1.amazonaws.com/x.pem":       true,
		"https://sns.cn-north-1.amazonaws.com.cn/x.pem":   true,
		"https://amazonaws.com/x.pem":                     false,
		"https://sns.amazonaws.com/x.pem":                 false,
		"https://tenant-bucket.s3.amazonaws.com/x.pem":    false,
		"https://sns.us-east-1.amazonaws.com.evil/x.pem":  false,
		"https://sns.amazonaws.com.evil.com/x.pem":        false,
		"https://evilamazonaws.com/x.pem":                 false,
		"http://sns.us-east-1.amazonaws.com/x.pem":        false,
		"https://sns.us_east_1.amazonaws.com/x.pem":       false,
		"https://sns.us-east-1.extra.amazonaws.com/x.pem": false,
		"not a url": false,
	}
	for in, want := range cases {
		if got := snsHost(in); got != want {
			t.Errorf("snsHost(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestSigningCertURLMustBeSNSPEM(t *testing.T) {
	cases := map[string]bool{
		"https://sns.us-east-1.amazonaws.com/SimpleNotificationService-test.pem": true,
		"https://sns.us-east-1.amazonaws.com/cert.txt":                           false,
		"https://tenant-bucket.s3.us-east-1.amazonaws.com/cert.pem":              false,
	}
	for in, want := range cases {
		if got := signingCertURL(in); got != want {
			t.Errorf("signingCertURL(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestEmailIDFromMessageID(t *testing.T) {
	cases := map[string]string{
		"<em_abc123@herald.example.com>": "em_abc123",
		"em_abc123":                      "em_abc123",
		"<em_abc123@h>":                  "em_abc123",
		"":                               "",
	}
	for in, want := range cases {
		if got := emailIDFromMessageID(in); got != want {
			t.Errorf("emailIDFromMessageID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseSESEventDelivery(t *testing.T) {
	msg := `{"eventType":"Delivery","mail":{"messageId":"0100019abc","commonHeaders":{"messageId":"<em_abc@h>"}},"delivery":{"recipients":["a@x.com","b@x.com"],"smtpResponse":"250 ok","processingTimeMillis":120,"timestamp":"2025-01-01T00:00:00Z"}}`
	evs, ok, err := parseSESEvent(msg)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if len(evs) != 2 || evs[0].Kind != "delivered" || evs[0].EmailID != "" || evs[0].MessageID != "<em_abc@h>" {
		t.Fatalf("unexpected events: %+v", evs)
	}
	if evs[1].Recipient != "b@x.com" {
		t.Errorf("recipient = %q", evs[1].Recipient)
	}
}

func TestParseSESEventCustomMessageIDUsesHeraldTagAndExactHeader(t *testing.T) {
	msg := `{"eventType":"Delivery","mail":{"messageId":"0100019abc","tags":{"herald-email-id":["em_tag123"]},"commonHeaders":{"messageId":"<inv-2026-0042-ab12cd@example.org>"}},"delivery":{"recipients":["a@x.com"],"smtpResponse":"250 ok","timestamp":"2025-01-01T00:00:00Z"}}`
	evs, ok, err := parseSESEvent(msg)
	if err != nil || !ok || len(evs) != 1 {
		t.Fatalf("ok=%v err=%v evs=%+v", ok, err, evs)
	}
	if evs[0].EmailID != "em_tag123" || evs[0].MessageID != "<inv-2026-0042-ab12cd@example.org>" {
		t.Fatalf("event correlation = %+v", evs[0])
	}
	// Without the SES message tag, the exact RFC Message-ID still rides the
	// event for store lookup.
	noTag := `{"eventType":"Delivery","mail":{"messageId":"0100019abc","commonHeaders":{"messageId":"<inv-2026-0042-ab12cd@example.org>"}},"delivery":{"recipients":["a@x.com"]}}`
	evs, ok, err = parseSESEvent(noTag)
	if err != nil || !ok || len(evs) != 1 || evs[0].MessageID != "<inv-2026-0042-ab12cd@example.org>" {
		t.Fatalf("no-tag correlation: ok=%v err=%v evs=%+v", ok, err, evs)
	}
}

func TestParseSESEventBounceClassification(t *testing.T) {
	msg := `{"eventType":"Bounce","mail":{"messageId":"m1","commonHeaders":{"messageId":"<em_xyz@h>"}},"bounce":{"bounceType":"Permanent","bounceSubType":"General","feedbackId":"f1","bouncedRecipients":[{"emailAddress":"bad@x.com","action":"failed","status":"5.1.1","diagnosticCode":"smtp;550"},{"emailAddress":"soft@x.com","action":"failed","status":"4.2.2"}]}}`
	evs, ok, err := parseSESEvent(msg)
	if err != nil || !ok || len(evs) != 2 {
		t.Fatalf("ok=%v err=%v evs=%+v", ok, err, evs)
	}
	if evs[0].Class != ClassHard || evs[0].Kind != "bounced" {
		t.Errorf("first event class=%q kind=%q", evs[0].Class, evs[0].Kind)
	}
	if evs[1].Class != ClassSoft {
		t.Errorf("second event class=%q", evs[1].Class)
	}
}

func TestParseSESEventComplaintAndUnknown(t *testing.T) {
	msg := `{"eventType":"Complaint","mail":{"messageId":"m2","commonHeaders":{"messageId":"<em_c@h>"}},"complaint":{"complainedRecipients":[{"emailAddress":"spam@x.com"}]}}`
	evs, ok, err := parseSESEvent(msg)
	if err != nil || !ok || len(evs) != 1 || evs[0].Kind != "complained" {
		t.Fatalf("complaint: ok=%v err=%v evs=%+v", ok, err, evs)
	}
	// Rendering / open / click etc. are not tracked.
	if _, ok, _ := parseSESEvent(`{"eventType":"Open","mail":{"messageId":"m"}}`); ok {
		t.Error("Open event reported as tracked")
	}
	if _, _, err := parseSESEvent(`{not json`); err == nil {
		t.Error("invalid JSON did not error")
	}
}
