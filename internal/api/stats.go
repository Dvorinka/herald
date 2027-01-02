package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strconv"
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
		"opened":     counts.Opened,
		"clicked":    counts.Clicked,
	}
}

func (h *handlers) getStats(c *gin.Context) {
	rangeName := c.DefaultQuery("range", "24h")
	if rangeName != "24h" && rangeName != "7d" && rangeName != "30d" && rangeName != "90d" {
		fail(c, http.StatusBadRequest, "invalid_filter", "range must be 24h, 7d, 30d or 90d.")
		return
	}
	var filter store.StatsFilter
	if raw, present := c.GetQuery("mode"); present {
		if raw != string(apikey.Live) && raw != string(apikey.Test) {
			fail(c, http.StatusBadRequest, "invalid_filter", "mode must be live or test.")
			return
		}
		filter.Mode = raw
	}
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
		if raw != "domain" && raw != "tag" && raw != "provider" && raw != "template" && raw != "topic" {
			fail(c, http.StatusBadRequest, "invalid_filter", "group_by must be domain, tag, provider, template or topic.")
			return
		}
		filter.GroupBy = raw
	}
	now := time.Now()
	stats, err := h.store.EmailStats(c.Request.Context(), keyOf(c).ProjectID, rangeName, filter, now)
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
	scopes := keyOf(c).Scopes
	include := store.ChannelSelection{SMS: apikey.Allows(scopes, apikey.SMSRead), Voice: apikey.Allows(scopes, apikey.VoiceRead), Limits: apikey.Allows(scopes, apikey.Admin)}
	smsStats, voiceStats, orgQuota, err := h.store.MultiChannelStats(c.Request.Context(), keyOf(c).ProjectID, rangeName, now, include)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read multi-channel stats", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read sending stats. Try again shortly.")
		return
	}
	usageLimits, err := h.store.GetUsageLimits(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read usage limits", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read usage limits. Try again shortly.")
		return
	}
	smsDailyCap := store.EffectiveDailyCap(h.smsDailyCap, usageLimits.SMSDailyLimit)
	voiceDailyCap := store.EffectiveDailyCap(h.voiceDailyCap, usageLimits.VoiceDailyLimit)
	prefixes := h.allowedDestPrefixes
	if prefixes == nil {
		prefixes = []string{}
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
		"thresholds": gin.H{"bounce_rate": thresholds.BounceRate, "complaint_rate": thresholds.ComplaintRate, "min_sample_size": thresholds.MinSampleSize},
		"buckets":    buckets,
	}
	if lat, lerr := h.store.DeliveryLatency(c.Request.Context(), keyOf(c).ProjectID, rangeName, filter.Mode, now); lerr == nil {
		body["latency"] = lat
	}
	if mb, merr := h.store.MailboxProviderBreakdown(c.Request.Context(), keyOf(c).ProjectID, rangeName, filter.Mode, now); merr == nil {
		body["mailbox_providers"] = mb
	}

	if include.SMS {
		body["sms"] = gin.H{
			"sent":       smsStats.Sent,
			"delivered":  smsStats.Delivered,
			"failed":     smsStats.Failed,
			"segments":   smsStats.Segments,
			"today_sent": smsStats.TodaySent,
			"daily_cap":  smsDailyCap,
		}
	}
	if include.Voice {
		body["voice"] = gin.H{
			"dialed":       voiceStats.Dialed,
			"completed":    voiceStats.Completed,
			"failed":       voiceStats.Failed,
			"today_dialed": voiceStats.TodayDialed,
			"daily_cap":    voiceDailyCap,
		}
	}
	if include.Limits {
		projectUsage, usageErr := h.store.ProjectMonthlyUsage(c.Request.Context(), keyOf(c).ProjectID)
		if usageErr != nil {
			h.log.ErrorContext(c.Request.Context(), "read project monthly usage", "error", usageErr)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read usage limits. Try again shortly.")
			return
		}
		limits := gin.H{
			"allowed_destination_prefixes": prefixes,
			"org_monthly_limit":            orgQuota.Limit,
			"org_monthly_used":             orgQuota.Used,
			"project_monthly_used":         projectUsage.Used,
		}
		if projectUsage.Limit != nil {
			limits["project_monthly_limit"] = *projectUsage.Limit
		} else {
			limits["project_monthly_limit"] = nil
		}
		body["limits"] = limits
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

// getStatsRollups serves the materialized daily event rollups (v0.5).
// Days are UTC calendar dates; from/to default to the last 30 days ending
// today. Only days with materialized rows come back; the nightly sweeper
// refreshes the trailing window, so a day appears after the first refresh
// covering it.
func (h *handlers) getStatsRollups(c *gin.Context) {
	today := time.Now().UTC()
	dayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	from, to := dayStart.AddDate(0, 0, -29), dayStart
	parse := func(name string, dst *time.Time) bool {
		raw, present := c.GetQuery(name)
		if !present {
			return true
		}
		t, err := time.Parse("2006-01-02", raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", name+" must be a YYYY-MM-DD date.")
			return false
		}
		*dst = t
		return true
	}
	if !parse("from", &from) || !parse("to", &to) {
		return
	}
	if to.Before(from) || to.Sub(from) > 366*24*time.Hour {
		fail(c, http.StatusBadRequest, "invalid_filter", "to must be on or after from, at most 366 days later.")
		return
	}
	days, err := h.store.ListEventRollups(c.Request.Context(), keyOf(c).ProjectID, from, to)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read event rollups", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read event rollups. Try again shortly.")
		return
	}
	out := make([]gin.H, 0, len(days))
	for _, d := range days {
		item := statsCountsJSON(d.StatsCounts)
		item["day"] = d.Day.Format("2006-01-02")
		item["received"] = d.Received
		out = append(out, item)
	}
	c.JSON(http.StatusOK, gin.H{
		"from": from.Format("2006-01-02"), "to": to.Format("2006-01-02"), "days": out,
	})
}

