package feedback

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

// ErrSendGridAuth marks a SendGrid Event Webhook request whose ECDSA
// signature does not verify against the provider row's configured
// public key. Callers answer 401 so SendGrid does not retry
// unauthenticated input.
var ErrSendGridAuth = errors.New("sendgrid webhook signature verification failed")

// ParseSendGridPublicKey reads a SendGrid Event Webhook public key:
// either the base64 DER (SPKI) blob SendGrid shows in its settings, or
// a PEM "PUBLIC KEY" block. Only ECDSA P-256 keys are accepted, the
// curve SendGrid signs with.
func ParseSendGridPublicKey(encoded string) (*ecdsa.PublicKey, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: no public key configured", ErrSendGridAuth)
	}
	var der []byte
	if block, _ := pem.Decode([]byte(trimmed)); block != nil {
		der = block.Bytes
	} else {
		decoded, err := base64.StdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%w: public key is not base64 DER or PEM: %v", ErrSendGridAuth, err)
		}
		der = decoded
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("%w: parse public key: %v", ErrSendGridAuth, err)
	}
	pub, ok := key.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: public key is not an ECDSA P-256 key", ErrSendGridAuth)
	}
	return pub, nil
}

type ecdsaSignature struct {
	R, S *big.Int
}

// VerifySendGridSignature checks a SendGrid Event Webhook signature:
// base64 ECDSA (P-256, SHA-256) over timestamp+body, verified against
// the configured public key. Both the ASN.1 DER encoding SendGrid
// sends and a raw r||s encoding are accepted. No freshness window is
// enforced (SendGrid retries can arrive long after the timestamp;
// replays of one event are deduped by sg_event_id in HandleSendGrid).
func VerifySendGridSignature(raw []byte, timestamp, signature, publicKey string) error {
	if strings.TrimSpace(timestamp) == "" || strings.TrimSpace(signature) == "" {
		return fmt.Errorf("%w: signature headers are incomplete", ErrSendGridAuth)
	}
	pub, err := ParseSendGridPublicKey(publicKey)
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil {
		return fmt.Errorf("%w: signature is not base64: %v", ErrSendGridAuth, err)
	}
	digest := sha256.Sum256([]byte(timestamp + string(raw)))
	var parsed ecdsaSignature
	if _, err := asn1.Unmarshal(sig, &parsed); err == nil && parsed.R != nil && parsed.S != nil {
		if ecdsa.Verify(pub, digest[:], parsed.R, parsed.S) {
			return nil
		}
		return fmt.Errorf("%w: signature mismatch", ErrSendGridAuth)
	}
	// Raw r||s fallback (64 bytes for P-256).
	if len(sig) == 64 {
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		if ecdsa.Verify(pub, digest[:], r, s) {
			return nil
		}
	}
	return fmt.Errorf("%w: signature mismatch", ErrSendGridAuth)
}

// sendgridEvent is the subset of one SendGrid Event Webhook object
// herald acts on. SendGrid posts a JSON array per request; every
// object carries event, email, timestamp, sg_event_id, sg_message_id
// and (when herald set it) custom_args.herald_email_id. Bounce adds
// status and reason; click adds url.
type sendgridEvent struct {
	Event         string            `json:"event"`
	Email         string            `json:"email"`
	Timestamp     int64             `json:"timestamp"`
	SGEventID     string            `json:"sg_event_id"`
	SGMessageID   string            `json:"sg_message_id"`
	Category      string            `json:"category"`
	Categories    []string          `json:"categories"`
	CustomArgs    map[string]string `json:"custom_args"`
	Status        string            `json:"status"`
	Reason        string            `json:"reason"`
	Type          string            `json:"type"`
	URL           string            `json:"url"`
	UserAgent     string            `json:"useragent"`
	IP            string            `json:"ip"`
	SGMachineOpen any               `json:"sg_machine_open"`
}

// ParseSendGridEvents turns one SendGrid Event Webhook body (a JSON
// array of event objects) into the same normalized events the
// SES/Postmark paths produce. ok is false when no object in the batch
// maps to a herald event: "processed" is SendGrid accepting the mail,
// and unsubscribe_request/group_unsubscribe/group_resubscribe carry
// no topic, so applying them would over-block transactional mail
// (ROADMAP §4.7: unsubscribes block marketing topics only) — herald's
// own unsubscribe endpoints own that state.
func ParseSendGridEvents(raw []byte) ([]Event, bool, error) {
	var batch []sendgridEvent
	if err := json.Unmarshal(raw, &batch); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrInvalidEvent, err)
	}
	var out []Event
	for _, ev := range batch {
		if mapped, ok := normalizeSendGridEvent(ev); ok {
			out = append(out, mapped)
		}
	}
	return out, len(out) > 0, nil
}

