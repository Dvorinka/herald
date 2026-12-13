package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrInvalidCloudflareEvent marks a payload that is not JSON herald can
// parse as a Cloudflare email event; callers answer 400 so the sender
// does not retry malformed input.
var ErrInvalidCloudflareEvent = errors.New("cloudflare event is not valid JSON")

// cloudflareEvent is the subset of a Cloudflare Email Sending event
// herald acts on. Cloudflare publishes lifecycle events to Queues via
// event subscriptions (there is no native signed HTTP webhook); a
// forwarder posts them here. The documented envelope is
// {type: "cf.email.sending.message.<kind>", payload: {eventId,
// messageId, sender, recipient, subject, delivery{...}, bounce{...}},
// metadata: {eventTimestamp, ...}}. Parsing is tolerant: flat aliases
// (event/type at the top level, message_id, recipient at the top
// level) are accepted too, and unknown fields and event types are
// ignored safely.
type cloudflareEvent struct {
	Type     string             `json:"type"`
	Event    string             `json:"event"`
	Payload  *cloudflarePayload `json:"payload"`
	Metadata struct {
		EventTimestamp string `json:"eventTimestamp"`
		AccountID      string `json:"accountId"`
	} `json:"metadata"`
	// Flat aliases a simple forwarder might emit instead of nesting.
	MessageID string `json:"message_id"`
	Recipient string `json:"recipient"`
	Email     string `json:"email"`
	EventID   string `json:"event_id"`
}

