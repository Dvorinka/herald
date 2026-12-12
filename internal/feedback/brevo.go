package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrInvalidBrevoEvent marks a payload that is not JSON herald can parse
// as a Brevo event; callers answer 400 so the sender does not retry
// malformed input.
var ErrInvalidBrevoEvent = errors.New("brevo event is not valid JSON")

// brevoEvent is the subset of a Brevo transactional webhook payload
// herald acts on. Brevo events carry `event` (delivered, hard_bounce,
// soft_bounce, blocked, spam, unsubscribed, clicked, opened, ...), the
// recipient `email`, and the `message-id` the send response returned.
// Tags sent on the send come back as `tag`/`tags` and may carry herald's
// email id. Field names for the per-event unique id vary by Brevo
// surface (`uuid` on transactional events, numeric `id` elsewhere), so
// both are parsed tolerantly and whichever is present dedupes retries;
// unknown or extra fields are ignored.
type brevoEvent struct {
	Event     string   `json:"event"`
	Email     string   `json:"email"`
	MessageID string   `json:"message-id"`
	Reason    string   `json:"reason"`
	Tag       string   `json:"tag"`
	Tags      []string `json:"tags"`
	Link      string   `json:"link"`
	URL       string   `json:"url"`
	UUID      string   `json:"uuid"`
	ID        int64    `json:"id"`
	TsEvent   int64    `json:"ts_event"`
	Ts        int64    `json:"ts"`
}

// ParseBrevoEvent turns one Brevo webhook payload into the same
// normalized events the SES path produces. ok is false for event types
// herald does not track (deferred, request, error, ...).
func ParseBrevoEvent(raw []byte) ([]Event, bool, error) {
	var ev brevoEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrInvalidBrevoEvent, err)
	}
	recipient := strings.ToLower(strings.TrimSpace(ev.Email))
	emailID := strings.TrimSpace(ev.Tag)
	if emailID == "" {
		for _, t := range ev.Tags {
			if strings.HasPrefix(t, "em_") {
				emailID = t
				break
			}
		}
	}
	// Dedupe key preference (the Mailgun pattern, where the event id
	// rides provider_message_id): a per-event uuid/id when Brevo sends
	// one, so two distinct opens of one message both record; otherwise
	// the message id, the way Postmark dedupes retries.
	dedupeID := ev.UUID
	if dedupeID == "" && ev.ID != 0 {
		dedupeID = fmt.Sprintf("brevo-event-%d", ev.ID)
	}
	if dedupeID == "" {
		dedupeID = ev.MessageID
	}
	data := map[string]any{"provider_message_id": dedupeID}
	if ev.MessageID != "" {
		data["brevo_message_id"] = ev.MessageID
	}
	if ev.UUID != "" {
		data["provider_event_id"] = ev.UUID
	}
	if ev.Tag != "" {
		data["tag"] = ev.Tag
	}
	if len(ev.Tags) > 0 {
		data["tags"] = ev.Tags
	}
	ts := ev.TsEvent
	if ts == 0 {
		ts = ev.Ts
	}
	if ts != 0 {
		data["timestamp"] = ts
	}
	base := func() Event {
		return Event{
			Recipient: recipient, EmailID: emailID, Provider: "brevo",
			ProviderMessageID: ev.MessageID, Data: data,
		}
	}
	switch strings.ToLower(strings.TrimSpace(ev.Event)) {
	case "delivered":
		e := base()
		e.Kind = "delivered"
		e.Detail = "The provider confirmed delivery"
		return []Event{e}, true, nil
	case "hard_bounce":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyBrevoBounce(ev, ClassHard)
		e.Detail = "The provider reported a hard bounce"
		return []Event{e}, true, nil
	case "soft_bounce":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyBrevoBounce(ev, ClassSoft)
		e.Detail = "The provider reported a soft bounce"
		return []Event{e}, true, nil
	case "blocked":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyBrevoBounce(ev, ClassBlock)
		e.Detail = "The provider reported a blocked send"
		return []Event{e}, true, nil
	case "invalid_email":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyBrevoBounce(ev, ClassHard)
		e.Detail = "The provider reported an invalid recipient address"
		return []Event{e}, true, nil
	case "spam", "complaint", "complaints":
		e := base()
		e.Kind = "complained"
		e.Detail = "The provider reported a spam complaint"
		return []Event{e}, true, nil
	case "opened":
		e := base()
		e.Kind = "opened"
		e.Detail = "The provider reported an open"
		return []Event{e}, true, nil
	case "clicked":
		e := base()
		e.Kind = "clicked"
		e.Detail = "The provider reported a click"
		if ev.Link != "" {
			data["original_link"] = ev.Link
			data["url"] = ev.Link
		} else if ev.URL != "" {
			data["original_link"] = ev.URL
			data["url"] = ev.URL
		}
		return []Event{e}, true, nil
	}
	return nil, false, nil
}

func classifyBrevoBounce(ev brevoEvent, fallback Class) Class {
	if c := ClassifyDiagnostic(ev.Reason); c != ClassUnknown {
		return c
	}
	return fallback
}

// HandleBrevo applies one Brevo webhook payload for one provider row's
// project, mirroring HandlePostmark/HandleMailgun: unknown mail, other
// projects and already-applied events under the same Brevo event id
// (uuid when present, else message id) are ignored.
func (s *Service) HandleBrevo(ctx context.Context, projectID string, raw []byte) (string, error) {
	events, ok, err := ParseBrevoEvent(raw)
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
		dedupeID, _ := ev.Data["provider_message_id"].(string)
		if dedupeID == "" {
			dedupeID = ev.ProviderMessageID
		}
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