func (h *handlers) exportStats(c *gin.Context) {
	rangeName := c.DefaultQuery("range", "30d")
	if rangeName != "24h" && rangeName != "7d" && rangeName != "30d" && rangeName != "90d" {
		fail(c, http.StatusBadRequest, "invalid_filter", "range must be 24h, 7d, 30d or 90d.")
		return
	}
	format := strings.ToLower(c.DefaultQuery("format", "csv"))
	if format != "csv" && format != "json" {
		fail(c, http.StatusBadRequest, "invalid_filter", "format must be csv or json.")
		return
	}
	mode := c.DefaultQuery("mode", "live")
	if mode != "live" && mode != "test" {
		fail(c, http.StatusBadRequest, "invalid_filter", "mode must be live or test.")
		return
	}
	now := time.Now()
	stats, err := h.store.EmailStats(c.Request.Context(), keyOf(c).ProjectID, rangeName, store.StatsFilter{Mode: mode}, now)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export stats.")
		return
	}
	if format == "json" {
		c.Header("Content-Disposition", `attachment; filename="herald-stats-`+rangeName+`.json"`)
		b, _ := json.Marshal(stats)
		c.Data(http.StatusOK, "application/json; charset=utf-8", b)
		return
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"bucket_start", "sent", "delivered", "bounced", "complained", "failed", "suppressed", "opened", "clicked"})
	for _, b := range stats.Buckets {
		row := []string{
			b.Start.UTC().Format(time.RFC3339),
			strconv.Itoa(b.Sent), strconv.Itoa(b.Delivered), strconv.Itoa(b.Bounced),
			strconv.Itoa(b.Complained), strconv.Itoa(b.Failed), strconv.Itoa(b.Suppressed),
			strconv.Itoa(b.Opened), strconv.Itoa(b.Clicked),
		}
		for i := range row {
			row[i] = csvSafeField(row[i])
		}
		_ = w.Write(row)
	}
	w.Flush()
	c.Header("Content-Disposition", `attachment; filename="herald-stats-`+rangeName+`.csv"`)
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

func (h *handlers) registerStatsRoutes(v1 *gin.RouterGroup) {
	v1.GET("/stats", need(apikey.StatsRead), h.getStats)
	v1.GET("/stats/rollups", need(apikey.StatsRead), h.getStatsRollups)
	v1.GET("/stats/export", need(apikey.StatsRead), h.exportStats)
}
