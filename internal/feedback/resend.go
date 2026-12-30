package feedback

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrInvalidResendEvent marks a payload that is not JSON herald can
// parse as a Resend event; callers answer 400 so the sender does not
// retry malformed input.
var ErrInvalidResendEvent = errors.New("resend event is not valid JSON")

// ErrResendAuth marks a Resend webhook whose Svix signature does not
// verify against the provider row's signing key (or whose timestamp
// falls outside the tolerance window). Callers answer 401.
var ErrResendAuth = errors.New("resend webhook signature verification failed")

// svixTolerance is the Standard Webhooks / Svix freshness window:
// signatures whose timestamp differs from now by more than this are
// rejected, replayed or not.
const svixTolerance = 5 * time.Minute

// VerifySvixSignature checks one Resend (Svix) webhook delivery: the
// base64 HMAC-SHA256, keyed with the endpoint signing secret, of
// "{svix-id}.{svix-timestamp}.{body}". The stored signing key is the
// `whsec_…` secret Resend issues (the prefix is optional here; the
// remainder is base64, and a key that does not base64-decode is used
// as raw bytes). The svix-signature header may carry several
// space-separated "v1,<signature>" entries (key rotation); any one
// constant-time match passes. The timestamp must sit within
// svixTolerance of now.
func VerifySvixSignature(h http.Header, body []byte, signingKey string, now time.Time) error {
	id := h.Get("svix-id")
	ts := h.Get("svix-timestamp")
	sigHeader := h.Get("svix-signature")
	if id == "" || ts == "" || sigHeader == "" {
		return fmt.Errorf("%w: svix headers are incomplete", ErrResendAuth)
	}
	stamp, err := strconv.ParseInt(strings.TrimSpace(ts), 10, 64)
	if err != nil {
		return fmt.Errorf("%w: svix timestamp is not a unix time", ErrResendAuth)
	}
	if delta := now.Sub(time.Unix(stamp, 0)); delta > svixTolerance || delta < -svixTolerance {
		return fmt.Errorf("%w: svix timestamp is outside the tolerance window", ErrResendAuth)
	}
	key := svixKey(signingKey)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + ts + "."))
	mac.Write(body)
	expected := mac.Sum(nil)
	for _, entry := range strings.Fields(sigHeader) {
		sigB64, ok := strings.CutPrefix(entry, "v1,")
		if !ok {
			continue
		}
		got, err := base64.StdEncoding.DecodeString(sigB64)
		if err != nil {
			got, err = base64.RawStdEncoding.DecodeString(sigB64)
			if err != nil {
				continue
			}
		}
		if hmac.Equal(got, expected) {
			return nil
		}
	}
	return fmt.Errorf("%w: signature mismatch", ErrResendAuth)
}

func svixKey(signingKey string) []byte {
	raw := strings.TrimSpace(signingKey)
	raw = strings.TrimPrefix(raw, "whsec_")
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil {
		return decoded
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(raw); err == nil {
		return decoded
	}
	return []byte(raw)
}

// resendEvent is the subset of a Resend webhook payload herald acts
// on. Resend events carry `type` (email.delivered, email.bounced,
// email.complained, email.delivery_delayed, email.opened,
// email.clicked, ...) and a `data` object with the Resend email id,
// the recipients, and the tags sent on the send — including the
// herald_email_id tag carrying herald's email id. Bounced adds
// data.bounce, clicked data.click, opened data.open. Field shapes are
// parsed tolerantly; unknown or extra fields are ignored.
type resendEvent struct {
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Data      struct {
		EmailID   string   `json:"email_id"`
		From      string   `json:"from"`
		To        []string `json:"to"`
		Subject   string   `json:"subject"`
		CreatedAt string   `json:"created_at"`
		Tags      []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"tags"`
		Bounce struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"bounce"`
		Click struct {
			Link      string `json:"link"`
			Timestamp string `json:"timestamp"`
			IPAddress string `json:"ipAddress"`
			UserAgent string `json:"userAgent"`
		} `json:"click"`
		Open struct {
			Timestamp string `json:"timestamp"`
			IPAddress string `json:"ipAddress"`
			UserAgent string `json:"userAgent"`
		} `json:"open"`
	} `json:"data"`
}

// resendEmailID picks the herald email id a Resend event correlates
// by: the herald_email_id tag sent on the send first, then any
// em_-prefixed tag value.
func resendEmailID(tags []struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}) string {
	for _, t := range tags {
		if t.Name == "herald_email_id" && strings.TrimSpace(t.Value) != "" {
			return strings.TrimSpace(t.Value)
		}
	}
	for _, t := range tags {
		if strings.HasPrefix(t.Value, "em_") {
			return t.Value
		}
	}
	return ""
}

