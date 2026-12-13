package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrInvalidScalewayEvent marks a payload that is not JSON herald can
// parse as a Scaleway TEM webhook event; callers answer 400.
var ErrInvalidScalewayEvent = errors.New("scaleway event is not valid JSON")

type scalewayHeader struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// scalewayEvent is the subset of a TEM webhook payload herald acts on:
// `type` (email_delivered, email_dropped, email_deferred, email_spam,
// email_mailbox_not_found, email_blocklisted, email_queued,
// blocklist_created), `email_to`, `email_id`, and `email_headers`
// (which echo the X-Herald-Email-Id correlation header sent at send).
type scalewayEvent struct {
	ID                   string           `json:"id"`
	Type                 string           `json:"type"`
	EmailTo              string           `json:"email_to"`
	EmailID              string           `json:"email_id"`
	EmailError           string           `json:"email_error"`
	EmailResponseCode    int              `json:"email_response_code"`
	EmailResponseMessage string           `json:"email_response_message"`
	EmailHeaders         []scalewayHeader `json:"email_headers"`
}

func ParseScalewayEvent(raw []byte) ([]Event, bool, error) {
	var ev scalewayEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrInvalidScalewayEvent, err)
	}
	recipient := strings.ToLower(strings.TrimSpace(ev.EmailTo))
	emailID := ""
	for _, h := range ev.EmailHeaders {
		if strings.EqualFold(h.Key, "X-Herald-Email-Id") {
			emailID = strings.TrimSpace(h.Value)
			break
		}
	}
	dedupeID := ev.ID
	data := map[string]any{}
	if dedupeID != "" {
		data["provider_message_id"] = dedupeID
		data["provider_event_id"] = dedupeID
	}
	if ev.EmailID != "" {
		data["scaleway_email_id"] = ev.EmailID
	}
	if ev.EmailResponseCode != 0 {
		data["smtp_code"] = ev.EmailResponseCode
	}
	reason := ev.EmailResponseMessage
	if reason == "" {
		reason = ev.EmailError
	}
	base := func() Event {
		return Event{
			Recipient: recipient, EmailID: emailID, Provider: "scaleway",
			ProviderMessageID: ev.EmailID, Data: data,
		}
	}
	switch strings.ToLower(strings.TrimSpace(ev.Type)) {
	case "email_delivered":
		e := base()
		e.Kind = "delivered"
		e.Detail = "The provider confirmed delivery"
		return []Event{e}, true, nil
	case "email_dropped", "email_mailbox_not_found", "hard_bounce":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyScalewayBounce(reason, ClassHard)
		e.Detail = "The provider reported a hard bounce"
		return []Event{e}, true, nil
	case "email_deferred", "soft_bounce":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyScalewayBounce(reason, ClassSoft)
		e.Detail = "The provider reported a soft bounce"
		return []Event{e}, true, nil
	case "email_blocklisted":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyScalewayBounce(reason, ClassBlock)
		e.Detail = "The provider reported a blocked send"
		return []Event{e}, true, nil
	case "email_spam", "spam", "complaint":
		e := base()
		e.Kind = "complained"
		e.Detail = "The provider reported a spam complaint"
		return []Event{e}, true, nil
	case "email_opened", "opened":
		e := base()
		e.Kind = "opened"
		e.Detail = "The provider reported an open"
		return []Event{e}, true, nil
	case "email_clicked", "clicked":
		e := base()
		e.Kind = "clicked"
		e.Detail = "The provider reported a click"
		return []Event{e}, true, nil
	}
	return nil, false, nil
}

func classifyScalewayBounce(reason string, fallback Class) Class {
	if c := ClassifyDiagnostic(reason); c != ClassUnknown {
		return c
	}
	return fallback
}

// HandleScaleway applies one TEM webhook payload for one provider
// row's project, mirroring HandleBrevo.
func (s *Service) HandleScaleway(ctx context.Context, projectID string, raw []byte) (string, error) {
	events, ok, err := ParseScalewayEvent(raw)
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
