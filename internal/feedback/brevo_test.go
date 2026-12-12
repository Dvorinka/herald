package feedback

import (
	"context"
	"errors"
	"testing"
)

func mustBrevoEvent(t *testing.T, raw string) Event {
	t.Helper()
	evs, ok, err := ParseBrevoEvent([]byte(raw))
	if err != nil || !ok || len(evs) != 1 {
		t.Fatalf("parse ok=%v err=%v evs=%v", ok, err, evs)
	}
	return evs[0]
}

func TestParseBrevoEventKinds(t *testing.T) {
	ev := mustBrevoEvent(t, `{"event":"delivered","email":"To@Example.com","message-id":"<abc@brevo.com>","ts_event":1700000000}`)
	if ev.Kind != "delivered" || ev.Recipient != "to@example.com" || ev.ProviderMessageID != "<abc@brevo.com>" || ev.Provider != "brevo" {
		t.Fatalf("delivered = %+v", ev)
	}
	ev = mustBrevoEvent(t, `{"event":"hard_bounce","email":"a@b.co","message-id":"m1","reason":"550 mailbox unavailable"}`)
	if ev.Kind != "bounced" || ev.Class != ClassHard {
		t.Fatalf("hard_bounce = %+v class %q", ev, ev.Class)
	}
	ev = mustBrevoEvent(t, `{"event":"soft_bounce","email":"a@b.co","message-id":"m2"}`)
	if ev.Kind != "bounced" || ev.Class != ClassSoft {
		t.Fatalf("soft_bounce = %+v class %q", ev, ev.Class)
	}
	ev = mustBrevoEvent(t, `{"event":"spam","email":"a@b.co","message-id":"m3","tags":["em_123"]}`)
	if ev.Kind != "complained" || ev.EmailID != "em_123" {
		t.Fatalf("spam = %+v", ev)
	}
	ev = mustBrevoEvent(t, `{"event":"complaints","email":"a@b.co","message-id":"m3b"}`)
	if ev.Kind != "complained" {
		t.Fatalf("complaints = %+v", ev)
	}
	ev = mustBrevoEvent(t, `{"event":"invalid_email","email":"a@b.co","message-id":"m3c"}`)
	if ev.Kind != "bounced" || ev.Class != ClassHard {
		t.Fatalf("invalid_email = %+v class %q", ev, ev.Class)
	}
	ev = mustBrevoEvent(t, `{"event":"blocked","email":"a@b.co","message-id":"m3d"}`)
	if ev.Kind != "bounced" || ev.Class != ClassBlock {
		t.Fatalf("blocked = %+v class %q", ev, ev.Class)
	}
	// The per-event uuid is the dedupe key when Brevo sends one; the
	// message id stays available beside it.
	ev = mustBrevoEvent(t, `{"event":"opened","email":"a@b.co","message-id":"m3e","uuid":"u-1"}`)
	if ev.Data["provider_message_id"] != "u-1" || ev.Data["brevo_message_id"] != "m3e" || ev.Data["provider_event_id"] != "u-1" {
		t.Fatalf("uuid dedupe data = %+v", ev.Data)
	}
	ev = mustBrevoEvent(t, `{"event":"clicked","email":"a@b.co","message-id":"m4","link":"https://example.com/x"}`)
	if ev.Kind != "clicked" || ev.Data["url"] != "https://example.com/x" {
		t.Fatalf("clicked = %+v", ev)
	}
	if _, ok, err := ParseBrevoEvent([]byte(`{"event":"deferred","email":"a@b.co"}`)); ok || err != nil {
		t.Fatalf("deferred ok=%v err=%v, want ignored", ok, err)
	}
	if _, _, err := ParseBrevoEvent([]byte(`not json`)); !errors.Is(err, ErrInvalidBrevoEvent) {
		t.Fatalf("malformed err = %v, want ErrInvalidBrevoEvent", err)
	}
}

func TestHandleBrevoIgnoredForUnknownMail(t *testing.T) {
	// No store row exists for the message id: HandleBrevo needs a store,
	// so exercise the parse-level contract through a nil-store service
	// only for the ignored path (no apply happens before lookup).
	svc := &Service{}
	out, err := svc.HandleBrevo(context.Background(), "prj_x", []byte(`{"event":"deferred"}`))
	if err != nil || out != "ignored" {
		t.Fatalf("deferred = %q %v, want ignored", out, err)
	}
}
