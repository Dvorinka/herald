package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

// dmarcPeriodWindow reads the from/to period-overlap window (either may be
// absent). On a bad bound or an inverted window it writes the error and
// returns ok=false.
func dmarcPeriodWindow(c *gin.Context) (from, to *time.Time, ok bool) {
	for _, param := range []string{"from", "to"} {
		raw, present := c.GetQuery(param)
		if !present {
			continue
		}
		bound, err := parseCreatedBound(raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", param+" must be an RFC 3339 timestamp or YYYY-MM-DD.")
			return nil, nil, false
		}
		bound = bound.UTC()
		if param == "from" {
			from = &bound
		} else {
			to = &bound
		}
	}
	if from != nil && to != nil && from.After(*to) {
		fail(c, http.StatusBadRequest, "invalid_filter", "from must not be after to.")
		return nil, nil, false
	}
	return from, to, true
}

func dmarcReportJSON(r store.DmarcReport) gin.H {
	t := store.DmarcReportTotals(r)
	records := r.Records
	if records == nil {
		records = []store.DmarcRecord{}
	}
	policy := r.Policy
	if policy == nil {
		policy = map[string]string{}
	}
	return gin.H{
		"id":                     r.ID,
		"domain":                 r.Domain,
		"org_name":               r.OrgName,
		"report_id":              r.ReportID,
		"period_start":           r.PeriodStart,
		"period_end":             r.PeriodEnd,
		"inbound_id":             nullablePtrStr(r.InboundID),
		"policy":                 policy,
		"messages":               t.Messages,
		"spf_pass":               t.SPFPass,
		"dkim_pass":              t.DKIMPass,
		"aligned":                t.Aligned,
		"disposition_none":       t.DispositionNone,
		"disposition_quarantine": t.DispositionQuarantine,
		"disposition_reject":     t.DispositionReject,
		"records":                records,
		"created_at":             r.CreatedAt,
	}
}

func nullablePtrStr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func (h *handlers) listDmarcReports(c *gin.Context) {
	domain, ok := queryDomain(c)
	if !ok {
		return
	}
	from, to, ok := dmarcPeriodWindow(c)
	if !ok {
		return
	}
	reports, next, err := h.store.ListDmarcReports(c.Request.Context(), keyOf(c).ProjectID, store.DmarcFilter{
		Domain: domain, From: from, To: to, Cursor: c.Query("cursor"), Limit: pageLimit(c),
	})
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list dmarc reports", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list DMARC reports. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, r := range reports {
		data = append(data, dmarcReportJSON(r))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getDmarcSummary(c *gin.Context) {
	domain, ok := queryDomain(c)
	if !ok {
		return
	}
	rangeName := ""
	if raw, present := c.GetQuery("range"); present {
		if raw != "24h" && raw != "7d" && raw != "30d" {
			fail(c, http.StatusBadRequest, "invalid_filter", "range must be 24h, 7d or 30d.")
			return
		}
		rangeName = raw
	}
	fromBound, toBound, ok := dmarcPeriodWindow(c)
	if !ok {
		return
	}
	now := time.Now()
	start, end, effectiveRange, err := store.DmarcSummaryWindow(rangeName, fromBound, toBound, now)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "dmarc summary window", "error", err)
		fail(c, http.StatusBadRequest, "invalid_filter", "range must be 24h, 7d or 30d.")
		return
	}
	// An explicit bound pair leaves the other side open-ended in the list
	// semantics; the summary window closes it at now (start) or at the
	// range end so `from`/`to` in the response are always real instants.
	domains, err := h.store.DmarcDomainSummaries(c.Request.Context(), keyOf(c).ProjectID, domain, start, end)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read dmarc summary", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read DMARC reports. Try again shortly.")
		return
	}
	rows := []gin.H{}
	for _, d := range domains {
		sources := []gin.H{}
		for _, src := range d.TopFailingSources {
			sources = append(sources, gin.H{
				"source_ip": src.SourceIP, "header_from": src.HeaderFrom, "messages": src.Messages,
			})
		}
		rows = append(rows, gin.H{
			"domain":                 d.Domain,
			"reports":                d.Reports,
			"messages":               d.Totals.Messages,
			"spf_pass":               d.Totals.SPFPass,
			"dkim_pass":              d.Totals.DKIMPass,
			"aligned":                d.Totals.Aligned,
			"disposition_none":       d.Totals.DispositionNone,
			"disposition_quarantine": d.Totals.DispositionQuarantine,
			"disposition_reject":     d.Totals.DispositionReject,
			"top_failing_sources":    sources,
		})
	}
	body := gin.H{
		"from":    start,
		"to":      end,
		"domains": rows,
	}
	if effectiveRange != "" {
		body["range"] = effectiveRange
	} else {
		body["range"] = nil
	}
	c.JSON(http.StatusOK, body)
}

func (h *handlers) registerDmarcRoutes(v1 *gin.RouterGroup) {
	v1.GET("/dmarc/reports", need(apikey.DmarcRead), h.listDmarcReports)
	v1.GET("/dmarc/summary", need(apikey.DmarcRead), h.getDmarcSummary)
}
