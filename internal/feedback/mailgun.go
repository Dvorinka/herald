package feedback

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrMailgunAuth marks a Mailgun webhook whose signature does not
// verify against the provider row's signing key. Callers answer 401 so
// Mailgun does not retry unauthenticated input.
var ErrMailgunAuth = errors.New("mailgun webhook signature verification failed")

// VerifyMailgunSignature checks a Mailgun webhook signature: the hex
// HMAC-SHA256 of timestamp+token keyed with the endpoint signing key.
// No freshness window is enforced (Mailgun retries can arrive long
// after the timestamp; replays of one event are deduped by event id in
// HandleMailgun).
func VerifyMailgunSignature(raw []byte, signingKey string) error {
	var env struct {
		Signature struct {
			Timestamp string `json:"timestamp"`
			Token     string `json:"token"`
			Signature string `json:"signature"`
		} `json:"signature"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%w: %v", ErrMailgunAuth, err)
	}
	sig := env.Signature
	if sig.Timestamp == "" || sig.Token == "" || sig.Signature == "" {
		return fmt.Errorf("%w: signature block is incomplete", ErrMailgunAuth)
	}
	mac := hmac.New(sha256.New, []byte(signingKey))
	mac.Write([]byte(sig.Timestamp + sig.Token))
	expected := hex.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(strings.ToLower(sig.Signature))) != 1 {
		return fmt.Errorf("%w: signature mismatch", ErrMailgunAuth)
	}
	return nil
}

// mailgunEvent is the subset of a Mailgun webhook payload (v2 JSON,
// "event-data") herald acts on. Shapes follow Mailgun's documented
// event payloads: every event carries id, event, recipient, tags and
// message.headers; failed adds severity, reason and delivery-status;
// clicked adds click.url.
type mailgunEvent struct {
	Signature struct {
		Timestamp string `json:"timestamp"`
		Token     string `json:"token"`
		Signature string `json:"signature"`
	} `json:"signature"`
	EventData struct {
		ID             string   `json:"id"`
		Event          string   `json:"event"`
		Timestamp      float64  `json:"timestamp"`
		Recipient      string   `json:"recipient"`
		Domain         string   `json:"domain"`
		Tags           []string `json:"tags"`
		Severity       string   `json:"severity"`
		Reason         string   `json:"reason"`
		Error          string   `json:"error"`
		DeliveryStatus struct {
			Code        int    `json:"code"`
			Description string `json:"description"`
			Message     string `json:"message"`
		} `json:"delivery-status"`
		Message struct {
			Headers map[string]string `json:"headers"`
		} `json:"message"`
		Click struct {
			URL       string `json:"url"`
			IPAddress string `json:"ip"`
			UserAgent string `json:"user-agent"`
		} `json:"click"`
		ClientIP   string `json:"client-ip"`
		UserAgent  string `json:"user-agent"`
		ClientOS   string `json:"client-os"`
		ClientName string `json:"client-name"`
		ClientInfo struct {
			Bot        any    `json:"bot"`
			UserAgent  string `json:"user-agent"`
			ClientOS   string `json:"client-os"`
			ClientName string `json:"client-name"`
			ClientIP   string `json:"client-ip"`
		} `json:"client-info"`
		UserVariables map[string]any `json:"user-variables"`
	} `json:"event-data"`
}

// ParseMailgunEvent turns one Mailgun webhook payload into the same
// normalized events the SES/Postmark paths produce. ok is false for
// event types herald does not apply: "unsubscribed" carries no topic,
// so applying it would over-block transactional mail (ROADMAP §4.7:
// unsubscribes block marketing topics only), and herald's own
// unsubscribe endpoints own that state.
func ParseMailgunEvent(raw []byte) ([]Event, bool, error) {
	var ev mailgunEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrInvalidEvent, err)
	}
	d := ev.EventData
	recipient := strings.ToLower(strings.TrimSpace(d.Recipient))
	messageID := mailgunMessageID(d.Message.Headers)
	data := map[string]any{}
	// provider_message_id carries the Mailgun event id: it is unique
	// per event, so HandleMailgun dedupes a Mailgun retry by it (the
	// DeliveryEventExists field), while the message's own id stays
	// available for correlation fallback below.
	if d.ID != "" {
		data["provider_message_id"] = d.ID
		data["provider_event_id"] = d.ID
	} else if messageID != "" {
		data["provider_message_id"] = messageID
	}
	if messageID != "" {
		data["mailgun_message_id"] = messageID
	}
	if d.Domain != "" {
		data["domain"] = d.Domain
	}
	if len(d.Tags) > 0 {
		data["tags"] = d.Tags
	}
	if d.Timestamp != 0 {
		data["timestamp"] = d.Timestamp
	}
	emailID := mailgunEmailID(d.Tags, d.UserVariables)
	if emailID != "" {
		data["tag"] = emailID
	}
	base := func() Event {
		return Event{
			Recipient: recipient, EmailID: emailID, Provider: "mailgun",
			ProviderMessageID: messageID, Data: data,
		}
	}
	switch d.Event {
	case "delivered":
		e := base()
		e.Kind = "delivered"
		e.Detail = "The provider confirmed delivery"
		return []Event{e}, true, nil
	case "failed":
		severity := strings.ToLower(strings.TrimSpace(d.Severity))
		diag := strings.TrimSpace(d.DeliveryStatus.Message + " " + d.DeliveryStatus.Description + " " + d.Reason + " " + d.Error)
		if d.DeliveryStatus.Message != "" {
			data["diagnostic"] = d.DeliveryStatus.Message
		}
		if d.DeliveryStatus.Description != "" {
			data["description"] = d.DeliveryStatus.Description
		}
		if d.DeliveryStatus.Code != 0 {
			data["smtp_code"] = d.DeliveryStatus.Code
		}
		if severity != "" {
			data["severity"] = severity
		}
		if d.Reason != "" {
			data["reason"] = d.Reason
		}
		// Temporary failures are Mailgun still retrying: email.delayed
		// (provider-side soft failure), never a bounce. A final
		// permanent failure arrives as its own event and bounces.
		if severity == "temporary" || (severity == "" && d.DeliveryStatus.Code >= 400 && d.DeliveryStatus.Code < 500) {
			e := base()
			e.Kind = "delayed"
			e.Detail = "The provider reported a temporary failure and is still retrying"
			return []Event{e}, true, nil
		}
		e := base()
		e.Kind = "bounced"
		e.Class = classifyMailgunBounce(severity, d.DeliveryStatus.Code, diag)
		e.Detail = "The provider reported a bounce"
		return []Event{e}, true, nil
	case "complained":
		e := base()
		e.Kind = "complained"
		e.Detail = "The provider reported a spam complaint"
		return []Event{e}, true, nil
	case "opened":
		e := base()
		e.Kind = "opened"
		e.Detail = "The provider reported an open"
		ua := firstNonEmpty(d.UserAgent, d.ClientInfo.UserAgent)
		putIfSet(data, "user_agent", ua)
		putIfSet(data, "client_os", firstNonEmpty(d.ClientOS, d.ClientInfo.ClientOS))
		putIfSet(data, "client_name", firstNonEmpty(d.ClientName, d.ClientInfo.ClientName))
		putIfSet(data, "client_ip", firstNonEmpty(d.ClientIP, d.ClientInfo.ClientIP))
		MarkProviderMachine(data, ua, d.ClientInfo.Bot)
		return []Event{e}, true, nil
	case "clicked":
		e := base()
		e.Kind = "clicked"
		e.Detail = "The provider reported a click"
		url := d.Click.URL
		if url != "" {
			data["original_link"] = url
			data["url"] = url
		}
		ua := firstNonEmpty(d.Click.UserAgent, d.UserAgent, d.ClientInfo.UserAgent)
		putIfSet(data, "user_agent", ua)
		putIfSet(data, "client_ip", firstNonEmpty(d.Click.IPAddress, d.ClientIP, d.ClientInfo.ClientIP))
		putIfSet(data, "client_os", firstNonEmpty(d.ClientOS, d.ClientInfo.ClientOS))
		putIfSet(data, "client_name", firstNonEmpty(d.ClientName, d.ClientInfo.ClientName))
		MarkProviderMachine(data, ua, d.ClientInfo.Bot)
		return []Event{e}, true, nil
	}
	return nil, false, nil
}

func putIfSet(data map[string]any, key, value string) {
	if value != "" {
		data[key] = value
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// mailgunEmailID picks the herald email id correlation carries: the
// herald_email_id user variable (set as v:herald_email_id at send)
// first, then the first em_-prefixed o:tag, then any first tag.
func mailgunEmailID(tags []string, vars map[string]any) string {
	if vars != nil {
		if v, ok := vars["herald_email_id"].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	for _, tag := range tags {
		if strings.HasPrefix(tag, "em_") {
			return tag
		}
	}
	if len(tags) > 0 {
		return tags[0]
	}
	return ""
}

// mailgunMessageID reads the RFC Message-ID Mailgun put on the
// message, case-insensitively, normalized to the bare id the adapter
// stores from the send response (angle brackets trimmed both sides).
func mailgunMessageID(headers map[string]string) string {
	for k, v := range headers {
		if strings.EqualFold(k, "Message-ID") {
			id := strings.TrimSpace(v)
			id = strings.TrimSuffix(strings.TrimPrefix(id, "<"), ">")
			return strings.TrimSpace(id)
		}
	}
	return ""
}

func classifyMailgunBounce(severity string, code int, diag string) Class {
	if c := ClassifyEnhanced(extractEnhanced(diag)); c != ClassUnknown {
		return c
	}
	if strings.Contains(strings.ToLower(diag), "block") {
		return ClassBlock
	}
	if code >= 500 {
		return ClassHard
	}
	if code >= 400 && code < 500 {
		return ClassSoft
	}
	if c := ClassifyDiagnostic(diag); c != ClassUnknown {
		return c
	}
	if strings.EqualFold(severity, "permanent") {
		return ClassHard
	}
	return ClassUnknown
}

// HandleMailgun applies one Mailgun webhook payload for one provider
// row's project. Reports for mail herald never sent, for another
// project, or already applied under the same Mailgun event id are
// ignored, so a Mailgun retry never stores a second event or a second
// suppression.
func (s *Service) HandleMailgun(ctx context.Context, projectID string, raw []byte) (string, error) {
	events, ok, err := ParseMailgunEvent(raw)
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
