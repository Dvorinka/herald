package feedback

import (
	"context"
	"errors"
	"testing"
)

func TestParseSparkPostEventKinds(t *testing.T) {
	evs, ok, err := ParseSparkPostEvent([]byte(`[{"type":"delivery","rcpt_to":"To@Example.com","transmission_id":"sp-1","metadata":{"herald_email_id":"em_123"}}]`))
	if err != nil || !ok || len(evs) != 1 {
		t.Fatalf("ok=%v err=%v evs=%v", ok, err, evs)
	}
	ev := evs[0]
	if ev.Kind != "delivered" || ev.Recipient != "to@example.com" || ev.ProviderMessageID != "sp-1" || ev.Provider != "sparkpost" || ev.EmailID != "em_123" {
		t.Fatalf("ev=%+v", ev)
	}
	evs, ok, _ = ParseSparkPostEvent([]byte(`[{"type":"bounce","rcpt_to":"a@b.co","transmission_id":"sp-2","reason":"550 mailbox unavailable"}]`))
	if !ok || evs[0].Kind != "bounced" || evs[0].Class != ClassHard {
		t.Fatalf("bounced=%+v", evs)
	}
	evs, ok, _ = ParseSparkPostEvent([]byte(`{"type":"spam_complaint","rcpt_to":"a@b.co","transmission_id":"sp-3"}`))
	if !ok || evs[0].Kind != "complained" {
		t.Fatalf("spam=%+v", evs)
	}
	if _, ok, err := ParseSparkPostEvent([]byte(`[{"type":"injection","rcpt_to":"a@b.co"}]`)); ok || err != nil {
		t.Fatalf("injection ok=%v err=%v", ok, err)
	}
	if _, _, err := ParseSparkPostEvent([]byte(`not json`)); !errors.Is(err, ErrInvalidSparkPostEvent) {
		t.Fatalf("err=%v", err)
	}
}

func TestHandleSparkPostIgnored(t *testing.T) {
	svc := &Service{}
	out, err := svc.HandleSparkPost(context.Background(), "prj_x", []byte(`[{"type":"injection"}]`))
	if err != nil || out != "ignored" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}
