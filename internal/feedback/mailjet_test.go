package feedback

import (
	"context"
	"errors"
	"testing"
)

func TestParseMailjetEventKinds(t *testing.T) {
	evs, ok, err := ParseMailjetEvent([]byte(`[{"Event":"delivered","Email":"To@Example.com","MessageID":"mj-1","CustomID":"em_123"}]`))
	if err != nil || !ok || len(evs) != 1 {
		t.Fatalf("ok=%v err=%v evs=%v", ok, err, evs)
	}
	ev := evs[0]
	if ev.Kind != "delivered" || ev.Recipient != "to@example.com" || ev.ProviderMessageID != "mj-1" || ev.Provider != "mailjet" || ev.EmailID != "em_123" {
		t.Fatalf("ev=%+v", ev)
	}
	evs, ok, _ = ParseMailjetEvent([]byte(`[{"Event":"bounced","Email":"a@b.co","MessageID":"mj-2","ErrorRelatedTo":"550 mailbox unavailable"}]`))
	if !ok || evs[0].Kind != "bounced" || evs[0].Class != ClassHard {
		t.Fatalf("bounced=%+v", evs)
	}
	evs, ok, _ = ParseMailjetEvent([]byte(`[{"Event":"spamcompl","Email":"a@b.co","MessageID":"mj-3"}]`))
	if !ok || evs[0].Kind != "complained" {
		t.Fatalf("spam=%+v", evs)
	}
	if _, ok, err := ParseMailjetEvent([]byte(`[{"Event":"sent","Email":"a@b.co"}]`)); ok || err != nil {
		t.Fatalf("sent ok=%v err=%v", ok, err)
	}
	if _, _, err := ParseMailjetEvent([]byte(`not json`)); !errors.Is(err, ErrInvalidMailjetEvent) {
		t.Fatalf("err=%v", err)
	}
}

func TestHandleMailjetIgnored(t *testing.T) {
	svc := &Service{}
	out, err := svc.HandleMailjet(context.Background(), "prj_x", []byte(`[{"Event":"sent"}]`))
	if err != nil || out != "ignored" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}
