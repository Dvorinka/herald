package feedback

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"testing"
)

func sendgridPayload(event, extra string) []byte {
	extraPart := ""
	if extra != "" {
		extraPart = "," + extra
	}
	return []byte(fmt.Sprintf(`[{"event":%q,"email":"Reader@Example.com","timestamp":1700000000,"sg_event_id":"evt-1","sg_message_id":"sg-msg-1","custom_args":{"herald_email_id":"em_abc"}%s}]`, event, extraPart))
}

func TestParseSendGridEventsMapping(t *testing.T) {
	cases := []struct {
		name    string
		payload []byte
		kind    string
		class   Class
		ok      bool
	}{
		{"delivered", sendgridPayload("delivered", ``), "delivered", "", true},
		{"deferred", sendgridPayload("deferred", `"reason":"450 try later"`), "delayed", "", true},
		{"bounce hard", sendgridPayload("bounce", `"status":"5.1.1","reason":"550 5.1.1 user unknown"`), "bounced", ClassHard, true},
		{"bounce block", sendgridPayload("bounce", `"status":"5.7.1","reason":"blocked by policy"`), "bounced", ClassBlock, true},
		{"bounce soft", sendgridPayload("bounce", `"status":"4.2.2","reason":"421 mailbox full, try later"`), "bounced", ClassSoft, true},
		{"blocked", sendgridPayload("blocked", `"status":"5.7.0","reason":"content blocked"`), "bounced", ClassBlock, true},
		{"dropped bounce reason", sendgridPayload("dropped", `"reason":"BouncedAddress"`), "bounced", ClassUnknown, true},
		{"dropped spam reason", sendgridPayload("dropped", `"reason":"SpamReportingAddress"`), "complained", "", true},
		{"spamreport", sendgridPayload("spamreport", ``), "complained", "", true},
		{"open", sendgridPayload("open", `"useragent":"Agent","ip":"1.2.3.4"`), "opened", "", true},
		{"click", sendgridPayload("click", `"url":"https://example.com/x"`), "clicked", "", true},
		{"processed ignored", sendgridPayload("processed", ``), "", "", false},
		{"unsubscribe ignored", sendgridPayload("unsubscribe", ``), "", "", false},
		{"group_unsubscribe ignored", sendgridPayload("group_unsubscribe", ``), "", "", false},
		{"dropped unsubscribe ignored", sendgridPayload("dropped", `"reason":"UnsubscribedAddress"`), "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events, ok, err := ParseSendGridEvents(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			if ok != tc.ok {
				t.Fatalf("ok=%v want %v (events=%v)", ok, tc.ok, events)
			}
			if !ok {
				return
			}
			if len(events) != 1 {
				t.Fatalf("events=%d want 1", len(events))
			}
			ev := events[0]
			if ev.Kind != tc.kind || ev.Class != tc.class {
				t.Fatalf("kind=%q class=%q want %q/%q", ev.Kind, ev.Class, tc.kind, tc.class)
			}
			if ev.Provider != "sendgrid" || ev.EmailID != "em_abc" || ev.Recipient != "reader@example.com" {
				t.Fatalf("correlation provider=%q email=%q recipient=%q", ev.Provider, ev.EmailID, ev.Recipient)
			}
			if ev.ProviderMessageID != "sg-msg-1" {
				t.Fatalf("provider message id=%q want sg-msg-1", ev.ProviderMessageID)
			}
			if got, _ := ev.Data["provider_message_id"].(string); got != "evt-1" {
				t.Fatalf("dedupe id=%q want evt-1 (sg_event_id)", got)
			}
		})
	}
}

func TestParseSendGridEventsBatchAndFallbacks(t *testing.T) {
	// A batch applies the mapped objects and skips the rest.
	raw := []byte(`[
		{"event":"processed","email":"a@example.com","timestamp":1,"sg_event_id":"e0","sg_message_id":"sg-1"},
		{"event":"delivered","email":"a@example.com","timestamp":2,"sg_event_id":"e1","sg_message_id":"sg-1.filter.abc","custom_args":{"herald_email_id":"em_x"}},
		{"event":"bounce","email":"a@example.com","timestamp":3,"sg_message_id":"sg-1","status":"5.1.1","reason":"no such user"}
	]`)
	events, ok, err := ParseSendGridEvents(raw)
	if err != nil || !ok || len(events) != 2 {
		t.Fatalf("ok=%v err=%v events=%d", ok, err, len(events))
	}
	// Without sg_event_id the composite fallback is the dedupe key and
	// stays unique per event.
	dedupe, _ := events[1].Data["provider_message_id"].(string)
	if dedupe == "" || dedupe == "e1" {
		t.Fatalf("fallback dedupe id=%q", dedupe)
	}
	if events[1].EmailID != "" || events[1].ProviderMessageID != "sg-1" {
		t.Fatalf("bounce correlation id=%q msg=%q", events[1].EmailID, events[1].ProviderMessageID)
	}

	// Click URL lands in the same data fields Postmark/Mailgun use.
	raw = []byte(`[{"event":"click","email":"a@example.com","timestamp":1,"sg_event_id":"e2","sg_message_id":"sg-2","url":"https://example.com/y"}]`)
	events, _, _ = ParseSendGridEvents(raw)
	if events[0].Data["url"] != "https://example.com/y" || events[0].Data["original_link"] != "https://example.com/y" {
		t.Fatalf("click data=%v", events[0].Data)
	}
}

