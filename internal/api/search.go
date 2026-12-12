package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

const searchGroupLimit = 5

// searchProject is the ui.md §7 Search row: one substring across the four
// palette groups, capped at five per group. Emails reuse the list `q`
// semantics; inbound gets the same plain-substring treatment here (the list
// read itself gains no new filter on this lineage).
func (h *handlers) searchProject(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		fail(c, http.StatusBadRequest, "invalid_query", "q is required and must not be blank.")
		return
	}
	projectID := keyOf(c).ProjectID
	ctx := c.Request.Context()

	emails, _, err := h.store.ListEmails(ctx, projectID, store.EmailFilter{Q: q, Limit: searchGroupLimit})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Search failed. Try again shortly.")
		return
	}
	inbound, _, err := h.store.ListInbound(ctx, projectID, store.InboundFilter{Q: q, Limit: searchGroupLimit})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Search failed. Try again shortly.")
		return
	}
	suppressions, _, err := h.store.ListSuppressions(ctx, projectID, "", q, "", searchGroupLimit)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Search failed. Try again shortly.")
		return
	}
	domains, err := h.store.ListDomains(ctx, projectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Search failed. Try again shortly.")
		return
	}

	emailOut := []gin.H{}
	for _, e := range emails {
		emailOut = append(emailOut, emailSummary(e))
	}
	inboundOut := []gin.H{}
	for _, m := range inbound {
		inboundOut = append(inboundOut, inboundSummary(m))
	}
	suppressionOut := []gin.H{}
	for _, s := range suppressions {
		suppressionOut = append(suppressionOut, suppressionJSON(s))
	}
	lowerQ := strings.ToLower(q)
	domainOut := []gin.H{}
	for _, d := range domains {
		if len(domainOut) >= searchGroupLimit {
			break
		}
		if strings.Contains(strings.ToLower(d.Name), lowerQ) {
			domainOut = append(domainOut, h.domainJSON(d, h.domainFoundCount(d)))
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"emails": emailOut, "inbound": inboundOut,
		"suppressions": suppressionOut, "domains": domainOut,
	})
}

func (h *handlers) registerSearchRoutes(v1 *gin.RouterGroup) {
	v1.GET("/search", need(apikey.Read), h.searchProject)
}
