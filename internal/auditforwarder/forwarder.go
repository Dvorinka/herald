// Package auditforwarder streams durable audit_records batches to per-project
// SIEM webhook endpoints through netguard, advancing siem_last_seq only after
// a 2xx acknowledgement.
package auditforwarder

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	defaultInterval = 5 * time.Second
	defaultBatch    = 100
)

type Option func(*Forwarder)

func WithKeyring(kr *secret.Keyring) Option {
	return func(f *Forwarder) { f.keyring = kr }
}

func WithPQSigningKey(kp *pqc.MLDSAKeypair) Option {
	return func(f *Forwarder) { f.pqKey = kp }
}

func WithInterval(d time.Duration) Option {
	return func(f *Forwarder) {
		if d > 0 {
			f.interval = d
		}
	}
}

func WithHTTPClient(c *http.Client) Option {
	return func(f *Forwarder) {
		if c != nil {
			f.client = c
		}
	}
}

type Forwarder struct {
	store    *store.Store
	log      *slog.Logger
	key      secret.Key
	keyring  *secret.Keyring
	pqKey    *pqc.MLDSAKeypair
	guard    *netguard.Guard
	client   *http.Client
	interval time.Duration
	now      func() time.Time
}

func New(st *store.Store, log *slog.Logger, key secret.Key, guard *netguard.Guard, opts ...Option) *Forwarder {
	if guard == nil {
		guard = netguard.NewDefault()
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	f := &Forwarder{
		store:    st,
		log:      log,
		key:      key,
		guard:    guard,
		client:   guard.HTTPClient(10 * time.Second),
		interval: defaultInterval,
		now:      time.Now,
	}
	for _, opt := range opts {
		opt(f)
	}
	return f
}

func (f *Forwarder) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		if _, err := f.ProcessOnce(ctx); err != nil {
			f.log.ErrorContext(ctx, "siem audit forward pass", "error", err)
		}
		timer.Reset(f.interval)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

type batchRecord struct {
	Seq            int64           `json:"seq"`
	ID             string          `json:"id"`
	OrganizationID *string         `json:"organization_id"`
	ProjectID      *string         `json:"project_id"`
	ActorType      string          `json:"actor_type"`
	ActorID        string          `json:"actor_id"`
	ActorName      string          `json:"actor_name"`
	ActorIP        string          `json:"actor_ip"`
	Action         string          `json:"action"`
	ResourceType   string          `json:"resource_type"`
	ResourceID     string          `json:"resource_id"`
	Details        json.RawMessage `json:"details"`
	PrevHash       string          `json:"prev_hash"`
	RecordHash     string          `json:"record_hash"`
	CreatedAt      time.Time       `json:"created_at"`
}

func (f *Forwarder) signingKey(projectID string) secret.Key {
	if f.keyring != nil {
		return f.keyring.DeriveScopedKey(projectID, "siem-hmac")
	}
	return secret.DeriveScopedKey(f.key, projectID, "siem-hmac")
}

// ProcessOnce forwards up to one batch per enabled project. It returns the
// total number of audit records acknowledged (2xx) across projects.
func (f *Forwarder) ProcessOnce(ctx context.Context) (int, error) {
	targets, err := f.store.ListSIEMTargets(ctx)
	if err != nil {
		return 0, err
	}
	forwarded := 0
	for _, tgt := range targets {
		n, err := f.forwardProject(ctx, tgt)
		if err != nil {
			f.log.WarnContext(ctx, "siem forward failed", "project_id", tgt.ProjectID, "error", err)
			continue
		}
		forwarded += n
	}
	return forwarded, nil
}

func (f *Forwarder) forwardProject(ctx context.Context, tgt store.SIEMProjectTarget) (int, error) {
	ctx = egress.WithScope(ctx, tgt.ProjectID)
	urlBytes, err := secret.OpenWith(f.keyring, f.key, tgt.WebhookURLEnc)
	if err != nil {
		return 0, fmt.Errorf("decrypt siem url: %w", err)
	}
	targetURL := string(urlBytes)
	if err := f.guard.ValidateURL(ctx, targetURL); err != nil {
		return 0, fmt.Errorf("validate siem url: %w", err)
	}
	recs, err := f.store.ListAuditRecordsAfterSeq(ctx, tgt.ProjectID, tgt.LastSeq, defaultBatch)
	if err != nil || len(recs) == 0 {
		return 0, err
	}
	items := make([]batchRecord, 0, len(recs))
	var maxSeq int64
	for _, r := range recs {
		details := r.Details
		if len(details) == 0 {
			details = json.RawMessage("{}")
		}
		items = append(items, batchRecord{
			Seq:            r.Seq,
			ID:             r.ID,
			OrganizationID: r.OrganizationID,
			ProjectID:      r.ProjectID,
			ActorType:      r.ActorType,
			ActorID:        r.ActorID,
			ActorName:      r.ActorName,
			ActorIP:        r.ActorIP,
			Action:         r.Action,
			ResourceType:   r.ResourceType,
			ResourceID:     r.ResourceID,
			Details:        details,
			PrevHash:       hex.EncodeToString(r.PrevHash),
			RecordHash:     hex.EncodeToString(r.RecordHash),
			CreatedAt:      r.CreatedAt,
		})
		if r.Seq > maxSeq {
			maxSeq = r.Seq
		}
	}
	now := f.now().UTC()
	ts := now.Unix()
	batchID := fmt.Sprintf("siem_%s_%d", tgt.ProjectID, maxSeq)
	payload, err := json.Marshal(struct {
		BatchID   string        `json:"batch_id"`
		ProjectID string        `json:"project_id"`
		SentAt    time.Time     `json:"sent_at"`
		Records   []batchRecord `json:"records"`
	}{
		BatchID:   batchID,
		ProjectID: tgt.ProjectID,
		SentAt:    now,
		Records:   items,
	})
	if err != nil {
		return 0, fmt.Errorf("marshal siem batch: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return 0, fmt.Errorf("build siem request: %w", err)
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("webhook-id", batchID)
	req.Header.Set("webhook-timestamp", fmt.Sprint(ts))

	signed := make([]byte, 0, len(batchID)+32+len(payload))
	signed = append(signed, fmt.Sprintf("%s.%d.", batchID, ts)...)
	signed = append(signed, payload...)

	sk := f.signingKey(tgt.ProjectID)
	mac := hmac.New(sha256.New, sk[:])
	_, _ = mac.Write(signed)
	req.Header.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))

	if f.pqKey != nil {
		pqSig, err := pqc.Sign(f.pqKey.Private, pqc.WebhookSignatureCtx, signed)
		if err != nil {
			return 0, fmt.Errorf("pq sign siem batch: %w", err)
		}
		req.Header.Set("webhook-signature-pq", "mldsa65,"+base64.StdEncoding.EncodeToString(pqSig))
		req.Header.Set("webhook-signature-pq-key-id", f.pqKey.KeyID)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("post siem batch: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("siem endpoint returned %d", resp.StatusCode)
	}
	if err := f.store.AdvanceSIEMCursor(ctx, tgt.ProjectID, maxSeq); err != nil {
		return 0, err
	}
	return len(recs), nil
}
