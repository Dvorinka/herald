package feedback

import (
	"context"
	"errors"
	"testing"
)

func mustScalewayEvent(t *testing.T, raw string) Event {
	t.Helper()
	evs, ok, err := ParseScalewayEvent([]byte(raw))
	if err != nil || !ok || len(evs) != 1 {
		t.Fatalf("ParseScalewayEvent ok=%v err=%v evs=%v", ok, err, evs)
	}
	return evs[0]
}

func TestParseScalewayEventKinds(t *testing.T) {
	ev := mustScalewayEvent(t, `{"id":"evt-1","type":"email_delivered","email_to":"To@Example.com","email_id":"scw-1","email_headers":[{"key":"X-Herald-Email-Id","value":"em_123"}]}`)
	if ev.Kind != "delivered" || ev.Recipient != "to@example.com" || ev.ProviderMessageID != "scw-1" || ev.Provider != "scaleway" || ev.EmailID != "em_123" {
		t.Fatalf("delivered = %+v", ev)
	}
	if ev.Data["provider_event_id"] != "evt-1" || ev.Data["scaleway_email_id"] != "scw-1" {
		t.Fatalf("data = %v", ev.Data)
	}
	ev = mustScalewayEvent(t, `{"type":"email_dropped","email_to":"a@b.co","email_id":"s2","email_response_message":"550 mailbox unavailable"}`)
	if ev.Kind != "bounced" || ev.Class != ClassHard {
		t.Fatalf("dropped = %+v", ev)
	}
	ev = mustScalewayEvent(t, `{"type":"email_deferred","email_to":"a@b.co","email_id":"s3"}`)
	if ev.Kind != "bounced" || ev.Class != ClassSoft {
		t.Fatalf("deferred = %+v", ev)
	}
	ev = mustScalewayEvent(t, `{"type":"email_spam","email_to":"a@b.co","email_id":"s4"}`)
	if ev.Kind != "complained" {
		t.Fatalf("spam = %+v", ev)
	}
	ev = mustScalewayEvent(t, `{"type":"email_mailbox_not_found","email_to":"a@b.co","email_id":"s5"}`)
	if ev.Kind != "bounced" || ev.Class != ClassHard {
		t.Fatalf("notfound = %+v", ev)
	}
	if _, ok, err := ParseScalewayEvent([]byte(`{"type":"email_queued","email_to":"a@b.co"}`)); ok || err != nil {
		t.Fatalf("queued ok=%v err=%v, want ignored", ok, err)
	}
	if _, _, err := ParseScalewayEvent([]byte(`not json`)); !errors.Is(err, ErrInvalidScalewayEvent) {
		t.Fatalf("malformed err = %v, want ErrInvalidScalewayEvent", err)
	}
}

func TestHandleScalewayIgnoredForUnknownMail(t *testing.T) {
	svc := &Service{}
	out, err := svc.HandleScaleway(context.Background(), "prj_x", []byte(`{"type":"email_queued"}`))
	if err != nil || out != "ignored" {
		t.Fatalf("out=%q err=%v, want ignored/nil", out, err)
	}
}
