package api

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

type costEntryRequest struct {
	Label     string  `json:"label"`
	Category  string  `json:"category"`
	AmountUSD float64 `json:"amount_usd"`
}

var costCategories = map[string]bool{
	"hosting": true, "provider": true, "software": true, "domain": true, "other": true,
}

func normalizeCostEntry(req *costEntryRequest) bool {
	req.Label = strings.TrimSpace(req.Label)
	req.Category = strings.ToLower(strings.TrimSpace(req.Category))
	if req.Category == "" {
		req.Category = "other"
	}
	if req.Label == "" || len(req.Label) > 80 || !costCategories[req.Category] {
		return false
	}
	if math.IsNaN(req.AmountUSD) || math.IsInf(req.AmountUSD, 0) || req.AmountUSD < 0 || req.AmountUSD > 1_000_000 {
		return false
	}
	req.AmountUSD = math.Round(req.AmountUSD*100) / 100
	return true
}

func costEntryJSON(e store.CostEntry) gin.H {
	return gin.H{
		"id":         e.ID,
		"label":      e.Label,
		"category":   e.Category,
		"amount_usd": e.AmountUSD,
		"created_at": e.CreatedAt,
		"updated_at": e.UpdatedAt,
	}
}

func (h *handlers) getCosts(c *gin.Context) {
	rangeName := c.DefaultQuery("range", "30d")
	if rangeName != "24h" && rangeName != "7d" && rangeName != "30d" {
		fail(c, http.StatusBadRequest, "invalid_filter", "range must be 24h, 7d or 30d.")
		return
	}
	now := time.Now()
	emailStats, err := h.store.EmailStats(c.Request.Context(), keyOf(c).ProjectID, rangeName, store.StatsFilter{GroupBy: "provider"}, now)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read cost email stats", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read cost data. Try again shortly.")
		return
	}
	smsStats, err := h.store.SMSStats(c.Request.Context(), keyOf(c).ProjectID, rangeName, now)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read cost sms stats", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read cost data. Try again shortly.")
		return
	}
	entries, err := h.store.ListCostEntries(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list cost entries", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read cost data. Try again shortly.")
		return
	}

	emailGroups := make([]gin.H, 0, len(emailStats.Groups))
	for _, g := range emailStats.Groups {
		emailGroups = append(emailGroups, gin.H{
			"key":        g.Key,
			"messages":   g.Totals.Sent,
			"delivered":  g.Totals.Delivered,
			"bounced":    g.Totals.Bounced,
			"complained": g.Totals.Complained,
			"failed":     g.Totals.Failed,
			"suppressed": g.Totals.Suppressed,
		})
	}
	smsGroups := make([]gin.H, 0, len(smsStats.Groups))
	for _, g := range smsStats.Groups {
		smsGroups = append(smsGroups, gin.H{
			"key":       g.Key,
			"messages":  g.Messages,
			"delivered": g.Delivered,
		})
	}
	buckets := make([]gin.H, 0, len(emailStats.Buckets))
	for i, b := range emailStats.Buckets {
		item := gin.H{
			"start":           b.Start,
			"email_sent":      b.Sent,
			"email_delivered": b.Delivered,
		}
		if i < len(smsStats.Buckets) {
			item["sms_messages"] = smsStats.Buckets[i].Messages
			item["sms_delivered"] = smsStats.Buckets[i].Delivered
		} else {
			item["sms_messages"] = 0
			item["sms_delivered"] = 0
		}
		buckets = append(buckets, item)
	}
	manualEntries := make([]gin.H, 0, len(entries))
	manualTotal := 0.0
	for _, e := range entries {
		manualEntries = append(manualEntries, costEntryJSON(e))
		manualTotal += e.AmountUSD
	}
	c.JSON(http.StatusOK, gin.H{
		"range": rangeName,
		"email": gin.H{
			"messages":  emailStats.Totals.Sent,
			"delivered": emailStats.Totals.Delivered,
			"groups":    emailGroups,
		},
		"sms": gin.H{
			"messages":  smsStats.Totals.Messages,
			"delivered": smsStats.Totals.Delivered,
			"groups":    smsGroups,
		},
		"manual_entries":       manualEntries,
		"manual_monthly_total": math.Round(manualTotal*100) / 100,
		"buckets":              buckets,
	})
}

func (h *handlers) createCostEntry(c *gin.Context) {
	var req costEntryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	if !normalizeCostEntry(&req) {
		fail(c, http.StatusBadRequest, "invalid_request", "Provide a label (up to 80 characters), a valid category and a non-negative amount in USD.")
		return
	}
	e, err := h.store.CreateCostEntry(c.Request.Context(), keyOf(c).ProjectID, req.Label, req.Category, req.AmountUSD)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "create cost entry", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save the cost entry. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, costEntryJSON(e))
}

func (h *handlers) updateCostEntry(c *gin.Context) {
	var req costEntryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	if !normalizeCostEntry(&req) {
		fail(c, http.StatusBadRequest, "invalid_request", "Provide a label (up to 80 characters), a valid category and a non-negative amount in USD.")
		return
	}
	e, err := h.store.UpdateCostEntry(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), req.Label, req.Category, req.AmountUSD)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "cost_entry_not_found", "No such cost entry in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "update cost entry", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save the cost entry. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, costEntryJSON(e))
}

func (h *handlers) deleteCostEntry(c *gin.Context) {
	err := h.store.DeleteCostEntry(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "cost_entry_not_found", "No such cost entry in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "delete cost entry", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the cost entry. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerCostRoutes(v1 *gin.RouterGroup) {
	v1.GET("/costs", need(apikey.StatsRead), h.getCosts)
	v1.POST("/costs/entries", need(apikey.SettingsAdmin), h.createCostEntry)
	v1.PATCH("/costs/entries/:id", need(apikey.SettingsAdmin), h.updateCostEntry)
	v1.DELETE("/costs/entries/:id", need(apikey.SettingsAdmin), h.deleteCostEntry)
}
