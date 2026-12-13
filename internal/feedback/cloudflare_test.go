package feedback

import (
	"context"
	"errors"
	"testing"
)

func mustCloudflareEvent(t *testing.T, raw string) Event {
	t.Helper()
	evs, ok, err := ParseCloudflareEvent([]byte(raw))
	if err != nil || !ok || len(evs) != 1 {
		t.Fatalf("parse ok=%v err=%v evs=%v", ok, err, evs)
	}
	return evs[0]
}

func TestParseCloudflareEventKinds(t *testing.T) {
	ev := mustCloudflareEvent(t, `{"type":"cf.email.sending.message.delivered","payload":{"eventId":"ev-1","messageId":"<cf1@example.com>","recipient":"To@Example.com","delivery":{"status":"delivered","smtpResponse":"250 2.0.0 OK"}},"metadata":{"eventTimestamp":"2026-06-01T02:48:57.132Z"}}`)
	if ev.Kind != "delivered" || ev.Recipient != "to@example.com" || ev.ProviderMessageID != "<cf1@example.com>" || ev.Provider != "cloudflare" {
		t.Fatalf("delivered = %+v", ev)
	}
	if ev.Data["provider_message_id"] != "ev-1" || ev.Data["cloudflare_message_id"] != "<cf1@example.com>" || ev.Data["provider_event_id"] != "ev-1" {
		t.Fatalf("dedupe data = %+v", ev.Data)
	}

	ev = mustCloudflareEvent(t, `{"type":"cf.email.sending.message.bounced","payload":{"eventId":"ev-2","messageId":"m-hard","recipient":"a@b.co","bounce":{"type":"hard","classification":"permanent_failure","reason":"550 5.1.1 User unknown"}}}`)
	if ev.Kind != "bounced" || ev.Class != ClassHard {
		t.Fatalf("hard bounce = %+v class %q", ev, ev.Class)
	}

	ev = mustCloudflareEvent(t, `{"type":"cf.email.sending.message.deferred","payload":{"eventId":"ev-3","messageId":"m-soft","recipient":"a@b.co","bounce":{"type":"soft","classification":"temporary_failure","reason":"451 4.2.0 Temporary mailbox error"}}}`)
	if ev.Kind != "delayed" {
		t.Fatalf("deferred kind = %q, want delayed (%+v)", ev.Kind, ev)
	}

	ev = mustCloudflareEvent(t, `{"type":"cf.email.sending.message.bounced","payload":{"eventId":"ev-4","messageId":"m-soft2","recipient":"a@b.co","bounce":{"type":"soft","reason":"451 try later"}}}`)
	if ev.Kind != "bounced" || ev.Class != ClassSoft {
		t.Fatalf("soft bounce = %+v class %q", ev, ev.Class)
	}

	ev = mustCloudflareEvent(t, `{"type":"cf.email.sending.message.complained","payload":{"eventId":"ev-5","messageId":"m-spam","recipient":"a@b.co","complaint":{"type":"abuse"}}}`)
	if ev.Kind != "complained" {
		t.Fatalf("complained = %+v", ev)
	}

	ev = mustCloudflareEvent(t, `{"type":"cf.email.sending.message.failed","payload":{"eventId":"ev-6","messageId":"m-fail","recipient":"a@b.co","failure":{"reason":"delivery_failed"}}}`)
	if ev.Kind != "bounced" || ev.Class != ClassUnknown {
		t.Fatalf("failed = %+v class %q", ev, ev.Class)
	}

	ev = mustCloudflareEvent(t, `{"type":"cf.email.sending.message.rejected","payload":{"eventId":"ev-7","messageId":"m-rej","recipient":"a@b.co","rejection":{"reason":"suppressed","party":"recipient","detail":"Recipient is suppressed"}}}`)
	if ev.Kind != "bounced" || ev.Class != ClassBlock {
		t.Fatalf("rejected-suppressed = %+v class %q", ev, ev.Class)
	}

	// Tolerant flat shape plus header correlation.
	ev = mustCloudflareEvent(t, `{"event":"opened","email":"a@b.co","message_id":"m-open","payload":{"headers":{"X-Herald-Email-Id":"em_123"}}}`)
	if ev.Kind != "opened" || ev.EmailID != "em_123" || ev.Recipient != "a@b.co" || ev.ProviderMessageID != "m-open" {
		t.Fatalf("flat opened = %+v", ev)
	}

	ev = mustCloudflareEvent(t, `{"type":"cf.email.sending.message.clicked","payload":{"eventId":"ev-8","messageId":"m-click","recipient":"a@b.co","link":"https://example.com/x"}}`)
	if ev.Kind != "clicked" || ev.Data["url"] != "https://example.com/x" {
		t.Fatalf("clicked = %+v", ev)
	}

	if _, ok, err := ParseCloudflareEvent([]byte(`{"type":"cf.email.sending.message.unknown_thing","payload":{"messageId":"m1"}}`)); ok || err != nil {
		t.Fatalf("unknown type ok=%v err=%v, want ignored", ok, err)
	}
	if _, _, err := ParseCloudflareEvent([]byte(`not json`)); !errors.Is(err, ErrInvalidCloudflareEvent) {
		t.Fatalf("malformed err = %v, want ErrInvalidCloudflareEvent", err)
	}
}

func TestHandleCloudflareIgnoredForUnknownMail(t *testing.T) {
	svc := &Service{}
	out, err := svc.HandleCloudflare(context.Background(), "prj_x", []byte(`{"type":"cf.email.sending.message.unknown_thing"}`))
	if err != nil || out != "ignored" {
		t.Fatalf("unknown = %q %v, want ignored", out, err)
	}
}
