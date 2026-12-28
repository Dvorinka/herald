package feedback

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// softBounceWindow is the §4.7 counting window for soft bounces.
const softBounceWindow = 7 * 24 * time.Hour

// ErrAuth marks SNS authentication failures — bad signature or a foreign
// topic. Callers answer 4xx so SNS does not retry them.
var ErrAuth = errors.New("sns authentication failed")

// Event is one normalized delivery report from any channel.
type Event struct {
	Kind              string // delivered | delayed | bounced | complained | opened | clicked
	Class             Class  // bounce class; empty for non-bounce kinds
	Recipient         string // affected address, lowercased when known
	EmailID           string // herald email id when the channel carried it
	Provider          string // provider name for provider-message-id lookups
	ProviderMessageID string
	// MessageID is the RFC 5322 Message-ID header when the channel carried
	// it. It resolves feedback for emails with a caller-supplied Message-ID
	// that does not embed herald's em_... id.
	MessageID string
	Detail    string
	Data      map[string]any
}

type Service struct {
	store            *store.Store
	log              *slog.Logger
	softThreshold    int
	verificationKeys []secret.Key
	bounceDomain     string
}

func NewService(st *store.Store, log *slog.Logger, softThreshold int, secretKey secret.Key, bounceDomain string) *Service {
	if softThreshold <= 0 {
		softThreshold = 3
	}
	return &Service{store: st, log: log, softThreshold: softThreshold, verificationKeys: []secret.Key{secretKey}, bounceDomain: bounceDomain}
}

func (s *Service) findEmail(ctx context.Context, ev Event) (store.Email, error) {
	if ev.EmailID != "" {
		e, err := s.store.EmailByID(ctx, ev.EmailID)
		if err == nil {
			return e, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return store.Email{}, err
		}
	}
	if ev.Provider != "" && ev.ProviderMessageID != "" {
		e, err := s.store.EmailByProviderMessageID(ctx, ev.Provider, ev.ProviderMessageID)
		if err == nil {
			return e, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return store.Email{}, err
		}
		if ev.Provider == "ses" {
			e, err = s.store.EmailByProviderMessageID(ctx, "sesv2", ev.ProviderMessageID)
			if err == nil {
				return e, nil
			}
			if !errors.Is(err, store.ErrNotFound) {
				return store.Email{}, err
			}
		}
	}
	if ev.MessageID != "" {
		return s.store.EmailByMessageIDForRecipient(ctx, "", ev.MessageID, ev.Recipient)
	}
	return store.Email{}, store.ErrNotFound
}

func (s *Service) suppress(ctx context.Context, projectID, typ, address, reason string, notes map[string]any) {
	if address == "" {
		return
	}
	var note *string
	if len(notes) > 0 {
		parts := make([]string, 0, len(notes))
		for k, v := range notes {
			parts = append(parts, fmt.Sprintf("%s=%v", k, v))
		}
		joined := strings.Join(parts, "; ")
		note = &joined
	}
	addr := strings.ToLower(strings.TrimSpace(address))
	if _, err := s.store.CreateSuppression(ctx, projectID, typ, &addr, nil, reason, note); err != nil && !errors.Is(err, store.ErrExists) {
		s.log.ErrorContext(ctx, "create feedback suppression", "error", err, "address", addr)
	}
}

func recipientOnEmail(e store.Email, recipient string) bool {
	for _, r := range e.Recipients {
		if strings.EqualFold(r.Address, strings.TrimSpace(recipient)) {
			return true
		}
	}
	return false
}

func (s *Service) apply(ctx context.Context, e store.Email, ev Event) error {
	data := make(map[string]any, len(ev.Data)+1)
	for k, v := range ev.Data {
		data[k] = v
	}
	if len(e.Tags) > 0 {
		data["tags"] = e.Tags
	}
	_, err := s.store.RecordDelivery(ctx, e.ID, store.DeliveryInput{
		Kind: ev.Kind, Class: string(ev.Class), Recipient: ev.Recipient,
		Detail: ev.Detail, Data: data,
	})
	if err != nil {
		return fmt.Errorf("record delivery: %w", err)
	}
	switch ev.Kind {
	case "complained":
		s.suppress(ctx, e.ProjectID, "complaint", ev.Recipient, "Spam complaint reported by the provider", ev.Data)
	case "bounced":
		switch ev.Class {
		case ClassHard, ClassBlock:
			s.suppress(ctx, e.ProjectID, "bounce", ev.Recipient, "Hard bounce reported by the provider", ev.Data)
		case ClassSoft:
			n, err := s.store.CountRecentBounces(ctx, e.ProjectID, strings.ToLower(ev.Recipient), string(ClassSoft), time.Now().Add(-softBounceWindow))
			if err != nil {
				s.log.ErrorContext(ctx, "count soft bounces", "error", err)
				return nil
			}
			if n >= s.softThreshold {
				s.suppress(ctx, e.ProjectID, "bounce", ev.Recipient, "Repeated soft bounces reported by the provider", ev.Data)
			}
		}
	}
	return nil
}

// Apply records one delivery event on the matched email and enforces the
// §4.7 suppression rules. Reports for mail herald never sent are ignored.
func (s *Service) Apply(ctx context.Context, ev Event) error {
	e, err := s.findEmail(ctx, ev)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if ev.Provider == "ses" && (e.Mode == "test" || ev.Recipient == "" || !recipientOnEmail(e, ev.Recipient)) {
		return nil
	}
	return s.apply(ctx, e, ev)
}

