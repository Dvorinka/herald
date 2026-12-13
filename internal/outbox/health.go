package outbox

import (
	"sync"
	"time"
)

// Provider health for failover (§4.3): a provider row that fails
// transiently for degradedThreshold consecutive handoffs is marked
// degraded for degradedCooldown, and chain resolution skips it while the
// cool-down lasts. A successful handoff resets the streak; permanent
// rejections never count (they are the message's fault, not the
// provider's). §4.3 names no numbers, so these are the conservative
// defaults: three strikes, five minutes.
//
// State is in-memory per worker process: after a restart the counters
// reset and a degraded provider gets fresh attempts, and with several
// worker processes each tracks its own view (handoff stays correct;
// degradation is a local optimization). The worker additionally mirrors
// each outcome onto the provider row (consecutive_failures,
// cooldown_until, last_success_at, last_failure_at) so the API process
// can surface health at GET /v1/providers/health; the mirror is
// best-effort and never gates a handoff.
const (
	degradedThreshold = 3
	degradedCooldown  = 5 * time.Minute
)

type providerHealth struct {
	mu            sync.Mutex
	failures      map[string]int
	cooldownUntil map[string]time.Time
	threshold     int
	cooldown      time.Duration
	now           func() time.Time
}

func newProviderHealth() *providerHealth {
	return &providerHealth{
		failures:      map[string]int{},
		cooldownUntil: map[string]time.Time{},
		threshold:     degradedThreshold,
		cooldown:      degradedCooldown,
		now:           time.Now,
	}
}

// degraded reports whether the provider row is inside its cool-down.
// An elapsed cool-down clears the streak lazily.
func (h *providerHealth) degraded(id string) bool {
	if h == nil || id == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	until, ok := h.cooldownUntil[id]
	if !ok {
		return false
	}
	if h.now().Before(until) {
		return true
	}
	delete(h.cooldownUntil, id)
	delete(h.failures, id)
	return false
}

// recordFailure returns the streak and cooldown deadline after this
// failure (nil deadline before the threshold), for mirroring onto the
// provider row.
func (h *providerHealth) recordFailure(id string) (int, *time.Time) {
	if h == nil || id == "" {
		return 0, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failures[id]++
	if h.failures[id] >= h.threshold {
		until := h.now().Add(h.cooldown)
		h.cooldownUntil[id] = until
		return h.failures[id], &until
	}
	if until, ok := h.cooldownUntil[id]; ok {
		return h.failures[id], &until
	}
	return h.failures[id], nil
}

func (h *providerHealth) recordSuccess(id string) {
	if h == nil || id == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.failures, id)
	delete(h.cooldownUntil, id)
}
