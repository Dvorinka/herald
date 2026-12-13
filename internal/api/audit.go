package api

import (
	"errors"
	"net/http"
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
}
