package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrInvalidSparkPostEvent marks a payload that is not JSON herald
// can parse as a SparkPost event webhook payload; callers answer 400.
var ErrInvalidSparkPostEvent = errors.New("sparkpost event is not valid JSON")

// sparkpostEvent is the subset of a SparkPost event payload herald
// acts on. SparkPost posts one event object (or a batch array of
// them); Type is delivery/bounce/open/click/spam_complaint/
// policy_rejection, RcptTo the recipient, TransmissionID/
// MessageID the provider ids, and Metadata heralds copy of the
// transmission metadata (herald_email_id).
type sparkpostEvent struct {
	Type           string `json:"type"`
	RcptTo         string `json:"rcpt_to"`
	TransmissionID string `json:"transmission_id"`
	MessageID      string `json:"id"`
	BounceClass    string `json:"bounce_class"`
	DeliveryCode   string `json:"delivery_code"`
	Reason         string `json:"reason"`
	Metadata       struct {
		HeraldEmailID string `json:"herald_email_id"`
	} `json:"metadata"`
}

func ParseSparkPostEvent(raw []byte) ([]Event, bool, error) {
	var raws []sparkpostEvent
	if err := json.Unmarshal(raw, &raws); err != nil {
		var one sparkpostEvent
		if err2 := json.Unmarshal(raw, &one); err2 != nil {
			return nil, false, fmt.Errorf("%w: %v", ErrInvalidSparkPostEvent, err)
		}
		raws = []sparkpostEvent{one}
	}
	var out []Event
	for _, ev := range raws {
		recipient := strings.ToLower(strings.TrimSpace(ev.RcptTo))
		providerMsgID := ev.TransmissionID
		if providerMsgID == "" {
			providerMsgID = ev.MessageID
		}
		data := map[string]any{}
		if providerMsgID != "" {
			data["provider_message_id"] = providerMsgID
			data["provider_event_id"] = providerMsgID + ":" + strings.ToLower(ev.Type) + ":" + recipient
		}
		reason := ev.Reason
		if reason == "" {
			reason = ev.DeliveryCode
		}
		base := Event{
			Recipient: recipient, EmailID: ev.Metadata.HeraldEmailID, Provider: "sparkpost",
			ProviderMessageID: providerMsgID, Data: data,
		}
		switch strings.ToLower(strings.TrimSpace(ev.Type)) {
		case "delivery", "delivered":
			base.Kind = "delivered"
			base.Detail = "The provider confirmed delivery"
		case "bounce":
			base.Kind = "bounced"
			fallback := ClassHard
			if strings.Contains(strings.ToLower(ev.BounceClass), "soft") {
				fallback = ClassSoft
			}
			base.Class = classifySparkPostBounce(reason+" "+ev.BounceClass, fallback)
			base.Detail = "The provider reported a bounce"
		case "policy_rejection", "validation_failure":
			base.Kind = "bounced"
			base.Class = classifySparkPostBounce(reason, ClassBlock)
			base.Detail = "The provider reported a policy rejection"
		case "spam_complaint", "spam", "complaint":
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

func classifySparkPostBounce(reason string, fallback Class) Class {
	if c := ClassifyDiagnostic(reason); c != ClassUnknown {
		return c
	}
	return fallback
}

// HandleSparkPost applies one SparkPost webhook payload for one
// provider row's project, mirroring HandleMailjet.
func (s *Service) HandleSparkPost(ctx context.Context, projectID string, raw []byte) (string, error) {
	events, ok, err := ParseSparkPostEvent(raw)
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
