package feedback

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func mailgunPayload(event string, extra string) []byte {
	extraPart := ""
	if extra != "" {
		extraPart = "," + extra
	}
	return []byte(fmt.Sprintf(`{"event-data":{"id":"evt-1","event":%q,"timestamp":1700000000.5,"recipient":"Reader@Example.com","domain":"mg.example.com","tags":["campaign","em_abc"],"message":{"headers":{"Message-Id":"<mg-msg-1>"} }%s}}`, event, extraPart))
}

func TestParseMailgunEventMapping(t *testing.T) {
	cases := []struct {
		name    string
		payload []byte
		kind    string
		class   Class
		ok      bool
	}{
		{"delivered", mailgunPayload("delivered", ``), "delivered", "", true},
		{"complained", mailgunPayload("complained", ``), "complained", "", true},
		{"opened", mailgunPayload("opened", `"user-agent":"Agent","client-os":"Linux"`), "opened", "", true},
		{"clicked", mailgunPayload("clicked", `"click":{"url":"https://example.com/x"}`), "clicked", "", true},
		{"failed permanent 550", mailgunPayload("failed", `"severity":"permanent","delivery-status":{"code":550,"message":"550 5.1.1 no such user"}`), "bounced", ClassHard, true},
		{"failed permanent block", mailgunPayload("failed", `"severity":"permanent","delivery-status":{"code":550,"message":"550 5.7.1 blocked by policy"}`), "bounced", ClassBlock, true},
		{"failed temporary", mailgunPayload("failed", `"severity":"temporary","delivery-status":{"code":451,"message":"451 try later"}`), "delayed", "", true},
		{"failed 4xx no severity", mailgunPayload("failed", `"delivery-status":{"code":421,"message":"421 later"}`), "delayed", "", true},
		{"unsubscribed ignored", mailgunPayload("unsubscribed", ``), "", "", false},
		{"stored ignored", mailgunPayload("stored", ``), "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events, ok, err := ParseMailgunEvent(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			if ok != tc.ok {
				t.Fatalf("ok=%v want %v", ok, tc.ok)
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
			if ev.Provider != "mailgun" || ev.EmailID != "em_abc" || ev.Recipient != "reader@example.com" {
				t.Fatalf("correlation provider=%q email=%q recipient=%q", ev.Provider, ev.EmailID, ev.Recipient)
			}
			if ev.ProviderMessageID != "mg-msg-1" {
				t.Fatalf("provider message id=%q want bare mg-msg-1", ev.ProviderMessageID)
			}
			if got, _ := ev.Data["provider_message_id"].(string); got != "evt-1" {
				t.Fatalf("dedupe id=%q want evt-1", got)
			}
		})
	}
}

func TestParseMailgunEventGarbageAndUserVariable(t *testing.T) {
	if _, _, err := ParseMailgunEvent([]byte("{nope")); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("garbage err=%v want ErrInvalidEvent", err)
	}
	raw := []byte(`{"event-data":{"id":"e1","event":"delivered","recipient":"a@example.com","tags":["something"],"user-variables":{"herald_email_id":"em_xyz"},"message":{"headers":{}}}}`)
	events, ok, err := ParseMailgunEvent(raw)
	if err != nil || !ok || len(events) != 1 {
		t.Fatalf("ok=%v err=%v events=%d", ok, err, len(events))
	}
	if events[0].EmailID != "em_xyz" {
		t.Fatalf("email id=%q want user variable", events[0].EmailID)
	}
	// Click URL lands in the same data fields Postmark uses.
	raw = []byte(`{"event-data":{"id":"e2","event":"clicked","recipient":"a@example.com","tags":["em_xyz"],"click":{"url":"https://example.com/y"}}}`)
	events, _, _ = ParseMailgunEvent(raw)
	if events[0].Data["url"] != "https://example.com/y" || events[0].Data["original_link"] != "https://example.com/y" {
		t.Fatalf("click data=%v", events[0].Data)
	}
}

func TestVerifyMailgunSignature(t *testing.T) {
	key := "signing-secret"
	ts, token := "1700000000", "tok123"
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(ts + token))
	sig := hex.EncodeToString(mac.Sum(nil))
	payload, _ := json.Marshal(map[string]any{
		"signature":  map[string]string{"timestamp": ts, "token": token, "signature": sig},
		"event-data": map[string]any{"id": "e1", "event": "delivered"},
	})
	if err := VerifyMailgunSignature(payload, key); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyMailgunSignature(payload, "wrong-key"); !errors.Is(err, ErrMailgunAuth) {
		t.Fatalf("wrong key err=%v want ErrMailgunAuth", err)
	}
	unsigned, _ := json.Marshal(map[string]any{"event-data": map[string]any{"id": "e1"}})
	if err := VerifyMailgunSignature(unsigned, key); !errors.Is(err, ErrMailgunAuth) {
		t.Fatalf("unsigned err=%v want ErrMailgunAuth", err)
	}
}
