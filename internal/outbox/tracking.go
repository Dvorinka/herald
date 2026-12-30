package outbox

import (
	"context"
	"errors"
	"io"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/Dvorinka/herald/internal/htmllink"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/tracking"
)

// Tracking injection happens on the worker's copy of the email, at
// provider handoff: the stored row keeps the sender's original HTML, and
// retries re-derive the same links from the same tokens' claims (new
// signatures per attempt are harmless — both verify).

// Internal tracking control headers, stripped before provider handoff.
const (
	headerNoTrack = "X-Herald-No-Track"
	headerTrack   = "X-Herald-Track"
)

// parseTrackOverride reads the per-message X-Herald-Track header, e.g.
// "open=off,click=on,plaintext=off". Unknown keys and values are ignored.
// Overrides can only narrow the project's opt-in, never widen it.
func parseTrackOverride(v string) (open, click, plaintext *bool) {
	for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' }) {
		key, val, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		var b bool
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "on", "true", "yes", "1":
			b = true
		case "off", "false", "no", "0":
			b = false
		default:
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "open":
			open = &b
		case "click":
			click = &b
		case "plaintext":
			plaintext = &b
		}
	}
	return open, click, plaintext
}

// stripTrackingHeaders returns headers without the internal tracking
// headers and reports whether the message opted out.
func stripTrackingHeaders(in map[string]string) (map[string]string, bool) {
	optOut := false
	found := false
	for k := range in {
		if strings.EqualFold(k, headerNoTrack) {
			optOut = true
			found = true
		} else if strings.EqualFold(k, headerTrack) {
			found = true
		}
	}
	if !found {
		return in, false
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if strings.EqualFold(k, headerNoTrack) || strings.EqualFold(k, headerTrack) {
			continue
		}
		out[k] = v
	}
	return out, optOut
}