func normalizeSendGridEvent(ev sendgridEvent) (Event, bool) {
	recipient := strings.ToLower(strings.TrimSpace(ev.Email))
	emailID := ""
	if ev.CustomArgs != nil {
		emailID = strings.TrimSpace(ev.CustomArgs["herald_email_id"])
	}
	// provider_message_id in Data carries the SendGrid dedupe key:
	// sg_event_id is unique per event object, so a SendGrid retry of
	// the whole batch dedupes by it (the DeliveryEventExists field).
	// Without one, the message/event/timestamp/recipient composite
	// below is the best available identity. The message's own id
	// stays in ProviderMessageID for correlation fallback.
	dedupeID := strings.TrimSpace(ev.SGEventID)
	if dedupeID == "" {
		dedupeID = fmt.Sprintf("%s:%s:%d:%s", strings.TrimSpace(ev.SGMessageID), ev.Event, ev.Timestamp, recipient)
	}
	data := map[string]any{
		"provider_message_id": dedupeID,
	}
	if ev.SGEventID != "" {
		data["provider_event_id"] = ev.SGEventID
	}
	if ev.SGMessageID != "" {
		data["sg_message_id"] = ev.SGMessageID
	}
	if ev.Category != "" {
		data["category"] = ev.Category
	}
	if len(ev.Categories) > 0 {
		data["categories"] = ev.Categories
	}
	if ev.Timestamp != 0 {
		data["timestamp"] = ev.Timestamp
	}
	base := func() Event {
		return Event{
			Recipient: recipient, EmailID: emailID, Provider: "sendgrid",
			ProviderMessageID: strings.TrimSpace(ev.SGMessageID), Data: data,
		}
	}
	reason := strings.TrimSpace(ev.Reason)
	status := strings.TrimSpace(ev.Status)
	switch ev.Event {
	case "delivered":
		e := base()
		e.Kind = "delivered"
		e.Detail = "The provider confirmed delivery"
		return e, true
	case "deferred":
		e := base()
		e.Kind = "delayed"
		e.Detail = "The provider deferred the message and is still retrying"
		if reason != "" {
			data["diagnostic"] = reason
		}
		if status != "" {
			data["status"] = status
		}
		return e, true
	case "bounce":
		e := base()
		e.Kind = "bounced"
		e.Class = classifySendGridBounce(status, reason)
		e.Detail = "The provider reported a bounce"
		if reason != "" {
			data["diagnostic"] = reason
		}
		if status != "" {
			data["status"] = status
			data["smtp_code"] = status
		}
		if ev.Type != "" {
			data["bounce_type"] = ev.Type
		}
		return e, true
	case "blocked":
		e := base()
		e.Kind = "bounced"
		e.Class = ClassBlock
		e.Detail = "The provider reported the message was blocked"
		if reason != "" {
			data["diagnostic"] = reason
		}
		if status != "" {
			data["status"] = status
		}
		return e, true
	case "dropped":
		lower := strings.ToLower(reason)
		switch {
		case strings.Contains(lower, "spam"):
			e := base()
			e.Kind = "complained"
			e.Detail = "The provider reported a spam complaint"
			if reason != "" {
				data["diagnostic"] = reason
			}
			return e, true
		case strings.Contains(lower, "unsubscrib"):
			// No topic context: herald's own unsubscribe state owns
			// consent, as with Mailgun "unsubscribed".
			return Event{}, false
		}
		e := base()
		e.Kind = "bounced"
		e.Class = classifySendGridBounce(status, reason)
		e.Detail = "The provider dropped the message"
		if reason != "" {
			data["diagnostic"] = reason
		}
		if status != "" {
			data["status"] = status
		}
		return e, true
	case "spamreport":
		e := base()
		e.Kind = "complained"
		e.Detail = "The provider reported a spam complaint"
		return e, true
	case "open":
		e := base()
		e.Kind = "opened"
		e.Detail = "The provider reported an open"
		if ev.UserAgent != "" {
			data["user_agent"] = ev.UserAgent
		}
		if ev.IP != "" {
			data["ip"] = ev.IP
		}
		MarkProviderMachine(data, ev.UserAgent, ev.SGMachineOpen)
		return e, true
	case "click":
		e := base()
		e.Kind = "clicked"
		e.Detail = "The provider reported a click"
		if ev.URL != "" {
			data["original_link"] = ev.URL
			data["url"] = ev.URL
		}
		if ev.UserAgent != "" {
			data["user_agent"] = ev.UserAgent
		}
		if ev.IP != "" {
			data["ip"] = ev.IP
		}
		MarkProviderMachine(data, ev.UserAgent, ev.SGMachineOpen)
		return e, true
	}
	return Event{}, false
}

func classifySendGridBounce(status, reason string) Class {
	if c := ClassifyEnhanced(status); c != ClassUnknown {
		return c
	}
	if c := ClassifyDiagnostic(reason); c != ClassUnknown {
		return c
	}
	lower := strings.ToLower(reason + " " + status)
	if strings.Contains(lower, "block") {
		return ClassBlock
	}
	return ClassUnknown
}

// HandleSendGrid applies one SendGrid Event Webhook body for one
// provider row's project. Reports for mail herald never sent, for
// another project, or already applied under the same SendGrid
// sg_event_id are ignored, so a SendGrid retry never stores a second
// event or a second suppression. Correlation is by the
// herald_email_id custom arg first; without it, sg_message_id is
// matched against the stored provider message id, retrying with any
// ".suffix" SendGrid appended trimmed (webhook message ids can carry
// a filter suffix the X-Message-Id returned at send does not).
func (s *Service) HandleSendGrid(ctx context.Context, projectID string, raw []byte) (string, error) {
	events, ok, err := ParseSendGridEvents(raw)
	if err != nil || !ok {
		return "ignored", err
	}
	for _, ev := range events {
		e, err := s.findEmail(ctx, ev)
		if errors.Is(err, store.ErrNotFound) && ev.EmailID == "" && strings.Contains(ev.ProviderMessageID, ".") {
			retry := ev
			retry.ProviderMessageID = ev.ProviderMessageID[:strings.Index(ev.ProviderMessageID, ".")]
			e, err = s.findEmail(ctx, retry)
		}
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
