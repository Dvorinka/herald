package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrInvalidEvent marks a webhook payload that is not JSON herald can
// parse; callers answer 400 so the sender does not retry malformed input.
var ErrInvalidEvent = errors.New("postmark event is not valid JSON")

// postmarkEvent is the subset of a Postmark delivery webhook payload
// herald acts on. Shapes are Postmark's documented RecordType payloads:
// Delivery, Bounce, SpamComplaint, Open and Click each carry MessageID,
// Recipient and Tag (herald sends its email id as the Tag).
type postmarkEvent struct {
	RecordType    string `json:"RecordType"`
	MessageID     string `json:"MessageID"`
	Recipient     string `json:"Recipient"`
	Tag           string `json:"Tag"`
	Type          string `json:"Type"`
	TypeCode      int    `json:"TypeCode"`
	Details       string `json:"Details"`
	Description   string `json:"Description"`
	DeliveredAt   string `json:"DeliveredAt"`
	OpenedAt      string `json:"OpenedAt"`
	ClickedAt     string `json:"ClickedAt"`
	BounceTime    string `json:"BounceTime"`
	OriginalLink  string `json:"OriginalLink"`
	ClickedLink   string `json:"ClickedLink"`
	UserAgent     string `json:"UserAgent"`
	OS            string `json:"OS"`
	Client        string `json:"Client"`
	MessageStream string `json:"MessageStream"`
}

// ParsePostmarkEvent turns one Postmark webhook payload into the same
// normalized events the SES path produces. ok is false for record types
// herald does not track.
func ParsePostmarkEvent(raw []byte) ([]Event, bool, error) {
	var ev postmarkEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrInvalidEvent, err)
	}
	recipient := strings.ToLower(strings.TrimSpace(ev.Recipient))
	data := map[string]any{"provider_message_id": ev.MessageID}
	for k, v := range map[string]string{
		"tag": ev.Tag, "message_stream": ev.MessageStream,
	} {
		if v != "" {
			data[k] = v
		}
	}
	base := func() Event {
		return Event{
			Recipient: recipient, EmailID: ev.Tag, Provider: "postmark",
			ProviderMessageID: ev.MessageID, Data: data,
		}
	}
	switch ev.RecordType {
	case "Delivery":
		e := base()
		e.Kind = "delivered"
		e.Detail = "The provider confirmed delivery"
		if ev.DeliveredAt != "" {
			data["delivered_at"] = ev.DeliveredAt
		}
		return []Event{e}, true, nil
	case "Bounce":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyPostmarkBounce(ev)
		e.Detail = "The provider reported a bounce"
		data["bounce_type"] = ev.Type
		if ev.TypeCode != 0 {
			data["bounce_type_code"] = ev.TypeCode
		}
		if ev.Details != "" {
			data["diagnostic"] = ev.Details
		}
		if ev.Description != "" {
			data["description"] = ev.Description
		}
		if ev.BounceTime != "" {
			data["timestamp"] = ev.BounceTime
		}
		return []Event{e}, true, nil
	case "SpamComplaint":
		e := base()
		e.Kind = "complained"
		e.Detail = "The provider reported a spam complaint"
		return []Event{e}, true, nil
	case "Open":
		e := base()
		e.Kind = "opened"
		e.Detail = "The provider reported an open"
		if ev.OpenedAt != "" {
			data["opened_at"] = ev.OpenedAt
		}
		if ev.UserAgent != "" {
			data["user_agent"] = ev.UserAgent
		}
		if ev.OS != "" {
			data["os"] = ev.OS
		}
		if ev.Client != "" {
			data["client"] = ev.Client
		}
		MarkProviderMachine(data, ev.UserAgent, nil)
		return []Event{e}, true, nil
	case "Click":
		e := base()
		e.Kind = "clicked"
		e.Detail = "The provider reported a click"
		if ev.ClickedAt != "" {
			data["clicked_at"] = ev.ClickedAt
		}
		if ev.OriginalLink != "" {
			data["original_link"] = ev.OriginalLink
			data["url"] = ev.OriginalLink
		}
		if ev.ClickedLink != "" {
			data["clicked_link"] = ev.ClickedLink
		}
		if ev.UserAgent != "" {
			data["user_agent"] = ev.UserAgent
		}
		MarkProviderMachine(data, ev.UserAgent, nil)
		return []Event{e}, true, nil
	}
	return nil, false, nil
}

func classifyPostmarkBounce(ev postmarkEvent) Class {
	if c := ClassifyDiagnostic(ev.Details + " " + ev.Description); c != ClassUnknown {
		return c
	}
	joined := strings.ToLower(ev.Type)
	switch {
	case strings.Contains(joined, "block"):
		return ClassBlock
	case strings.Contains(joined, "hard"):
		return ClassHard
	case strings.Contains(joined, "soft"), strings.Contains(joined, "transient"):
		return ClassSoft
	}
	return ClassUnknown
}

// HandlePostmark applies one Postmark webhook payload for one provider
// row's project. Reports for mail herald never sent, for another project,
// or already applied under the same Postmark MessageID are ignored, so a
// Postmark retry never stores a second event or a second suppression.
func (s *Service) HandlePostmark(ctx context.Context, projectID string, raw []byte) (string, error) {
	events, ok, err := ParsePostmarkEvent(raw)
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
		if ev.ProviderMessageID != "" {
			seen, err := s.store.DeliveryEventExists(ctx, e.ID, ev.Kind, ev.ProviderMessageID)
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
