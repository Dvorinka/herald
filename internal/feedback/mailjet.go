package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrInvalidMailjetEvent marks a payload that is not JSON herald can
// parse as a Mailjet event webhook payload; callers answer 400.
var ErrInvalidMailjetEvent = errors.New("mailjet event is not valid JSON")

// mailjetEvent is the subset of a Mailjet event payload herald acts
// on. Mailjet posts a JSON array; Event is delivered/bounced/
// blocked/spamcompl/open/click, Email the recipient, MessageID the
// provider id, CustomID the herald email id echoed from send.
type mailjetEvent struct {
	Event          string `json:"Event"`
	Email          string `json:"Email"`
	MessageID      string `json:"MessageID"`
	CustomID       string `json:"CustomID"`
	ErrorRelatedTo string `json:"ErrorRelatedTo"`
	Comment        string `json:"Comment"`
}

func ParseMailjetEvent(raw []byte) ([]Event, bool, error) {
	var raws []mailjetEvent
	if err := json.Unmarshal(raw, &raws); err != nil {
		// Also accept a single object for forwarding hops.
		var one mailjetEvent
		if err2 := json.Unmarshal(raw, &one); err2 != nil {
			return nil, false, fmt.Errorf("%w: %v", ErrInvalidMailjetEvent, err)
		}
		raws = []mailjetEvent{one}
	}
	var out []Event
	for _, ev := range raws {
		recipient := strings.ToLower(strings.TrimSpace(ev.Email))
		data := map[string]any{}
		if ev.MessageID != "" {
			data["provider_message_id"] = ev.MessageID
			data["provider_event_id"] = ev.MessageID + ":" + strings.ToLower(ev.Event) + ":" + recipient
		}
		reason := ev.ErrorRelatedTo
		if reason == "" {
			reason = ev.Comment
		}
		base := Event{
			Recipient: recipient, EmailID: ev.CustomID, Provider: "mailjet",
			ProviderMessageID: ev.MessageID, Data: data,
		}
		switch strings.ToLower(strings.TrimSpace(ev.Event)) {
		case "delivered":
			base.Kind = "delivered"
			base.Detail = "The provider confirmed delivery"
		case "bounced", "hard_bounce":
			base.Kind = "bounced"
			base.Class = classifyMailjetBounce(reason, ClassHard)
			base.Detail = "The provider reported a hard bounce"
		case "soft_bounce", "temporarily_blocked":
			base.Kind = "bounced"
			base.Class = classifyMailjetBounce(reason, ClassSoft)
			base.Detail = "The provider reported a soft bounce"
		case "blocked":
			base.Kind = "bounced"
			base.Class = classifyMailjetBounce(reason, ClassBlock)
			base.Detail = "The provider reported a blocked send"
		case "spamcompl", "spam", "complaint":
			base.Kind = "complained"
			base.Detail = "The provider reported a spam complaint"
		case "open", "opened":
			base.Kind = "opened"
			base.Detail = "The provider reported an open"
		case "click", "clicked":
			base.Kind = "clicked"
			base.Detail = "The provider reported a click"
		default:
			continue
		}
		out = append(out, base)
	}
	if len(out) == 0 {
		return nil, false, nil
	}
	return out, true, nil
}

func classifyMailjetBounce(reason string, fallback Class) Class {
	if c := ClassifyDiagnostic(reason); c != ClassUnknown {
		return c
	}
	return fallback
}

// HandleMailjet applies one Mailjet webhook payload for one provider
// row's project, mirroring HandleScaleway.
func (s *Service) HandleMailjet(ctx context.Context, projectID string, raw []byte) (string, error) {
	events, ok, err := ParseMailjetEvent(raw)
	if err != nil || !ok {
		return "ignored", err
	}
	for _, ev := range events {
		e, err := s.findEmail(ctx, ev)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", err
		}
		if projectID != "" && e.ProjectID != projectID {
			continue
		}
		// DeliveryEventExists keys on provider_message_id, so Mailjet
		// repeats (same MessageID and kind) dedupe on the plain id;
		// different kinds for one message are distinct events.
		dedupeID := ev.ProviderMessageID
		if dedupeID != "" {
			seen, err := s.store.DeliveryEventExists(ctx, e.ID, ev.Kind, dedupeID)
			if err != nil {
				return "", err
			}
			if seen {
				continue
			}
		}
		if err := s.apply(ctx, e, ev); err != nil {
			return "", err
		}
	}
	return "ok", nil
}
