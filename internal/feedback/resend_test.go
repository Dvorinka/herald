package feedback

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mustResendEvent(t *testing.T, raw string) Event {
	t.Helper()
	evs, ok, err := ParseResendEvent([]byte(raw), "msg_svix1")
	if err != nil || !ok || len(evs) != 1 {
		t.Fatalf("parse ok=%v err=%v evs=%v", ok, err, evs)
	}
	return evs[0]
}

func TestParseResendEventKinds(t *testing.T) {
	ev := mustResendEvent(t, `{"type":"email.delivered","created_at":"2026-01-01T00:00:00Z","data":{"email_id":"re_1","to":["To@Example.com"],"tags":[{"name":"herald_email_id","value":"em_abc"}]}}`)
	if ev.Kind != "delivered" || ev.Recipient != "to@example.com" || ev.ProviderMessageID != "re_1" || ev.Provider != "resend" || ev.EmailID != "em_abc" {
		t.Fatalf("delivered = %+v", ev)
	}
	// The svix-id is the dedupe key; Resend's email id rides beside it.
	if ev.Data["provider_message_id"] != "msg_svix1" || ev.Data["provider_event_id"] != "msg_svix1" || ev.Data["resend_email_id"] != "re_1" {
		t.Fatalf("dedupe data = %+v", ev.Data)
	}
	ev = mustResendEvent(t, `{"type":"email.bounced","data":{"email_id":"re_2","to":["a@b.co"],"bounce":{"type":"Permanent","message":"550 5.1.1 user unknown"}}}`)
	if ev.Kind != "bounced" || ev.Class != ClassHard {
		t.Fatalf("bounced = %+v class %q", ev, ev.Class)
	}
	ev = mustResendEvent(t, `{"type":"email.bounced","data":{"email_id":"re_2b","to":["a@b.co"],"bounce":{"message":"451 try again later"}}}`)
	if ev.Kind != "bounced" || ev.Class != ClassSoft {
		t.Fatalf("soft bounced = %+v class %q", ev, ev.Class)
	}
	ev = mustResendEvent(t, `{"type":"email.bounced","data":{"email_id":"re_2c","to":["a@b.co"]}}`)
	if ev.Kind != "bounced" || ev.Class != ClassHard {
		t.Fatalf("bare bounced = %+v class %q, want hard (terminal at Resend)", ev, ev.Class)
	}
	ev = mustResendEvent(t, `{"type":"email.complained","data":{"email_id":"re_3","to":["a@b.co"]}}`)
	if ev.Kind != "complained" {
		t.Fatalf("complained = %+v", ev)
	}
	ev = mustResendEvent(t, `{"type":"email.delivery_delayed","data":{"email_id":"re_4","to":["a@b.co"]}}`)
	if ev.Kind != "delayed" {
		t.Fatalf("delivery_delayed = %+v", ev)
	}
	ev = mustResendEvent(t, `{"type":"email.opened","data":{"email_id":"re_5","to":["a@b.co"],"open":{"ipAddress":"203.0.113.7","userAgent":"Agent"}}}`)
	if ev.Kind != "opened" || ev.Data["client_ip"] != "203.0.113.7" {
		t.Fatalf("opened = %+v data %+v", ev, ev.Data)
	}
	ev = mustResendEvent(t, `{"type":"email.clicked","data":{"email_id":"re_6","to":["a@b.co"],"click":{"link":"https://example.com/x"}}}`)
	if ev.Kind != "clicked" || ev.Data["url"] != "https://example.com/x" {
		t.Fatalf("clicked = %+v data %+v", ev, ev.Data)
	}
	// Without a svix-id the Resend email id dedupes instead.
	evs, ok, err := ParseResendEvent([]byte(`{"type":"email.delivered","data":{"email_id":"re_7","to":["a@b.co"]}}`), "")
	if err != nil || !ok || len(evs) != 1 || evs[0].Data["provider_message_id"] != "re_7" {
		t.Fatalf("no-svix delivered ok=%v err=%v evs=%v", ok, err, evs)
	}
	if _, ok, err := ParseResendEvent([]byte(`{"type":"email.sent","data":{"email_id":"re_8"}}`), "m1"); ok || err != nil {
		t.Fatalf("email.sent ok=%v err=%v, want ignored", ok, err)
	}
	if _, _, err := ParseResendEvent([]byte(`not json`), "m1"); !errors.Is(err, ErrInvalidResendEvent) {
		t.Fatalf("malformed err = %v, want ErrInvalidResendEvent", err)
	}
}

