package api

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

// auditTypeSet and auditTypeNamespaces close the audit catalog for the
// ?type= filter: an exact type must be a known audit type, and a
// prefix.* filter must name an audit namespace (member.*, apikey.*,
// settings.*, …). Anything else is 400 invalid_filter, the same answer
// listEvents gives for an unknown exact system type.
var auditTypeSet = func() map[string]bool {
	m := make(map[string]bool, len(store.AuditTypes))
	for _, t := range store.AuditTypes {
		m[t] = true
	}
	return m
}()

var auditTypeNamespaces = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range store.AuditTypes {
		if ns, _, ok := strings.Cut(t, "."); ok {
			m[ns] = true
		}
	}
	return m
}()

func validAuditTypeFilter(t string) bool {
	if t == "" {
		return true
	}
	if strings.HasSuffix(t, ".*") {
		return auditTypeNamespaces[strings.TrimSuffix(t, ".*")]
	}
	return auditTypeSet[t]
}

// auditJSON renders one audit-log row: the event shape plus the source
// IP and the raw event data (target name, new values). Secrets never
// enter audit data at insert time, so the object is safe to expose to
// the admin scope this route requires.
func auditJSON(e store.Event) gin.H {
	out := eventJSON(e)
	out["data"] = e.Data
	return out
}

// listAuditLog reads the project's admin-action events, newest first,
// cursor-paginated. The route is admin-only; the project comes from
// the authenticated key or session as everywhere else.
func (h *handlers) listAuditLog(c *gin.Context) {
	typ := c.Query("type")
	if !validAuditTypeFilter(typ) {
		fail(c, http.StatusBadRequest, "invalid_filter", "That audit type is not in the catalog.")
		return
	}
	f := store.AuditFilter{Type: typ, ActorType: c.Query("actor_type"), ActorID: c.Query("actor_id")}
	if f.ActorType != "" && f.ActorType != "user" && f.ActorType != "api_key" {
		fail(c, http.StatusBadRequest, "invalid_filter", "actor_type must be user or api_key.")
		return
	}
	if raw := c.Query("from"); raw != "" {
		from, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", "from must be an RFC 3339 timestamp.")
			return
		}
		f.From = from
	}
	if raw := c.Query("to"); raw != "" {
		to, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", "to must be an RFC 3339 timestamp.")
			return
		}
		f.To = to
	}
	if !f.From.IsZero() && !f.To.IsZero() && f.From.After(f.To) {
		fail(c, http.StatusBadRequest, "invalid_filter", "from must not be after to.")
		return
	}
	events, next, err := h.store.ListAuditEvents(c.Request.Context(), keyOf(c).ProjectID, f, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list the audit log. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, e := range events {
		data = append(data, auditJSON(e))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) registerAuditRoutes(v1 *gin.RouterGroup) {
	v1.GET("/audit-log", need(apikey.AuditAdmin), h.listAuditLog)
	v1.GET("/audit-log/export", need(apikey.AuditAdmin), h.exportAuditLog)
	v1.GET("/audit-log/verify", need(apikey.AuditAdmin), h.verifyAuditLog)
}

func (h *handlers) verifyAuditLog(c *gin.Context) {
	checked, err := h.store.VerifyAuditChain(c.Request.Context())
	if err != nil {
		if strings.Contains(err.Error(), "prev_hash") || strings.Contains(err.Error(), "hash mismatch") || strings.Contains(err.Error(), "out of order") {
			c.JSON(http.StatusOK, gin.H{"ok": false, "checked_records": checked, "error": err.Error()})
			return
		}
		h.log.ErrorContext(c.Request.Context(), "verify audit chain", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not verify the audit log. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "checked_records": checked})
}

// csvSafeField neutralizes spreadsheet formula injection: a field whose
// first character is one of = + - @ TAB CR gets a leading apostrophe so
// spreadsheet apps treat it as text ("=CMD()" -> "'=CMD()").
func csvSafeField(v string) string {
	if v == "" {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	}
	return v
}

func auditRecordJSON(r store.AuditRecord) map[string]any {
	details := r.Details
	if len(details) == 0 {
		details = json.RawMessage("{}")
	}
	return map[string]any{
		"seq": r.Seq, "id": r.ID,
		"organization_id": nullablePtrStr(r.OrganizationID),
		"project_id":      nullablePtrStr(r.ProjectID),
		"actor_type":      r.ActorType, "actor_id": r.ActorID,
		"actor_name": r.ActorName, "actor_ip": r.ActorIP,
		"action": r.Action, "resource_type": r.ResourceType, "resource_id": r.ResourceID,
		"details": details, "prev_hash": store.HashHex(r.PrevHash),
		"record_hash": store.HashHex(r.RecordHash), "created_at": r.CreatedAt,
	}
}

// parseAuditExportFilter reads the shared export query params (format
// is returned separately). It writes the error response itself and
// reports false when the request is invalid.
func parseAuditExportFilter(c *gin.Context, f *store.AuditRecordFilter) (string, bool) {
	format := c.Query("format")
	if format == "" {
		format = "jsonl"
	}
	if format != "jsonl" && format != "csv" {
		fail(c, http.StatusBadRequest, "invalid_filter", "format must be jsonl or csv.")
		return "", false
	}
	limit := 200
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1000 {
			fail(c, http.StatusBadRequest, "invalid_filter", "limit must be between 1 and 1000.")
			return "", false
		}
		limit = n
	}
	f.Limit = limit
	f.Action = c.Query("action")
	f.Cursor = c.Query("cursor")
	if raw := c.Query("from"); raw != "" {
		from, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", "from must be an RFC 3339 timestamp.")
			return "", false
		}
		f.From = from
	}
	if raw := c.Query("to"); raw != "" {
		to, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_filter", "to must be an RFC 3339 timestamp.")
			return "", false
		}
		f.To = to
	}
	if !f.From.IsZero() && !f.To.IsZero() && f.From.After(f.To) {
		fail(c, http.StatusBadRequest, "invalid_filter", "from must not be after to.")
		return "", false
	}
	return format, true
}