// ParseResendEvent turns one Resend webhook payload into the same
// normalized events the SES/Postmark paths produce. svixID is the
// delivery's svix-id header: it is the dedupe key (a Resend retry of
// one delivery carries the same svix-id), carried as
// provider_message_id the way Mailgun carries its per-event id, with
// Resend's email id kept beside it for the provider-message-id
// correlation fallback. ok is false for event types herald does not
// apply (email.sent already recorded at handoff, email.received is
// inbound mail, ...).
func ParseResendEvent(raw []byte, svixID string) ([]Event, bool, error) {
	var ev resendEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrInvalidResendEvent, err)
	}
	d := ev.Data
	recipient := ""
	if len(d.To) > 0 {
		recipient = strings.ToLower(strings.TrimSpace(d.To[0]))
	}
	emailID := resendEmailID(d.Tags)
	// Dedupe key preference: the per-delivery svix-id when present, so
	// two distinct opens of one message both record and a retry of
	// one delivery applies once (the Mailgun pattern); otherwise
	// Resend's email id, the id the send response returned.
	dedupeID := strings.TrimSpace(svixID)
	if dedupeID == "" {
		dedupeID = d.EmailID
	}
	data := map[string]any{"provider_message_id": dedupeID}
	if strings.TrimSpace(svixID) != "" {
		data["provider_event_id"] = strings.TrimSpace(svixID)
		data["svix_id"] = strings.TrimSpace(svixID)
	}
	if d.EmailID != "" {
		data["resend_email_id"] = d.EmailID
	}
	if len(d.Tags) > 0 {
		tags := make([]map[string]any, 0, len(d.Tags))
		for _, t := range d.Tags {
			tags = append(tags, map[string]any{"name": t.Name, "value": t.Value})
		}
		data["tags"] = tags
		if emailID != "" {
			data["tag"] = emailID
		}
	}
	if ev.CreatedAt != "" {
		data["timestamp"] = ev.CreatedAt
	}
	base := func() Event {
		return Event{
			Recipient: recipient, EmailID: emailID, Provider: "resend",
			ProviderMessageID: d.EmailID, Data: data,
		}
	}
	switch strings.TrimSpace(ev.Type) {
	case "email.delivered":
		e := base()
		e.Kind = "delivered"
		e.Detail = "The provider confirmed delivery"
		return []Event{e}, true, nil
	case "email.bounced":
		e := base()
		e.Kind = "bounced"
		e.Class = classifyResendBounce(d.Bounce.Type, d.Bounce.Message)
		e.Detail = "The provider reported a bounce"
		if d.Bounce.Type != "" {
			data["bounce_type"] = d.Bounce.Type
		}
		if d.Bounce.Message != "" {
			data["diagnostic"] = d.Bounce.Message
		}
		return []Event{e}, true, nil
	case "email.complained":
		e := base()
		e.Kind = "complained"
		e.Detail = "The provider reported a spam complaint"
		return []Event{e}, true, nil
	case "email.delivery_delayed":
		e := base()
		e.Kind = "delayed"
		e.Detail = "The provider reported a delivery delay"
		return []Event{e}, true, nil
	case "email.opened":
		e := base()
		e.Kind = "opened"
		e.Detail = "The provider reported an open"
		putIfSet(data, "timestamp", d.Open.Timestamp)
		putIfSet(data, "client_ip", d.Open.IPAddress)
		putIfSet(data, "user_agent", d.Open.UserAgent)
		MarkProviderMachine(data, d.Open.UserAgent, nil)
		return []Event{e}, true, nil
	case "email.clicked":
		e := base()
		e.Kind = "clicked"
		e.Detail = "The provider reported a click"
		if d.Click.Link != "" {
			data["original_link"] = d.Click.Link
			data["url"] = d.Click.Link
		}
		putIfSet(data, "timestamp", d.Click.Timestamp)
		putIfSet(data, "client_ip", d.Click.IPAddress)
		putIfSet(data, "user_agent", d.Click.UserAgent)
		MarkProviderMachine(data, d.Click.UserAgent, nil)
		return []Event{e}, true, nil
	}
	return nil, false, nil
}

func classifyResendBounce(bounceType, message string) Class {
	if c := ClassifyDiagnostic(message); c != ClassUnknown {
		return c
	}
	joined := strings.ToLower(strings.TrimSpace(bounceType + " " + message))
	switch {
	case strings.Contains(joined, "block"):
		return ClassBlock
	case strings.Contains(joined, "transient"), strings.Contains(joined, "temporary"), strings.Contains(joined, "soft"):
		return ClassSoft
	case strings.Contains(joined, "permanent"), strings.Contains(joined, "hard"):
		return ClassHard
	}
	// email.bounced is terminal at Resend — delays surface separately
	// as email.delivery_delayed — so an unclassified bounce is a
	// final recipient failure, suppressed like the other hard-bounce
	// event names (Brevo's hard_bounce precedent).
	return ClassHard
}

// HandleResend applies one Resend webhook payload for one provider
// row's project, mirroring HandleMailgun: unknown mail, other
// projects and already-applied deliveries under the same svix-id are
// ignored, so a Resend retry never stores a second event or a second
// suppression.
func (s *Service) HandleResend(ctx context.Context, projectID, svixID string, raw []byte) (string, error) {
	events, ok, err := ParseResendEvent(raw, svixID)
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
