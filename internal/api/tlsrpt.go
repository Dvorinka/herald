package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

func tlsrptReportJSON(r store.TlsrptReport) gin.H {
	failures := r.Failures
	if failures == nil {
		failures = []store.TlsrptFailure{}
	}
	policyString := r.PolicyString
	if policyString == nil {
		policyString = []string{}
	}
	return gin.H{
		"id":                      r.ID,
		"policy_domain":           r.PolicyDomain,
		"org_name":                r.OrgName,
		"report_id":               r.ReportID,
		"period_start":            r.PeriodStart,
		"period_end":              r.PeriodEnd,
		"inbound_id":              nullablePtrStr(r.InboundID),
		"policy_string":           policyString,
		"failure_count":           len(failures),
		"failures_by_result_type": r.FailureCountsByResultType(),
		"failures":                failures,
		"created_at":              r.CreatedAt,
	}
}

func (h *handlers) listTlsrptReports(c *gin.Context) {
	domain, ok := queryDomain(c)
	if !ok {
		return
	}
	from, to, ok := dmarcPeriodWindow(c)
	if !ok {
		return
	}
	reports, next, err := h.store.ListTlsrptReports(c.Request.Context(), keyOf(c).ProjectID, store.TlsrptFilter{
		Domain: domain, From: from, To: to, Cursor: c.Query("cursor"), Limit: pageLimit(c),
	})
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list tlsrpt reports", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list TLS-RPT reports. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, r := range reports {
		data = append(data, tlsrptReportJSON(r))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) registerTlsrptRoutes(v1 *gin.RouterGroup) {
	v1.GET("/tlsrpt/reports", need(apikey.TlsrptRead), h.listTlsrptReports)
}
