// Package webhook delivers signed event copies to operator endpoints.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

type Dispatcher struct {
	store       *store.Store
	log         *slog.Logger
	secretKey   secret.Key
	client      *http.Client
	guard       *netguard.Guard
	interval    time.Duration
	tracer      trace.Tracer
	concurrency int
}

// defaultConcurrency bounds the batch one Dispatcher claims per pass and
// delivers at once. One slow endpoint otherwise head-of-line blocks every
// other project's deliveries behind its 10s HTTP timeout (the §7.4 webhook
// tail: a 200-event burst put p95 at 4.45s with a single sequential
// dispatcher). Claims use SKIP LOCKED; per-endpoint ordering was never
// promised. WithConcurrency(1) claims and delivers one at a time.
const defaultConcurrency = 8

// DispatcherOption customizes a Dispatcher at construction.
type DispatcherOption func(*Dispatcher)

// WithTracerProvider traces each claimed webhook delivery (see
// ProcessOnce). A nil provider leaves the no-op tracer in place, which is
// also the default when no option is passed.
// WithConcurrency bounds how many deliveries Run works on at once.
// Values below 1 are treated as 1.
func WithConcurrency(n int) DispatcherOption {
	return func(d *Dispatcher) {
		if n < 1 {
			n = 1
		}
		d.concurrency = n
	}
}

func WithTracerProvider(tp trace.TracerProvider) DispatcherOption {
	return func(d *Dispatcher) {
		if tp != nil {
			d.tracer = tp.Tracer("herald/webhook")
		}
	}
}

