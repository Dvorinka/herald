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
// State is in-memory per worker process by design: after a restart the
// counters reset and a degraded provider gets fresh attempts, and with
// several worker processes each tracks its own view (handoff stays
// correct; degradation is a local optimization). Persisting health would
// need its own table and is deliberately not done here.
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

func (h *providerHealth) recordFailure(id string) {
	if h == nil || id == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failures[id]++
	if h.failures[id] >= h.threshold {
		h.cooldownUntil[id] = h.now().Add(h.cooldown)
	}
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
