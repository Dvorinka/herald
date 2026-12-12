package api

import (
	"net/http"
	"strings"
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
	var filter store.StatsFilter
	if raw, present := c.GetQuery("domain"); present {
		domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		if domain == "" || len(domain) > 253 || strings.ContainsAny(domain, " @/\\<>") {
			fail(c, http.StatusBadRequest, "invalid_filter", "domain must be a plain domain name like mail.example.com.")
			return
		}
		filter.Domain = domain
	}
	if raw, present := c.GetQuery("tag"); present {
		sep := strings.Index(raw, "=")
		if sep <= 0 || sep == len(raw)-1 {
			fail(c, http.StatusBadRequest, "invalid_filter", "tag must be an exact key=value pair.")
			return
		}
		filter.TagKey, filter.TagValue = raw[:sep], raw[sep+1:]
	}
	if raw, present := c.GetQuery("group_by"); present {
		if raw != "domain" && raw != "tag" && raw != "provider" {
			fail(c, http.StatusBadRequest, "invalid_filter", "group_by must be domain, tag or provider.")
			return
		}
		filter.GroupBy = raw
	}
	stats, err := h.store.EmailStats(c.Request.Context(), keyOf(c).ProjectID, rangeName, filter, time.Now())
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
	body := gin.H{
		"range":      stats.Range,
		"totals":     statsCountsJSON(stats.Totals),
		"received":   stats.Received,
		"thresholds": gin.H{"bounce_rate": thresholds.BounceRate, "complaint_rate": thresholds.ComplaintRate},
		"buckets":    buckets,
	}
	if filter.GroupBy != "" {
		groups := make([]gin.H, 0, len(stats.Groups))
		for _, group := range stats.Groups {
			groups = append(groups, gin.H{
				"key":      group.Key,
				"totals":   statsCountsJSON(group.Totals),
				"received": group.Received,
			})
		}
		body["groups"] = groups
	}
	c.JSON(http.StatusOK, body)
}

func (h *handlers) registerStatsRoutes(v1 *gin.RouterGroup) {
	v1.GET("/stats", need(apikey.Read), h.getStats)
}