func NewDispatcher(st *store.Store, log *slog.Logger, key secret.Key, guard *netguard.Guard, opts ...DispatcherOption) *Dispatcher {
	if guard == nil {
		guard = netguard.NewDefault()
	}
	d := &Dispatcher{store: st, log: log, secretKey: key, client: guard.HTTPClient(10 * time.Second), guard: guard, interval: time.Second, tracer: trace.NewNoopTracerProvider().Tracer("herald/webhook"), concurrency: defaultConcurrency}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

func (d *Dispatcher) Run(ctx context.Context) {
	d.runLoop(ctx)
}

func (d *Dispatcher) runLoop(ctx context.Context) {
	for {
		for {
			processed, err := d.ProcessOnce(ctx)
			if err != nil {
				d.log.ErrorContext(ctx, "webhook pass", "error", err)
			}
			if !processed || ctx.Err() != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(d.interval):
		}
	}
}

func hmacKey(secret string) ([]byte, error) {
	encoded, ok := strings.CutPrefix(secret, "whsec_")
	key, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil || len(key) != 32 {
		return nil, fmt.Errorf("webhook secret is not a whsec_ base64 32-byte key")
	}
	return key, nil
}

func signature(secret string, id string, timestamp int64, body []byte) (string, error) {
	key, err := hmacKey(secret)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(fmt.Sprintf("%s.%d.", id, timestamp)))
	_, _ = mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (d *Dispatcher) ProcessOnce(ctx context.Context) (bool, error) {
	if err := d.store.DisableOverdueWebhookEndpoints(ctx); err != nil {
		return false, err
	}
	n := d.concurrency
	if n < 1 {
		n = 1
	}
	claimed, err := d.store.ClaimWebhookDeliveries(ctx, n)
	if err != nil || len(claimed) == 0 {
		return len(claimed) > 0, err
	}
	if len(claimed) == 1 {
		return true, d.deliverOne(ctx, claimed[0].Delivery, claimed[0].Endpoint)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	for _, c := range claimed {
		wg.Add(1)
		go func(c store.ClaimedWebhookDelivery) {
			defer wg.Done()
			if err := d.deliverOne(ctx, c.Delivery, c.Endpoint); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}(c)
	}
	wg.Wait()
	return true, errors.Join(errs...)
}

func (d *Dispatcher) deliverOne(ctx context.Context, delivery store.WebhookDelivery, endpoint store.WebhookEndpoint) error {
	// One span per claimed delivery covers enrichment, signing and the
	// POST. The no-op tracer (tracing unconfigured) ends spans that
	// record nothing.
	ctx, span := d.tracer.Start(ctx, "herald.webhook.deliver")
	defer span.End()
	if span.IsRecording() {
		span.SetAttributes(
			attribute.String("herald.delivery_id", delivery.ID),
			attribute.String("herald.endpoint_id", endpoint.ID),
			attribute.String("herald.project_id", delivery.ProjectID),
			attribute.String("herald.event_type", delivery.EventType),
		)
	}
	start := time.Now()
	sec, err := secret.Open(d.secretKey, endpoint.SecretEncrypted)
	secrets := []string{string(sec)}
	if err == nil {
		for _, rotated := range endpoint.PreviousSecrets {
			if !start.Before(rotated.ExpiresAt) || bytes.Equal(rotated.SecretEncrypted, endpoint.SecretEncrypted) {
				continue
			}
			previous, openErr := secret.Open(d.secretKey, rotated.SecretEncrypted)
			if openErr != nil {
				d.log.WarnContext(ctx, "skipping undecryptable rotated webhook secret", "endpoint_id", endpoint.ID, "delivery_id", delivery.ID, "error", openErr)
				continue
			}
			secrets = append(secrets, string(previous))
		}
	}
	var status *int
	var responseBody string
	var deliverErr error
	if err != nil {
		deliverErr = err
	} else if err := d.guard.ValidateURL(ctx, endpoint.URL); err != nil {
		deliverErr = err
	} else {
		// post signs bodyStr and hands it to the endpoint, recording the
		// response status/body for FinishWebhookDelivery. A transport or
		// signing failure is returned as the delivery error; any HTTP
		// status is a completed handoff (Finish judges success by code).
		// d.client carries the dispatcher's timeout (10s, well under the
		// 15s bound the contact lock below relies on), so holding the
		// delivery row lock across post is bounded.
		post := func(bodyStr string) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.URL, bytes.NewReader([]byte(bodyStr)))
			if err != nil {
				return err
			}
			ts := start.Unix()
			body := []byte(bodyStr)
			sigs := make([]string, 0, len(secrets))
			for _, signingSecret := range secrets {
				sig, signErr := signature(signingSecret, delivery.ID, ts, body)
				if signErr != nil {
					return signErr
				}
				sigs = append(sigs, sig)
			}
			req.Header.Set("content-type", "application/json")
			req.Header.Set("webhook-id", delivery.ID)
			req.Header.Set("webhook-timestamp", fmt.Sprint(ts))
			req.Header.Set("webhook-signature", strings.Join(sigs, " "))
			resp, err := d.client.Do(req)
			if err != nil {
				return err
			}
			code := resp.StatusCode
			status = &code
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4097))
			_ = resp.Body.Close()
			responseBody = string(b)
			return nil
		}
		if strings.HasPrefix(delivery.EventType, "contact.") {
			// contact.* bodies are reloaded, signed and posted while
			// holding the webhook_deliveries row lock — the same lock
			// EraseContact takes to redact queued bodies — so erasure
			// and plaintext handoff serialize on the row: if erasure
			// committed first, fresh is the redacted body; if this
			// handoff starts first, EraseContact blocks until the
			// bounded POST returns. Fail closed (no POST) when the
			// lock/reload fails, including a vanished delivery row.
			// Enrichment is safe under the lock here: contact payloads
			// are never inbound.*, so enrichInboundBody returns the
			// fresh body unchanged and never persists from this path.
			err := d.store.WithLockedWebhookDelivery(ctx, delivery.ID, func(fresh string) error {
				bodyStr := fresh
				if len(endpoint.InboundInclude) > 0 {
					freshDelivery := delivery
					freshDelivery.RequestBody = fresh
					bodyStr = d.enrichInboundBody(ctx, freshDelivery, endpoint)
				}
				return post(bodyStr)
			})
			if err != nil {
				deliverErr = err
			}
		} else {
			bodyStr := delivery.RequestBody
			if len(endpoint.InboundInclude) > 0 {
				bodyStr = d.enrichInboundBody(ctx, delivery, endpoint)
			}
			if err := post(bodyStr); err != nil {
				deliverErr = err
			}
		}
	}
	if span.IsRecording() {
		if status != nil {
			span.SetAttributes(attribute.Int("herald.response_status_code", *status))
		}
	}
	if deliverErr != nil {
		span.SetStatus(codes.Error, deliverErr.Error())
		span.RecordError(deliverErr)
	}
	return d.store.FinishWebhookDelivery(ctx, delivery.ID, status, responseBody, deliverErr, time.Since(start))
}

// maxWebhookAttachmentBytes caps one decoded attachment carried inline in a
// delivery, mirroring the 2 MiB parsed-body cap on the inbound detail read.
// Larger parts are listed with truncated:true and no data_base64.
const maxWebhookAttachmentBytes = 2 << 20