type cloudflarePayload struct {
	EventID   string `json:"eventId"`
	MessageID string `json:"messageId"`
	Sender    string `json:"sender"`
	Recipient string `json:"recipient"`
	Subject   string `json:"subject"`
	Terminal  bool   `json:"terminal"`
	Delivery  struct {
		Status                 string `json:"status"`
		Provider               string `json:"provider"`
		SMTPStatusCode         string `json:"smtpStatusCode"`
		SMTPEnhancedStatusCode string `json:"smtpEnhancedStatusCode"`
		SMTPResponse           string `json:"smtpResponse"`
	} `json:"delivery"`
	Bounce struct {
		Type           string `json:"type"`
		Classification string `json:"classification"`
		Reason         string `json:"reason"`
	} `json:"bounce"`
	Failure struct {
		Reason string `json:"reason"`
	} `json:"failure"`
	Rejection struct {
		Reason string `json:"reason"`
		Party  string `json:"party"`
		Detail string `json:"detail"`
	} `json:"rejection"`
	Complaint struct {
		Type string `json:"type"`
	} `json:"complaint"`
	// Engagement aliases no documented Cloudflare event carries today,
	// parsed tolerantly if a forwarder adds them.
	Link    string            `json:"link"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// ParseCloudflareEvent turns one Cloudflare webhook payload into the
// same normalized events the SES path produces. ok is false for event
// types herald does not track.
func ParseCloudflareEvent(raw []byte) ([]Event, bool, error) {
	var ev cloudflareEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		// Tolerate a batched payload (a forwarder posting a list).
		var many []cloudflareEvent
		if jerr := json.Unmarshal(raw, &many); jerr == nil && len(many) > 0 {
			var out []Event
			for _, one := range many {
				rawOne, _ := json.Marshal(one)
				evs, ok, perr := ParseCloudflareEvent(rawOne)
				if perr != nil {
					return nil, false, perr
				}
				if ok {
					out = append(out, evs...)
				}
			}
			return out, len(out) > 0, nil
		}
		return nil, false, fmt.Errorf("%w: %v", ErrInvalidCloudflareEvent, err)
	}
	return cloudflareEventToEvents(ev)
}

func cloudflareEventToEvents(ev cloudflareEvent) ([]Event, bool, error) {
	p := ev.Payload
	recipient := ev.Recipient
	messageID := ev.MessageID
	eventID := ev.EventID
	if p != nil {
		if p.Recipient != "" {
			recipient = p.Recipient
		}
		if p.MessageID != "" {
			messageID = p.MessageID
		}
		if p.EventID != "" {
			eventID = p.EventID
		}
	}
	if recipient == "" {
		recipient = ev.Email
	}
	recipient = strings.ToLower(strings.TrimSpace(recipient))

	kind := strings.ToLower(strings.TrimSpace(ev.Type))
	if kind == "" {
		kind = strings.ToLower(strings.TrimSpace(ev.Event))
	}
	if idx := strings.LastIndex(kind, "."); idx >= 0 {
		kind = kind[idx+1:]
	}

	// Dedupe key preference (the Brevo pattern): the per-event id when
	// Cloudflare sends one, so two distinct events for one message both
	// record; otherwise the message id.
	dedupeID := eventID
	if dedupeID == "" {
		dedupeID = messageID
	}
	data := map[string]any{"provider_message_id": dedupeID}
	if messageID != "" {
		data["cloudflare_message_id"] = messageID
	}
	if eventID != "" {
		data["provider_event_id"] = eventID
	}
	if p != nil {
		if p.Delivery.SMTPResponse != "" {
			data["smtp_response"] = p.Delivery.SMTPResponse
		}
		if p.Delivery.SMTPEnhancedStatusCode != "" {
			data["enhanced_status_code"] = p.Delivery.SMTPEnhancedStatusCode
		}
		if p.Subject != "" {
			data["subject"] = p.Subject
		}
	}
	if ev.Metadata.EventTimestamp != "" {
		data["timestamp"] = ev.Metadata.EventTimestamp
	}
	// Correlation: the provider message id is primary. A forwarder that
	// surfaces the X-Herald-Email-Id custom header herald sent is the
	// fallback, parsed tolerantly below.
	emailID := ""
	if p != nil {
		for k, v := range p.Headers {
			if strings.EqualFold(k, "X-Herald-Email-Id") && strings.HasPrefix(v, "em_") {
				emailID = v
				break
			}
		}
	}

	base := func() Event {
		return Event{
			Recipient: recipient, EmailID: emailID, Provider: "cloudflare",
			ProviderMessageID: messageID, Data: data,
		}
	}
	diagnostic := ""
	if p != nil {
		diagnostic = strings.Join([]string{
			p.Bounce.Reason, p.Delivery.SMTPResponse, p.Delivery.SMTPEnhancedStatusCode,
			p.Failure.Reason, p.Rejection.Detail, p.Rejection.Reason,
		}, " ")
	}
	switch kind {
	case "delivered":
		e := base()
		e.Kind = "delivered"
		e.Detail = "The provider confirmed delivery"
		return []Event{e}, true, nil
	case "deferred":
		e := base()
		e.Kind = "delayed"
		e.Detail = "The provider reported a deferred delivery"
		return []Event{e}, true, nil
	case "bounced":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyCloudflareBounce(p, diagnostic, ClassUnknown)
		e.Detail = "The provider reported a bounce"
		return []Event{e}, true, nil
	case "failed":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyCloudflareBounce(p, diagnostic, ClassUnknown)
		e.Detail = "The provider reported a failed delivery"
		return []Event{e}, true, nil
	case "rejected":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyCloudflareBounce(p, diagnostic, ClassUnknown)
		e.Detail = "The provider reported a rejected delivery"
		return []Event{e}, true, nil
	case "complained", "complaint", "spam":
		e := base()
		e.Kind = "complained"
		e.Detail = "The provider reported a spam complaint"
		return []Event{e}, true, nil
	case "opened", "open":
		e := base()
		e.Kind = "opened"
		e.Detail = "The provider reported an open"
		return []Event{e}, true, nil
	case "clicked", "click":
		e := base()
		e.Kind = "clicked"
		e.Detail = "The provider reported a click"
		if p != nil && p.Link != "" {
			data["original_link"] = p.Link
			data["url"] = p.Link
		} else if p != nil && p.URL != "" {
			data["original_link"] = p.URL
			data["url"] = p.URL
		}
		return []Event{e}, true, nil
	}
	return nil, false, nil
}

func classifyCloudflareBounce(p *cloudflarePayload, diagnostic string, fallback Class) Class {
	if c := ClassifyDiagnostic(diagnostic); c != ClassUnknown {
		return c
	}
	if p == nil {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(p.Bounce.Type)) {
	case "hard":
		return ClassHard
	case "soft":
		return ClassSoft
	case "block", "blocked":
		return ClassBlock
	}
	switch strings.ToLower(strings.TrimSpace(p.Bounce.Classification)) {
	case "permanent_failure":
		return ClassHard
	case "temporary_failure":
		return ClassSoft
	}
	if strings.EqualFold(strings.TrimSpace(p.Rejection.Reason), "suppressed") {
		return ClassBlock
	}
	return fallback
}

// HandleCloudflare applies one Cloudflare webhook payload for one
// provider row's project, mirroring HandleBrevo/HandlePostmark:
// unknown mail, other projects and already-applied events under the
// same Cloudflare event id (else message id) are ignored.
func (s *Service) HandleCloudflare(ctx context.Context, projectID string, raw []byte) (string, error) {
	events, ok, err := ParseCloudflareEvent(raw)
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