func svixHeaders(t *testing.T, secretB64, id string, ts int64, body []byte) http.Header {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(secretB64)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + strconv.FormatInt(ts, 10) + "."))
	mac.Write(body)
	h := http.Header{}
	h.Set("svix-id", id)
	h.Set("svix-timestamp", strconv.FormatInt(ts, 10))
	h.Set("svix-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return h
}

func TestVerifySvixSignature(t *testing.T) {
	body := []byte(`{"type":"email.delivered"}`)
	secret := base64.StdEncoding.EncodeToString([]byte("signing-secret"))
	now := time.Unix(1700000000, 0)
	h := svixHeaders(t, secret, "msg_1", now.Unix(), body)
	if err := VerifySvixSignature(h, body, "whsec_"+secret, now); err != nil {
		t.Fatalf("valid = %v", err)
	}
	// A second (rotated) signature entry may also match.
	h2 := svixHeaders(t, secret, "msg_1", now.Unix(), body)
	h2.Set("svix-signature", "v1,bogus "+h2.Get("svix-signature"))
	if err := VerifySvixSignature(h2, body, secret, now); err != nil {
		t.Fatalf("rotated valid = %v", err)
	}
	if err := VerifySvixSignature(h, []byte(`{"type":"email.bounced"}`), "whsec_"+secret, now); !errors.Is(err, ErrResendAuth) {
		t.Fatalf("tampered body err = %v, want ErrResendAuth", err)
	}
	if err := VerifySvixSignature(h, body, "whsec_"+base64.StdEncoding.EncodeToString([]byte("other")), now); !errors.Is(err, ErrResendAuth) {
		t.Fatalf("wrong key err = %v, want ErrResendAuth", err)
	}
	stale := svixHeaders(t, secret, "msg_1", now.Add(-time.Hour).Unix(), body)
	if err := VerifySvixSignature(stale, body, secret, now); !errors.Is(err, ErrResendAuth) {
		t.Fatalf("stale err = %v, want ErrResendAuth", err)
	}
	if err := VerifySvixSignature(http.Header{}, body, secret, now); !errors.Is(err, ErrResendAuth) {
		t.Fatalf("missing headers err = %v, want ErrResendAuth", err)
	}
}

func TestHandleResendIgnoredForUnknownMail(t *testing.T) {
	svc := &Service{}
	out, err := svc.HandleResend(context.Background(), "prj_x", "msg_9", []byte(`{"type":"email.sent","data":{"email_id":"re_9"}}`))
	if err != nil || out != "ignored" {
		t.Fatalf("email.sent = %q %v, want ignored", out, err)
	}
}

// The raw payload must survive a round trip through the documented
// Resend shape used by the API tests; guard the field names here.
func TestResendPayloadShapeSanity(t *testing.T) {
	raw := fmt.Sprintf(`{"type":"email.bounced","created_at":"2026-01-01T00:00:00.000Z","data":{"email_id":"re_x","from":"App <app@example.com>","to":[%s],"subject":"Welcome","tags":[{"name":"herald_email_id","value":"em_x"}],"bounce":{"type":"Permanent","message":"550 user unknown"}}}`, `"gone@example.com"`)
	ev := mustResendEvent(t, raw)
	if ev.EmailID != "em_x" || ev.Recipient != "gone@example.com" || !strings.Contains(ev.Detail, "bounce") {
		t.Fatalf("event = %+v", ev)
	}
}
