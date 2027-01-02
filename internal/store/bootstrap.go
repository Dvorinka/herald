package store

import (
	"context"
	"fmt"
	"time"
)

type BootstrapCounts struct {
	Emails24h         int `json:"emails_24h"`
	EmailsFailed24h   int `json:"emails_failed_24h"`
	Inbound24h        int `json:"inbound_24h"`
	DomainsTotal      int `json:"domains_total"`
	DomainsVerified   int `json:"domains_verified"`
	ProvidersTotal    int `json:"providers_total"`
	WebhooksTotal     int `json:"webhooks_total"`
	ContactsTotal     int `json:"contacts_total"`
	SMSSendersTotal   int `json:"sms_senders_total"`
	SMSUnread         int `json:"sms_unread"`
	SuppressionsTotal int `json:"suppressions_total"`
	APIKeysTotal      int `json:"api_keys_total"`
}

type BootstrapSetup struct {
	HasDomain         bool `json:"has_domain"`
	HasVerifiedDomain bool `json:"has_verified_domain"`
	HasProvider       bool `json:"has_provider"`
	HasAPIKey         bool `json:"has_api_key"`
	HasWebhook        bool `json:"has_webhook"`
	HasSentEmail      bool `json:"has_sent_email"`
}

type BootstrapQueue struct {
	QueueDepth          int   `json:"queue_depth"`
	OldestQueuedSeconds int64 `json:"oldest_queued_seconds"`
}

// DashboardBootstrap returns true server counts, setup flags, queue depth, and
// 24h delivery latency in a single round-trip query bundle.
func (s *Store) DashboardBootstrap(ctx context.Context, projectID, mode string, now time.Time) (BootstrapCounts, BootstrapSetup, BootstrapQueue, LatencyStats, error) {
	if mode != "test" {
		mode = "live"
	}
	var counts BootstrapCounts
	var setup BootstrapSetup
	var queue BootstrapQueue
	since := now.UTC().Add(-24 * time.Hour)
	err := s.db.QueryRow(ctx, `
		SELECT
		  (SELECT count(*)::int FROM emails WHERE project_id = $1 AND mode = $2 AND created_at >= $3),
		  (SELECT count(*)::int FROM emails WHERE project_id = $1 AND mode = $2 AND created_at >= $3 AND status IN ('failed', 'bounced')),
		  CASE WHEN $2 = 'live' THEN (SELECT count(*)::int FROM inbound_messages WHERE project_id = $1 AND received_at >= $3) ELSE 0 END,
		  (SELECT count(*)::int FROM domains WHERE project_id = $1),
		  (SELECT count(*)::int FROM domains WHERE project_id = $1 AND status = 'verified'),
		  (SELECT count(*)::int FROM providers WHERE project_id = $1),
		  (SELECT count(*)::int FROM webhook_endpoints WHERE project_id = $1),
		  (SELECT count(*)::int FROM contacts WHERE project_id = $1),
		  (SELECT count(*)::int FROM sms_senders WHERE project_id = $1),
		  (SELECT coalesce(sum(unread_count), 0)::int FROM conversations WHERE project_id = $1 AND channel = 'sms'),
		  (SELECT count(*)::int FROM suppressions WHERE project_id = $1),
		  (SELECT count(*)::int FROM api_keys WHERE project_id = $1 AND revoked_at IS NULL),
		  EXISTS (SELECT 1 FROM emails WHERE project_id = $1 AND mode = $2),
		  (SELECT count(*)::int FROM emails WHERE project_id = $1 AND mode = $2 AND status IN ('queued', 'scheduled', 'sending')),
		  coalesce((SELECT extract(epoch from ($4::timestamptz - min(next_attempt_at)))::bigint FROM emails WHERE project_id = $1 AND mode = $2 AND status = 'queued' AND next_attempt_at <= $4), 0)
	`, projectID, mode, since, now.UTC()).Scan(
		&counts.Emails24h,
		&counts.EmailsFailed24h,
		&counts.Inbound24h,
		&counts.DomainsTotal,
		&counts.DomainsVerified,
		&counts.ProvidersTotal,
		&counts.WebhooksTotal,
		&counts.ContactsTotal,
		&counts.SMSSendersTotal,
		&counts.SMSUnread,
		&counts.SuppressionsTotal,
		&counts.APIKeysTotal,
		&setup.HasSentEmail,
		&queue.QueueDepth,
		&queue.OldestQueuedSeconds,
	)
	if err != nil {
		return counts, setup, queue, LatencyStats{}, fmt.Errorf("dashboard bootstrap: %w", err)
	}
	if queue.OldestQueuedSeconds < 0 {
		queue.OldestQueuedSeconds = 0
	}
	setup.HasDomain = counts.DomainsTotal > 0
	setup.HasVerifiedDomain = counts.DomainsVerified > 0
	setup.HasProvider = counts.ProvidersTotal > 0
	setup.HasAPIKey = counts.APIKeysTotal > 0
	setup.HasWebhook = counts.WebhooksTotal > 0

	latency, lerr := s.DeliveryLatency(ctx, projectID, "24h", mode, now)
	if lerr != nil {
		return counts, setup, queue, LatencyStats{}, lerr
	}
	return counts, setup, queue, latency, nil
}