// enrichInboundBody adds the endpoint's requested inbound sections under
// data (data.raw, data.parsed, data.attachments) for inbound.* deliveries.
// Enrichment happens at claim time (like the endpoint URL and signing
// secrets), never breaks delivery: any fetch or parse failure logs and
// returns the standard payload, preserving sections already persisted by an
// earlier attempt. A changed body is persisted back to the delivery row so
// the delivery log shows the bytes actually posted and retries resend them.
func (d *Dispatcher) enrichInboundBody(ctx context.Context, delivery store.WebhookDelivery, endpoint store.WebhookEndpoint) string {
	original := delivery.RequestBody
	var payload map[string]any
	if err := json.Unmarshal([]byte(original), &payload); err != nil {
		d.log.WarnContext(ctx, "webhook inbound enrichment skipped: body is not JSON", "endpoint_id", endpoint.ID, "delivery_id", delivery.ID, "error", err)
		return original
	}
	typ, _ := payload["type"].(string)
	if !strings.HasPrefix(typ, "inbound.") {
		return original
	}
	data, ok := payload["data"].(map[string]any)
	if !ok {
		return original
	}
	subjectType, _ := data["subject_type"].(string)
	subjectID, _ := data["subject_id"].(string)
	if subjectType != "inbound" || subjectID == "" {
		return original
	}
	wants := map[string]bool{}
	for _, v := range endpoint.InboundInclude {
		if v == "raw" || v == "parsed" || v == "attachments" {
			wants[v] = true
		}
	}
	if len(wants) == 0 {
		return original
	}

	// One raw fetch serves every section; a swept raw body (retention)
	// omits the sections that need it instead of failing the delivery.
	var raw []byte
	if wants["raw"] || wants["parsed"] || wants["attachments"] {
		var err error
		raw, err = d.store.GetInboundRaw(ctx, delivery.ProjectID, subjectID)
		if err != nil {
			raw = nil
			if !errors.Is(err, store.ErrRawExpired) && !errors.Is(err, store.ErrNotFound) {
				d.log.WarnContext(ctx, "webhook inbound enrichment: raw unavailable", "endpoint_id", endpoint.ID, "delivery_id", delivery.ID, "error", err)
			}
		}
	}

	if wants["raw"] && raw != nil {
		data["raw"] = string(raw)
	}

	if wants["parsed"] {
		msg, err := d.store.GetInbound(ctx, delivery.ProjectID, subjectID)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				d.log.WarnContext(ctx, "webhook inbound enrichment: message unavailable", "endpoint_id", endpoint.ID, "delivery_id", delivery.ID, "error", err)
			}
		} else {
			// Headers come from the stored row (the ingest-time parse, as
			// on the detail read); text/html are re-derived from the raw
			// bytes so a swept raw degrades to empty bodies, not an error.
			subject, from := "", ""
			if msg.Subject != nil {
				subject = *msg.Subject
			}
			if msg.From != nil {
				from = *msg.From
			}
			to, cc := msg.To, msg.Cc
			if to == nil {
				to = []string{}
			}
			if cc == nil {
				cc = []string{}
			}
			text, html := "", ""
			if raw != nil {
				text, html = inbound.Bodies(raw)
			}
			data["parsed"] = map[string]any{
				"subject": subject, "from": from, "to": to, "cc": cc, "text": text, "html": html,
			}
		}
	}

	if wants["attachments"] && raw != nil {
		attachments := []any{}
		for _, p := range inbound.Parts(raw) {
			if p.Filename == nil {
				continue
			}
			entry := map[string]any{
				"path": p.Path, "content_type": p.ContentType, "filename": *p.Filename, "size_bytes": p.SizeBytes,
			}
			if p.SizeBytes > maxWebhookAttachmentBytes {
				entry["truncated"] = true
				attachments = append(attachments, entry)
				continue
			}
			part, ok := inbound.PartBody(raw, p.Path)
			if !ok {
				continue
			}
			entry["size_bytes"] = len(part.Body)
			entry["data_base64"] = base64.StdEncoding.EncodeToString(part.Body)
			attachments = append(attachments, entry)
		}
		data["attachments"] = attachments
	}

	enriched, err := json.Marshal(payload)
	if err != nil {
		d.log.WarnContext(ctx, "webhook inbound enrichment skipped: cannot marshal payload", "endpoint_id", endpoint.ID, "delivery_id", delivery.ID, "error", err)
		return original
	}
	body := string(enriched)
	if body != original {
		if err := d.store.SetWebhookDeliveryRequestBody(ctx, delivery.ID, body); err != nil {
			d.log.WarnContext(ctx, "webhook inbound enrichment: cannot persist enriched body", "endpoint_id", endpoint.ID, "delivery_id", delivery.ID, "error", err)
		}
	}
	return body
}