// HandleSNS processes one SNS envelope: signature verification, topic
// allow-listing, subscription confirmation, then event application. client
// must be SSRF-guarded — it fetches the signing certificate and calls the
// SubscribeURL.
func (s *Service) HandleSNS(ctx context.Context, client *http.Client, topicARN string, env SNSEnvelope) (string, error) {
	if err := verifySNSSignature(ctx, client, env); err != nil {
		return "", fmt.Errorf("%w: sns signature: %v", ErrAuth, err)
	}
	if env.TopicARN != topicARN {
		return "", fmt.Errorf("%w: sns topic is not the configured feedback topic", ErrAuth)
	}
	switch env.Type {
	case "SubscriptionConfirmation":
		if err := confirmSubscription(ctx, client, env.SubscribeURL); err != nil {
			return "", err
		}
		return "confirmed", nil
	case "Notification":
		events, ok, err := parseSESEvent(env.Message)
		if err != nil {
			return "", err
		}
		if !ok {
			return "ignored", nil
		}
		for _, ev := range events {
			ev.Provider = "ses"
			if ev.Data == nil {
				ev.Data = map[string]any{}
			}
			ev.Data["sns_message_id"] = env.MessageID
			ev.Data["provider_message_id"] = ev.ProviderMessageID
			if err := s.Apply(ctx, ev); err != nil {
				return "", err
			}
		}
		return "ok", nil
	case "UnsubscribeConfirmation":
		return "ignored", nil
	default:
		return "ignored", nil
	}
}

// ProcessDSN applies recipient results in a delivery-status report only when
// the inbound envelope proves the recipient-bound return path herald used.
// Without that proof a DSN is ordinary stored inbound mail, never feedback.
// ProcessARF applies an RFC 5965 feedback report found in raw mail
// (typically the operator's bounce/feedback mailbox via an inbound
// source): an abuse/fraud/virus report suppresses the original
// recipient as a complaint; an opt-out suppresses them manually.
// Other report types are recorded nowhere beyond the inbound row
// itself. ARF carries no VERP proof, so — unlike DSN processing — no
// email status is flipped; the suppression alone stops future sends
// to the reporter. Non-ARF mail is a no-op.
func (s *Service) ProcessARF(ctx context.Context, projectID string, raw []byte) error {
	rep, ok := ParseARF(raw)
	if !ok {
		return nil
	}
	rcpt := strings.ToLower(strings.TrimSpace(rep.OriginalRcptTo))
	if rcpt == "" {
		return nil
	}
	var typ string
	switch strings.ToLower(strings.TrimSpace(rep.FeedbackType)) {
	case "abuse", "fraud", "virus":
		typ = "complaint"
	case "opt-out", "optout":
		typ = "manual"
	default:
		return nil
	}
	reason := "ARF feedback report (" + rep.FeedbackType + ")"
	_, err := s.store.CreateSuppression(ctx, projectID, typ, &rcpt, nil, reason, nil)
	if err != nil && !errors.Is(err, store.ErrExists) {
		return err
	}
	return nil
}

func (s *Service) WithKeyring(kr *secret.Keyring) *Service {
	s.verificationKeys = kr.VerificationKeys(s.verificationKeys[0])
	return s
}

func (s *Service) ProcessDSN(ctx context.Context, projectID string, envelopeRecipients []string, raw []byte) error {
	if s.bounceDomain == "" {
		return nil
	}
	bounces, ok := DSNBounces(raw)
	if !ok {
		return nil
	}
	for _, b := range bounces {
		if (b.EmailID == "" && b.OriginalMID == "") || b.Recipient == "" {
			continue
		}
		var kind, class, detail string
		switch b.Action {
		case "failed":
			kind = "bounced"
			class = string(ClassifyDiagnostic(b.Diagnostic))
			if c := ClassifyEnhanced(b.Status); c != ClassUnknown {
				class = string(c)
			}
			detail = "A bounce was reported by the receiving server"
		case "delayed":
			kind = "delayed"
			detail = "The receiving server deferred the message"
		default:
			continue
		}
		ev := Event{
			Kind: kind, Class: Class(class), Recipient: b.Recipient,
			EmailID: b.EmailID, MessageID: strings.TrimSpace(b.OriginalMID), Detail: detail,
			Data: map[string]any{"dsn_status": b.Status, "diagnostic": b.Diagnostic, "remote_mta": b.RemoteMTA, "original_message_id": b.OriginalMID},
		}
		mid := "<" + strings.Trim(ev.MessageID, "<>") + ">"
		e, err := s.store.EmailByMessageIDForRecipient(ctx, projectID, mid, ev.Recipient)
		if errors.Is(err, store.ErrNotFound) && b.EmailID != "" {
			// Older relays may rewrite the domain. VERP proof is still mandatory.
			e, err = s.store.EmailByID(ctx, b.EmailID)
		}
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if e.Mode == "test" || e.ProjectID != projectID || !recipientOnEmail(e, b.Recipient) || !slices.ContainsFunc(s.verificationKeys, func(key secret.Key) bool {
			return bounce.Proven(key, e.ProjectID, e.ID, b.Recipient, s.bounceDomain, envelopeRecipients)
		}) {
			continue
		}
		if err := s.apply(ctx, e, ev); err != nil {
			return err
		}
	}
	return nil
}
