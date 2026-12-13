package api

import (
	"math"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// listProviderHealth serves GET /v1/providers/health. Status derives from
// the persisted mirror of the worker's failover tracker: a future
// cooldown_until is `cooldown` with the seconds remaining; an elapsed
// cooldown clears the streak exactly as the tracker's lazy reset does;
// any other unbroken transient-failure streak is `degraded`.
func (h *handlers) listProviderHealth(c *gin.Context) {
	health, err := h.store.ListProviderHealth(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read provider health. Try again shortly.")
		return
	}
	now := time.Now()
	data := []gin.H{}
	for _, p := range health {
		status := "healthy"
		consecutive := p.ConsecutiveFailures
		remaining := 0
		switch {
		case p.CooldownUntil != nil && p.CooldownUntil.After(now):
			status = "cooldown"
			remaining = int(math.Ceil(time.Until(*p.CooldownUntil).Seconds()))
		case p.CooldownUntil != nil:
			// Expired cooldown: the worker clears the streak lazily on
			// its next check; mirror that here until the next outcome
			// overwrites the row.
			consecutive = 0
		case consecutive > 0:
			status = "degraded"
		}
		if remaining < 0 {
			remaining = 0
		}
		data = append(data, gin.H{
			"provider_id":                p.ProviderID,
			"name":                       p.Name,
			"type":                       p.Type,
			"status":                     status,
			"consecutive_failures":       consecutive,
			"cooldown_remaining_seconds": remaining,
			"last_success_at":            p.LastSuccessAt,
			"last_failure_at":            p.LastFailureAt,
			"sends_24h":                  p.Sends24h,
			"successes_24h":              p.Successes24h,
			"failures_24h":               p.Failures24h,
		})
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}
