package api

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var searchIDPrefix = regexp.MustCompile(`^(em|in|sup|dom)_([0-9A-HJKMNP-TV-Za-hjkmnp-tv-z]+)$`)

// idPrefixForSearch reports the normalised id prefix when q looks like a
// herald id or a prefix of one (ui.md section 7: "with id-prefix
// detection"). Ids are `<type>_<26 Crockford base32 chars>`; the type part
// is lower-case and the body upper-case, so normalise both. A bare type
// prefix (`em_`) is not enough on its own: at least one body character is
// required, matching what a user pastes or starts typing.
func idPrefixForSearch(q string) (string, bool) {
	m := searchIDPrefix.FindStringSubmatch(q)
	if m == nil {
		return "", false
	}
	return m[1] + "_" + strings.ToUpper(m[2]), true
}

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

	// Id-prefix detection (ui.md section 7): when q is a herald id or a
	// prefix of one, id matches lead their group, ahead of substring hits,
	// so pasting an `em_…`/`in_…`/`sup_…`/`dom_…` id finds the row even
	// though its subject/sender never contained the id text.
	idPrefix := ""
	if prefix, ok := idPrefixForSearch(q); ok {
		idPrefix = prefix
		if strings.HasPrefix(prefix, "em_") {
			hits, err := h.store.EmailsByIDPrefix(ctx, projectID, prefix, searchGroupLimit)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Search failed. Try again shortly.")
				return
			}
			emails = mergeEmails(hits, emails)
		}
		if strings.HasPrefix(prefix, "in_") {
			hits, err := h.store.InboundByIDPrefix(ctx, projectID, prefix, searchGroupLimit)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Search failed. Try again shortly.")
				return
			}
			inbound = mergeInbound(hits, inbound)
		}
		if strings.HasPrefix(prefix, "sup_") {
			hits, err := h.store.SuppressionsByIDPrefix(ctx, projectID, prefix, searchGroupLimit)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Search failed. Try again shortly.")
				return
			}
			suppressions = mergeSuppressions(hits, suppressions)
		}
		if strings.HasPrefix(prefix, "dom_") {
			hits, err := h.store.DomainsByIDPrefix(ctx, projectID, prefix, searchGroupLimit)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Search failed. Try again shortly.")
				return
			}
			domains = mergeDomains(hits, domains)
		}
	}

	emailOut := []gin.H{}
	for _, e := range emails {
		if len(emailOut) >= searchGroupLimit {
			break
		}
		emailOut = append(emailOut, emailSummary(e))
	}
	inboundOut := []gin.H{}
	for _, m := range inbound {
		if len(inboundOut) >= searchGroupLimit {
			break
		}
		inboundOut = append(inboundOut, inboundSummary(m))
	}
	suppressionOut := []gin.H{}
	for _, s := range suppressions {
		if len(suppressionOut) >= searchGroupLimit {
			break
		}
		suppressionOut = append(suppressionOut, suppressionJSON(s))
	}
	lowerQ := strings.ToLower(q)
	domainOut := []gin.H{}
	for _, d := range domains {
		if len(domainOut) >= searchGroupLimit {
			break
		}
		if strings.Contains(strings.ToLower(d.Name), lowerQ) || (idPrefix != "" && strings.HasPrefix(d.ID, idPrefix)) {
			domainOut = append(domainOut, h.domainJSON(d, h.domainFoundCount(d)))
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"emails": emailOut, "inbound": inboundOut,
		"suppressions": suppressionOut, "domains": domainOut,
	})
}

// merge* prepend id-prefix hits to the substring hits, deduped by id, so
// an exact id pasted either way still yields the row exactly once, first.
func mergeEmails(first, rest []store.Email) []store.Email {
	seen := map[string]bool{}
	out := make([]store.Email, 0, len(first)+len(rest))
	for _, e := range append(first, rest...) {
		if !seen[e.ID] {
			seen[e.ID] = true
			out = append(out, e)
		}
	}
	return out
}

func mergeInbound(first, rest []store.InboundMessage) []store.InboundMessage {
	seen := map[string]bool{}
	out := make([]store.InboundMessage, 0, len(first)+len(rest))
	for _, m := range append(first, rest...) {
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	return out
}

func mergeSuppressions(first, rest []store.Suppression) []store.Suppression {
	seen := map[string]bool{}
	out := make([]store.Suppression, 0, len(first)+len(rest))
	for _, s := range append(first, rest...) {
		if !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s)
		}
	}
	return out
}

func mergeDomains(first, rest []store.Domain) []store.Domain {
	seen := map[string]bool{}
	out := make([]store.Domain, 0, len(first)+len(rest))
	for _, d := range append(first, rest...) {
		if !seen[d.ID] {
			seen[d.ID] = true
			out = append(out, d)
		}
	}
	return out
}

func (h *handlers) registerSearchRoutes(v1 *gin.RouterGroup) {
	v1.GET("/search", need(apikey.SearchRead), h.searchProject)
}
