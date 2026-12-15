package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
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

// exportAuditLog streams the durable hash-chained records for this
// project, oldest first, as JSONL (default) or CSV. Same admin scope as
// the audit log read; X-Next-Cursor carries the page cursor when more
// rows exist.
func (h *handlers) exportAuditLog(c *gin.Context) {
	format := c.Query("format")
	if format == "" {
		format = "jsonl"
	}
	if format != "jsonl" && format != "csv" {
		fail(c, http.StatusBadRequest, "invalid_filter", "format must be jsonl or csv.")
		return
	}
	limit := 200
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1000 {
			fail(c, http.StatusBadRequest, "invalid_filter", "limit must be between 1 and 1000.")
			return
		}
		limit = n
	}
	f := store.AuditRecordFilter{ProjectID: keyOf(c).ProjectID, Action: c.Query("action"), Cursor: c.Query("cursor"), Limit: limit}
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
	records, next, err := h.store.ListAuditRecords(c.Request.Context(), f)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export the audit log. Try again shortly.")
		return
	}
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

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
