package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

type deliverabilityReportJSON struct {
	ID          string          `json:"id"`
	Domain      string          `json:"domain"`
	Kind        string          `json:"kind"`
	PeriodStart time.Time       `json:"period_start"`
	PeriodEnd   time.Time       `json:"period_end"`
	Source      string          `json:"source"`
	Summary     json.RawMessage `json:"summary"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   time.Time       `json:"created_at"`
}

func deliverabilityReportToJSON(r store.DeliverabilityReport) deliverabilityReportJSON {
	return deliverabilityReportJSON{
		ID: r.ID, Domain: r.Domain, Kind: r.Kind, PeriodStart: r.PeriodStart, PeriodEnd: r.PeriodEnd,
		Source: r.Source, Summary: r.Summary, Payload: r.Payload, CreatedAt: r.CreatedAt,
	}
}

func (h *handlers) registerDeliverabilityRoutes(v1 *gin.RouterGroup) {
	v1.GET("/deliverability/reports", need(apikey.StatsRead), h.listDeliverabilityReports)
	v1.POST("/deliverability/reports", need(apikey.StatsRead), h.createDeliverabilityReport)
}

func (h *handlers) listDeliverabilityReports(c *gin.Context) {
	ctx := c.Request.Context()
	limit := 100
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			fail(c, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 500.")
			return
		}
		limit = n
	}
	kind := strings.TrimSpace(c.Query("kind"))
	if kind != "" && kind != "postmaster" && kind != "seed" {
		fail(c, http.StatusBadRequest, "invalid_request", "kind must be postmaster or seed.")
		return
	}
	items, err := h.store.ListDeliverabilityReports(ctx, keyOf(c).ProjectID, strings.ToLower(strings.TrimSpace(c.Query("domain"))), kind, limit)
	if err != nil {
		h.log.ErrorContext(ctx, "list deliverability reports", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read deliverability reports. Try again shortly.")
		return
	}
	out := make([]deliverabilityReportJSON, 0, len(items))
	for _, item := range items {
		out = append(out, deliverabilityReportToJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

type deliverabilityReportRequest struct {
	Domain      string          `json:"domain"`
	Kind        string          `json:"kind"`
	PeriodStart string          `json:"period_start"`
	PeriodEnd   string          `json:"period_end"`
	Source      string          `json:"source"`
	Summary     json.RawMessage `json:"summary"`
	Payload     json.RawMessage `json:"payload"`
}

// createDeliverabilityReport imports one aggregate snapshot: a Google
// Postmaster CSV/JSON export summary or a seed-placement result. Reports are
// domain-level and never tied to a contact.
func (h *handlers) createDeliverabilityReport(c *gin.Context) {
	ctx := c.Request.Context()
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	var req deliverabilityReportRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	domain := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(req.Domain, ".")))
	if !domainName.MatchString(domain) {
		fail(c, http.StatusBadRequest, "invalid_request", "domain must be a DNS domain such as example.com.")
		return
	}
	if req.Kind != "postmaster" && req.Kind != "seed" {
		fail(c, http.StatusBadRequest, "invalid_request", "kind must be postmaster or seed.")
		return
	}
	start, err := time.Parse(time.RFC3339, strings.TrimSpace(req.PeriodStart))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "period_start must be an RFC 3339 timestamp.")
		return
	}
	end, err := time.Parse(time.RFC3339, strings.TrimSpace(req.PeriodEnd))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "period_end must be an RFC 3339 timestamp.")
		return
	}
	if end.Before(start) {
		fail(c, http.StatusBadRequest, "invalid_request", "period_end must not be before period_start.")
		return
	}
	if len(req.Source) > 200 {
		fail(c, http.StatusBadRequest, "invalid_request", "source must be at most 200 characters.")
		return
	}
	domains, err := h.store.ListDomains(ctx, keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(ctx, "list domains for deliverability report", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not verify the domain. Try again shortly.")
		return
	}
	registered := false
	for _, d := range domains {
		if strings.EqualFold(d.Name, domain) {
			registered = true
			break
		}
	}
	if !registered {
		fail(c, http.StatusUnprocessableEntity, "domain_not_registered", "Register the domain in this project before importing deliverability reports for it.")
		return
	}
	report, err := h.store.CreateDeliverabilityReport(ctx, keyOf(c).ProjectID, store.DeliverabilityReportInput{
		Domain: domain, Kind: req.Kind, PeriodStart: start, PeriodEnd: end,
		Source: strings.TrimSpace(req.Source), Summary: req.Summary, Payload: req.Payload,
	})
	if err != nil {
		h.log.ErrorContext(ctx, "create deliverability report", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the deliverability report. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, deliverabilityReportToJSON(report))
}
