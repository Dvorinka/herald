// Package webhook delivers signed event copies to operator endpoints.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

type Dispatcher struct {
	store     *store.Store
	log       *slog.Logger
	secretKey secret.Key
	client    *http.Client
	guard     *netguard.Guard
	interval  time.Duration
}

func NewDispatcher(st *store.Store, log *slog.Logger, key secret.Key, guard *netguard.Guard) *Dispatcher {
	if guard == nil {
		guard = netguard.NewDefault()
	}
	return &Dispatcher{store: st, log: log, secretKey: key, client: guard.HTTPClient(10 * time.Second), guard: guard, interval: time.Second}
}

func (d *Dispatcher) Run(ctx context.Context) {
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
	delivery, endpoint, ok, err := d.store.ClaimWebhookDelivery(ctx)
	if err != nil || !ok {
		return ok, err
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
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.URL, bytes.NewReader([]byte(delivery.RequestBody)))
		if err != nil {
			deliverErr = err
		} else {
			ts := start.Unix()
			body := []byte(delivery.RequestBody)
			sigs := make([]string, 0, len(secrets))
			for _, signingSecret := range secrets {
				sig, signErr := signature(signingSecret, delivery.ID, ts, body)
				if signErr != nil {
					deliverErr = signErr
					break
				}
				sigs = append(sigs, sig)
			}
			if deliverErr == nil {
				req.Header.Set("content-type", "application/json")
				req.Header.Set("webhook-id", delivery.ID)
				req.Header.Set("webhook-timestamp", fmt.Sprint(ts))
				req.Header.Set("webhook-signature", strings.Join(sigs, " "))
				resp, err := d.client.Do(req)
				if err != nil {
					deliverErr = err
				} else {
					code := resp.StatusCode
					status = &code
					b, _ := io.ReadAll(io.LimitReader(resp.Body, 4097))
					_ = resp.Body.Close()
					responseBody = string(b)
				}
			}
		}
	}
	if err := d.store.FinishWebhookDelivery(ctx, delivery.ID, status, responseBody, deliverErr, time.Since(start)); err != nil {
		return true, err
	}
	return true, nil
}
