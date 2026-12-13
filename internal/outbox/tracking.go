package outbox

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/store"
)

// Tracking injection happens on the worker's copy of the email, at
// provider handoff: the stored row keeps the sender's original HTML, and
// retries re-derive the same links from the same tokens' claims (new
// signatures per attempt are harmless — both verify).
//
// ponytail: link rewriting is regex-based over href attributes, not a full
// HTML parse. It handles the overwhelmingly common quoted-attribute forms;
// exotic markup (unquoted attrs, href in script strings) is left alone.

var hrefDouble = regexp.MustCompile(`(?i)(href\s*=\s*")([^"]*)(")`)
var hrefSingle = regexp.MustCompile(`(?i)(href\s*=\s*')([^']*)(')`)

// applyTracking strips the internal opt-out header and, when the project
// opted in, rewrites links through the click redirect and appends the
// open pixel. Links use the project's verified custom tracking domain
// (https://<domain>/t/...) when one is verified, else the instance public
// URL; an unverified or absent domain silently falls back to the instance
// host. With neither, mail goes out untracked.
func (w *Worker) applyTracking(ctx context.Context, e store.Email) store.Email {
	optOut := false
	for k := range e.Headers {
		if strings.EqualFold(k, "X-Herald-No-Track") {
			optOut = true
		}
	}
	if optOut {
		headers := make(map[string]string, len(e.Headers))
		for k, v := range e.Headers {
			if !strings.EqualFold(k, "X-Herald-No-Track") {
				headers[k] = v
			}
		}
		e.Headers = headers
	}
	if optOut || e.HTML == nil || *e.HTML == "" {
		return e
	}
	ts, err := w.store.TrackingSettings(ctx, e.ProjectID)
	if err != nil || !ts.Enabled {
		return e
	}
	base := strings.TrimRight(w.publicURL, "/")
	customBase := ""
	if ts.Domain != nil && *ts.Domain != "" && ts.Status == "verified" {
		customBase = "https://" + *ts.Domain
		base = customBase
	}
	if base == "" {
		return e
	}
	key := w.secretKey
	keyBytes := key[:]
	htmlStr := *e.HTML
	rewrite := func(mHref string) string {
		u, err := url.Parse(mHref)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return mHref
		}
		if strings.TrimRight(w.publicURL, "/") != "" && strings.HasPrefix(mHref, strings.TrimRight(w.publicURL, "/")+"/t/") {
			return mHref
		}
		if customBase != "" && strings.HasPrefix(mHref, customBase+"/t/") {
			return mHref
		}
		tok := optintoken.Mint(keyBytes, 180*24*time.Hour, optintoken.Claims{
			Purpose: optintoken.PurposeClick, ProjectID: e.ProjectID, EmailID: e.ID, URL: mHref,
		})
		return base + "/t/c/" + tok
	}
	htmlStr = hrefDouble.ReplaceAllStringFunc(htmlStr, func(m string) string {
		parts := hrefDouble.FindStringSubmatch(m)
		return parts[1] + rewrite(parts[2]) + parts[3]
	})
	htmlStr = hrefSingle.ReplaceAllStringFunc(htmlStr, func(m string) string {
		parts := hrefSingle.FindStringSubmatch(m)
		return parts[1] + rewrite(parts[2]) + parts[3]
	})
	openTok := optintoken.Mint(keyBytes, 180*24*time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeOpen, ProjectID: e.ProjectID, EmailID: e.ID,
	})
	pixel := `<img src="` + base + "/t/o/" + openTok + `.gif" width="1" height="1" alt="" style="display:none">`
	if i := strings.Index(strings.ToLower(htmlStr), "</body>"); i >= 0 {
		htmlStr = htmlStr[:i] + pixel + htmlStr[i:]
	} else {
		htmlStr += pixel
	}
	e.HTML = &htmlStr
	return e
}