func TestParseSendGridEventsGarbage(t *testing.T) {
	if _, _, err := ParseSendGridEvents([]byte("{nope")); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("garbage err=%v want ErrInvalidEvent", err)
	}
	if _, _, err := ParseSendGridEvents([]byte(`{"event":"delivered"}`)); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("object-not-array err=%v want ErrInvalidEvent", err)
	}
}

// signSendGridForTest mirrors SendGrid: ECDSA P-256 SHA-256 over
// timestamp+body, ASN.1 DER signature, base64-encoded. It returns the
// signature, the base64 DER public key, and a PEM public key.
func signSendGridForTest(t *testing.T, timestamp string, body []byte) (sig string, pubB64 string, pubPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(timestamp + string(body)))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	type ecdsaSig struct{ R, S *big.Int }
	sigDer, err := asn1.Marshal(ecdsaSig{r, s})
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(sigDer),
		base64.StdEncoding.EncodeToString(pubDER),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
}

func TestVerifySendGridSignature(t *testing.T) {
	body := []byte(`[{"event":"delivered","email":"a@example.com"}]`)
	ts := "1700000000"
	sig, pubB64, pubPEM := signSendGridForTest(t, ts, body)

	if err := VerifySendGridSignature(body, ts, sig, pubB64); err != nil {
		t.Fatalf("valid signature (base64 DER key) rejected: %v", err)
	}
	if err := VerifySendGridSignature(body, ts, sig, pubPEM); err != nil {
		t.Fatalf("valid signature (PEM key) rejected: %v", err)
	}
	// Tampered body and wrong key are rejected.
	if err := VerifySendGridSignature([]byte(`[{"event":"bounce"}]`), ts, sig, pubB64); !errors.Is(err, ErrSendGridAuth) {
		t.Fatalf("tampered body err=%v want ErrSendGridAuth", err)
	}
	_, otherPub, _ := signSendGridForTest(t, ts, body)
	if err := VerifySendGridSignature(body, ts, sig, otherPub); !errors.Is(err, ErrSendGridAuth) {
		t.Fatalf("wrong key err=%v want ErrSendGridAuth", err)
	}
	// Missing headers, non-base64 signature, and a non-P-256 key fail.
	if err := VerifySendGridSignature(body, "", sig, pubB64); !errors.Is(err, ErrSendGridAuth) {
		t.Fatalf("missing timestamp err=%v", err)
	}
	if err := VerifySendGridSignature(body, ts, "!!!not-base64!!!", pubB64); !errors.Is(err, ErrSendGridAuth) {
		t.Fatalf("bad base64 err=%v", err)
	}
	badKey, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	badDER, _ := x509.MarshalPKIXPublicKey(&badKey.PublicKey)
	if err := VerifySendGridSignature(body, ts, sig, base64.StdEncoding.EncodeToString(badDER)); !errors.Is(err, ErrSendGridAuth) {
		t.Fatalf("P-384 key err=%v want ErrSendGridAuth", err)
	}
	if err := VerifySendGridSignature(body, ts, sig, "not-a-key"); !errors.Is(err, ErrSendGridAuth) {
		t.Fatalf("garbage key err=%v want ErrSendGridAuth", err)
	}
	// A raw r||s signature also verifies.
	key2, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(ts + string(body)))
	r, s, err := ecdsa.Sign(rand.Reader, key2, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	raw := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	pubDER2, _ := x509.MarshalPKIXPublicKey(&key2.PublicKey)
	if err := VerifySendGridSignature(body, ts, base64.StdEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(pubDER2)); err != nil {
		t.Fatalf("raw r||s signature rejected: %v", err)
	}
}

func TestSendGridEventJSONShapeSanity(t *testing.T) {
	// The batch fixtures used across the sendgrid tests stay valid
	// JSON arrays of objects (guards against fixture typos above).
	var batch []map[string]any
	if err := json.Unmarshal(sendgridPayload("delivered", ``), &batch); err != nil {
		t.Fatal(err)
	}
}
