package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
)

func (h *handlers) registerBootstrapRoutes(v1 *gin.RouterGroup) {
	v1.GET("/dashboard/bootstrap", need(apikey.Read), h.getDashboardBootstrap)
}

func (h *handlers) getDashboardBootstrap(c *gin.Context) {
	mode := c.DefaultQuery("mode", "live")
	if mode != string(apikey.Live) && mode != string(apikey.Test) {
		fail(c, http.StatusBadRequest, "invalid_filter", "mode must be live or test.")
		return
	}
	counts, setup, queue, latency, err := h.store.DashboardBootstrap(c.Request.Context(), keyOf(c).ProjectID, mode, time.Now())
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "dashboard bootstrap", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load dashboard summary.")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"mode":   mode,
		"counts": counts,
		"worker_health": gin.H{
			"workers_running":       h.workersRunning,
			"workers_total":         h.workersTotal,
			"queue_depth":           queue.QueueDepth,
			"oldest_queued_seconds": queue.OldestQueuedSeconds,
		},
		"setup":       setup,
		"latency_24h": latency,
	})
}