// writeAuditRecordsExport renders one audit export page as JSONL
// (default) or CSV, shared by the project-scoped and operator exports.
func writeAuditRecordsExport(c *gin.Context, records []store.AuditRecord, next, format string) {
	if next != "" {
		c.Header("X-Next-Cursor", next)
	}
	if format == "csv" {
		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		_ = w.Write([]string{"seq", "id", "organization_id", "project_id", "actor_type", "actor_id", "actor_name", "actor_ip", "action", "resource_type", "resource_id", "details", "prev_hash", "record_hash", "created_at"})
		for _, r := range records {
			details := r.Details
			if len(details) == 0 {
				details = json.RawMessage("{}")
			}
			row := []string{strconv.FormatInt(r.Seq, 10), r.ID, strOrEmpty(r.OrganizationID), strOrEmpty(r.ProjectID),
				r.ActorType, r.ActorID, r.ActorName, r.ActorIP, r.Action, r.ResourceType, r.ResourceID,
				string(details), store.HashHex(r.PrevHash), store.HashHex(r.RecordHash), r.CreatedAt.Format(time.RFC3339Nano)}
			for i := range row {
				row[i] = csvSafeField(row[i])
			}
			_ = w.Write(row)
		}
		w.Flush()
		c.Header("Content-Disposition", `attachment; filename="audit-log.csv"`)
		c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
		return
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, r := range records {
		_ = enc.Encode(auditRecordJSON(r))
	}
	c.Header("Content-Disposition", `attachment; filename="audit-log.jsonl"`)
	c.Data(http.StatusOK, "application/x-ndjson", buf.Bytes())
}

// operatorTokenEnv reads the operator token for the instance audit
// export. A package var so tests can stub it without env mutation.
var operatorTokenEnv = func() string { return os.Getenv("HERALD_OPERATOR_TOKEN") }

// exportInstanceAuditLog streams the whole durable chain — including
// instance-scoped records (oidc.login, project_id NULL) and records of
// deleted projects — guarded by the operator token
// (HERALD_OPERATOR_TOKEN, X-Herald-Operator-Token header). Unconfigured
// is 404 (the route does not exist without a token); a missing or wrong
// token is 403. It is deliberately not on the API-key/session group:
// the operator token is the only credential.
func (h *handlers) exportInstanceAuditLog(c *gin.Context) {
	expected := operatorTokenEnv()
	if expected == "" {
		fail(c, http.StatusNotFound, "not_found", "This route does not exist on this instance.")
		return
	}
	if !h.allowAttemptSurface(c, "operator_audit:"+c.ClientIP(), loginIPLimit, "operator_audit") {
		return
	}
	provided := c.GetHeader("X-Herald-Operator-Token")
	expSum := sha256.Sum256([]byte(expected))
	provSum := sha256.Sum256([]byte(provided))
	if subtle.ConstantTimeCompare(expSum[:], provSum[:]) != 1 {
		h.metrics.RecordAuthFailure("invalid_operator_token")
		fail(c, http.StatusForbidden, "invalid_operator_token", "This operator token is not valid.")
		return
	}
	f := store.AuditRecordFilter{ProjectID: c.Query("project_id"), OrganizationID: c.Query("organization_id")}
	format, ok := parseAuditExportFilter(c, &f)
	if !ok {
		return
	}
	records, next, err := h.store.ListInstanceAuditRecords(c.Request.Context(), f)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export the audit log. Try again shortly.")
		return
	}
	writeAuditRecordsExport(c, records, next, format)
}

func (h *handlers) registerOperatorAuditRoutes(r *gin.Engine) {
	r.GET("/v1/instance/audit-log/export", h.exportInstanceAuditLog)
}

// exportAuditLog streams the durable hash-chained records for this
// project, oldest first, as JSONL (default) or CSV. Same admin scope as
// the audit log read; X-Next-Cursor carries the page cursor when more
// rows exist. Strictly project-scoped: instance-scoped and
// deleted-project records are available only from the operator export.
func (h *handlers) exportAuditLog(c *gin.Context) {
	f := store.AuditRecordFilter{ProjectID: keyOf(c).ProjectID}
	format, ok := parseAuditExportFilter(c, &f)
	if !ok {
		return
	}
	records, next, err := h.store.ListAuditRecords(c.Request.Context(), f)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export the audit log. Try again shortly.")
		return
	}
	writeAuditRecordsExport(c, records, next, format)
}

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
