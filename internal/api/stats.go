package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

func statsCountsJSON(counts store.StatsCounts) gin.H {
	return gin.H{
		"sent":       counts.Sent,
		"delivered":  counts.Delivered,
		"bounced":    counts.Bounced,
		"complained": counts.Complained,
		"failed":     counts.Failed,
		"suppressed": counts.Suppressed,
	}
}

func (h *handlers) getStats(c *gin.Context) {
	rangeName := c.DefaultQuery("range", "24h")
	if rangeName != "24h" && rangeName != "7d" && rangeName != "30d" {
		fail(c, http.StatusBadRequest, "invalid_filter", "range must be 24h, 7d or 30d.")
		return
	}
	stats, err := h.store.EmailStats(c.Request.Context(), keyOf(c).ProjectID, rangeName, time.Now())
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read stats", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read sending stats. Try again shortly.")
		return
	}
	thresholds, err := h.store.GetAlertThresholds(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read alert thresholds", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read sending stats. Try again shortly.")
		return
	}
	buckets := make([]gin.H, 0, len(stats.Buckets))
	for _, bucket := range stats.Buckets {
		item := statsCountsJSON(bucket.StatsCounts)
		item["start"] = bucket.Start
		buckets = append(buckets, item)
	}
	c.JSON(http.StatusOK, gin.H{
		"range":      stats.Range,
		"totals":     statsCountsJSON(stats.Totals),
		"received":   stats.Received,
		"thresholds": gin.H{"bounce_rate": thresholds.BounceRate, "complaint_rate": thresholds.ComplaintRate},
		"buckets":    buckets,
	})
}

func (h *handlers) registerStatsRoutes(v1 *gin.RouterGroup) {
	v1.GET("/stats", need(apikey.Read), h.getStats)
}
