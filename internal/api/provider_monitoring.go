package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// getProviderMonitoring is intentionally disabled: Herald must not call
// paid AWS monitoring APIs (SESv2 GetAccount / CloudWatch GetMetricStatistics).
// Local usage comes from /v1/costs and /v1/stats.
func (h *handlers) getProviderMonitoring(c *gin.Context) {
	fail(c, http.StatusGone, "monitoring_disabled", "Live AWS monitoring is disabled because Herald does not call paid AWS monitoring APIs. Use /v1/costs for local usage and estimates.")
}
