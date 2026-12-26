package outbox

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/store"
)

// Tracking injection happens on the worker's copy of the email, at
// provider handoff: the stored row keeps the sender's original HTML, and
// retries re-derive the same links from the same tokens' claims (new
// signatures per attempt are harmless — both verify).

func isHTMLSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '\f':
		return true
	}
	return false
}

// rewriteStartTagHref rewrites href attribute values on one start tag while
// preserving every other byte (attribute order, quoting, case and entities
// on untouched attributes). It handles double-, single-quoted and unquoted
// values; rewrite receives the raw attribute value and returns either the
// exact original bytes or a replacement.
func rewriteStartTagHref(raw string, rewrite func(string) string) string {
	if len(raw) < 2 || raw[0] != '<' {
		return raw
	}
	i := 1
	for i < len(raw) && !isHTMLSpace(raw[i]) && raw[i] != '>' && raw[i] != '/' {
		i++
	}
	var b strings.Builder
	last := 0
	for i < len(raw) {
		for i < len(raw) && isHTMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] == '>' || raw[i] == '/' {
			break
		}
		nameStart := i
		for i < len(raw) && !isHTMLSpace(raw[i]) && raw[i] != '=' && raw[i] != '>' && raw[i] != '/' {
			i++
		}
		nameEnd := i
		if nameEnd == nameStart {
			i++
			continue
		}
		for i < len(raw) && isHTMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] != '=' {
			continue
		}
		i++ // '='
		for i < len(raw) && isHTMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) {
			break
		}
		valStart, valEnd := i, i
		if raw[i] == '"' || raw[i] == '\'' {
			quote := raw[i]
			valStart = i + 1
			i++
			for i < len(raw) && raw[i] != quote {
				i++
			}
			valEnd = i
			if i < len(raw) {
				i++
			}
		} else {
			for i < len(raw) && !isHTMLSpace(raw[i]) && raw[i] != '>' {
				i++
			}
			valEnd = i
		}
		if !strings.EqualFold(raw[nameStart:nameEnd], "href") {
			continue
		}
		oldVal := raw[valStart:valEnd]
		newVal := rewrite(oldVal)
		if newVal != oldVal {
			b.WriteString(raw[last:valStart])
			b.WriteString(newVal)
			last = valEnd
		}
	}
	if b.Len() == 0 {
		return raw
	}
	b.WriteString(raw[last:])
	return b.String()
}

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
	publicBase := strings.TrimRight(w.publicURL, "/")
	rewrite := func(rawHref string) string {
		mHref := html.UnescapeString(rawHref)
		u, err := url.Parse(mHref)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return rawHref
		}
		if publicBase != "" && strings.HasPrefix(mHref, publicBase+"/t/") {
			return rawHref
		}
		if customBase != "" && strings.HasPrefix(mHref, customBase+"/t/") {
			return rawHref
		}
		tok := optintoken.Mint(keyBytes, 180*24*time.Hour, optintoken.Claims{
			Purpose: optintoken.PurposeClick, ProjectID: e.ProjectID, EmailID: e.ID, URL: mHref,
		})
		return html.EscapeString(base + "/t/c/" + tok)
	}
	openTok := optintoken.Mint(keyBytes, 180*24*time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeOpen, ProjectID: e.ProjectID, EmailID: e.ID,
	})
	pixel := `<img src="` + base + "/t/o/" + openTok + `.gif" width="1" height="1" alt="" style="display:none">`

	htmlStr := *e.HTML
	z := html.NewTokenizer(strings.NewReader(htmlStr))
	var b strings.Builder
	b.Grow(len(htmlStr) + len(pixel))
	inserted := false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if !errors.Is(z.Err(), io.EOF) {
				b.Write(z.Raw())
			}
			break
		}
		raw := string(z.Raw())
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, _ := z.TagName()
			switch strings.ToLower(string(tag)) {
			case "a", "area":
				b.WriteString(rewriteStartTagHref(raw, rewrite))
			default:
				b.WriteString(raw)
			}
		case html.EndTagToken:
			tag, _ := z.TagName()
			if !inserted && strings.EqualFold(string(tag), "body") {
				b.WriteString(pixel)
				inserted = true
			}
			b.WriteString(raw)
		default:
			b.WriteString(raw)
		}
	}
	if !inserted {
		b.WriteString(pixel)
	}
	e.HTML = ptrString(b.String())
	return e
}

func ptrString(s string) *string { return &s }