func headerValueFold(in map[string]string, name string) string {
	for k, v := range in {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// applyTracking strips the internal tracking control headers and, when the
// project opted in, injects the requested collection points: the open pixel
// when open tracking is on, HTML click rewriting when click tracking is on,
// and plain-text link rewriting when both click and plaintext tracking are
// on. A per-message X-Herald-No-Track header (or X-Herald-Track open=off)
// opts out; overrides only narrow the project settings. Links use the
// project's verified custom tracking domain (https://<domain>/t/...) when
// one is verified, else the instance public URL; an unverified or absent
// domain falls back to the instance host. With neither, mail goes out
// untracked.
func (w *Worker) applyTracking(ctx context.Context, e store.Email) store.Email {
	rawTrack := headerValueFold(e.Headers, headerTrack)
	headers, optOut := stripTrackingHeaders(e.Headers)
	e.Headers = headers
	if optOut {
		return e
	}
	if e.HTML == nil || *e.HTML == "" {
		if e.Text == nil || *e.Text == "" {
			return e
		}
	}
	ts, err := w.store.ResolveTrackingSettings(ctx, e.ProjectID, senderDomainOf(e.Sender))
	if err != nil || (!ts.Open && !ts.Click) {
		return e
	}
	open, click := ts.Open, ts.Click
	plaintext := ts.Plaintext && ts.Click
	if rawTrack != "" {
		o, c, p := parseTrackOverride(rawTrack)
		if o != nil && !*o {
			open = false
		}
		if c != nil && !*c {
			click = false
		}
		if p != nil && !*p {
			plaintext = false
		}
	}
	if !open && !click {
		return e
	}
	openContact, clickContact := "", ""
	if ts.RequireConsent {
		emails := make([]string, 0, len(e.Recipients))
		for _, r := range e.Recipients {
			if r.Address != "" {
				emails = append(emails, r.Address)
			}
		}
		if open {
			ok, cid, err := w.store.RecipientsConsent(ctx, e.ProjectID, emails, "tracking.open")
			if err != nil {
				w.log.WarnContext(ctx, "tracking consent lookup failed", "email_id", e.ID, "error", err)
				ok = false
			}
			if !ok {
				open = false
			} else {
				openContact = cid
			}
		}
		if click {
			ok, cid, err := w.store.RecipientsConsent(ctx, e.ProjectID, emails, "tracking.click")
			if err != nil {
				w.log.WarnContext(ctx, "tracking consent lookup failed", "email_id", e.ID, "error", err)
				ok = false
			}
			if !ok {
				click = false
			} else {
				clickContact = cid
			}
		}
		if !open && !click {
			return e
		}
	}
	base := tracking.Base(ts, w.publicURL)
	if base == "" {
		return e
	}
	publicBase := strings.TrimRight(w.publicURL, "/")
	key := tracking.SigningKey(w.secretKeyring, w.secretKey)
	keyBytes := key[:]
	mintURL := func(rawHref, label string) (string, bool) {
		u, err := url.Parse(rawHref)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return rawHref, false
		}
		if tracking.SkipURL(rawHref, base, publicBase) {
			return rawHref, false
		}
		linkID := ""
		if link, err := w.store.EnsureTrackingLink(ctx, e.ProjectID, "email", e.ID, "email", rawHref, label); err != nil {
			w.log.WarnContext(ctx, "tracking link store failed", "email_id", e.ID, "error", err)
		} else {
			linkID = link.ID
		}
		tok := optintoken.Mint(keyBytes, 180*24*time.Hour, optintoken.Claims{
			Purpose: optintoken.PurposeClick, ProjectID: e.ProjectID, ContactID: clickContact,
			EmailID: e.ID, URL: rawHref, Label: label, LinkID: linkID, Channel: "email",
		})
		return base + "/t/c/" + tok, true
	}
	rewriteHTML := func(rawHref, label string) string {
		next, ok := mintURL(html.UnescapeString(rawHref), label)
		if !ok {
			return rawHref
		}
		return html.EscapeString(next)
	}

	htmlStr := *e.HTML
	if htmlStr != "" {
		pixel := ""
		if open {
			openTok := optintoken.Mint(keyBytes, 180*24*time.Hour, optintoken.Claims{
				Purpose: optintoken.PurposeOpen, ProjectID: e.ProjectID, ContactID: openContact, EmailID: e.ID, Channel: "email",
			})
			pixel = `<img src="` + base + "/t/o/" + openTok + `.gif" width="1" height="1" alt="" style="display:none">`
		}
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
					if click {
						if _, noTrack := htmllink.Attr(raw, "data-herald-no-track"); !noTrack {
							label, _ := htmllink.Attr(raw, "data-herald-label")
							raw = htmllink.RewriteStartTag(raw, func(v string) string {
								return rewriteHTML(v, label)
							})
						}
					}
					b.WriteString(raw)
				default:
					b.WriteString(raw)
				}
			case html.EndTagToken:
				tag, _ := z.TagName()
				if !inserted && pixel != "" && strings.EqualFold(string(tag), "body") {
					b.WriteString(pixel)
					inserted = true
				}
				b.WriteString(raw)
			default:
				b.WriteString(raw)
			}
		}
		if pixel != "" && !inserted {
			b.WriteString(pixel)
		}
		e.HTML = ptrString(b.String())
	}
	if click && plaintext && e.Text != nil && *e.Text != "" {
		e.Text = ptrString(tracking.RewriteTextURLs(*e.Text, func(raw string) string {
			next, ok := mintURL(raw, "")
			if !ok {
				return raw
			}
			return next
		}))
	}
	return e
}

func ptrString(s string) *string { return &s }

// senderDomainOf extracts the sending domain used to resolve per-domain
// tracking overrides. Unparseable senders inherit the project settings.
func senderDomainOf(sender string) string {
	addr := strings.TrimSpace(sender)
	if parsed, err := mail.ParseAddress(addr); err == nil {
		addr = parsed.Address
	}
	at := strings.LastIndex(addr, "@")
	if at < 0 || at == len(addr)-1 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(addr[at+1:]))
}
