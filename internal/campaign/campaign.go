// Package campaign holds the pure rules marketing email must follow: the
// legal footer, link attribution, and the content checks run before a
// broadcast starts. It reads no database and makes no network calls.
package campaign

import (
	"html"
	"net/url"
	"strings"

	"github.com/Dvorinka/herald/internal/htmllink"
)

// Identity is who the message legally comes from.
type Identity struct {
	Name          string
	PostalAddress string
	PrivacyURL    string
	Locale        string // en | cs
}

// Links are the recipient's signed consent links; empty when the instance
// has no public URL.
type Links struct {
	Unsubscribe string
	Preferences string
}

type footerWords struct{ unsubscribe, preferences, privacy string }

var footerText = map[string]footerWords{
	"en": {"Unsubscribe", "Email preferences", "Privacy policy"},
	"cs": {"Odhlásit odběr", "Nastavení e-mailů", "Ochrana osobních údajů"},
}

func words(locale string) footerWords {
	if w, ok := footerText[locale]; ok {
		return w
	}
	return footerText["en"]
}

// HasUnsubscribe reports whether body already carries one of the consent
// links, in plain or HTML-escaped form.
func HasUnsubscribe(body string, l Links) bool {
	for _, u := range []string{l.Unsubscribe, l.Preferences} {
		if u != "" && (strings.Contains(body, u) || strings.Contains(body, html.EscapeString(u))) {
			return true
		}
	}
	return false
}

// AddFooter appends what the template left out: the sender's identity and
// the consent links. A template that already carries both is unchanged.
func AddFooter(htmlBody, textBody *string, id Identity, l Links) (*string, *string) {
	w := words(id.Locale)
	sender := make([]string, 0, 2)
	if id.PostalAddress != "" {
		if id.Name != "" {
			sender = append(sender, id.Name)
		}
		// A multi-line address becomes one line in the footer.
		sender = append(sender, strings.Join(strings.FieldsFunc(id.PostalAddress, func(r rune) bool { return r == '\n' || r == '\r' }), ", "))
	}
	if htmlBody != nil {
		var lines []string
		if len(sender) > 0 && !strings.Contains(*htmlBody, html.EscapeString(id.PostalAddress)) {
			lines = append(lines, html.EscapeString(strings.Join(sender, ", ")))
		}
		if l.Unsubscribe != "" && !HasUnsubscribe(*htmlBody, l) {
			link := func(u, label string) string {
				return `<a href="` + html.EscapeString(u) + `" style="color:inherit;text-decoration:underline">` + html.EscapeString(label) + `</a>`
			}
			parts := []string{link(l.Unsubscribe, w.unsubscribe), link(l.Preferences, w.preferences)}
			if id.PrivacyURL != "" {
				parts = append(parts, link(id.PrivacyURL, w.privacy))
			}
			lines = append(lines, strings.Join(parts, " &middot; "))
		}
		if len(lines) > 0 {
			footer := `<div style="margin:32px auto 0;padding:16px;max-width:600px;font-family:Arial,sans-serif;font-size:12px;line-height:1.6;color:#666666;text-align:center">` +
				strings.Join(lines, "<br>") + `</div>`
			out := *htmlBody + footer
			if i := strings.LastIndex(strings.ToLower(*htmlBody), "</body>"); i >= 0 && len(strings.ToLower(*htmlBody)) == len(*htmlBody) {
				out = (*htmlBody)[:i] + footer + (*htmlBody)[i:]
			}
			htmlBody = &out
		}
	}
	if textBody != nil {
		var lines []string
		if len(sender) > 0 && !strings.Contains(*textBody, id.PostalAddress) {
			lines = append(lines, strings.Join(sender, ", "))
		}
		if l.Unsubscribe != "" && !HasUnsubscribe(*textBody, l) {
			lines = append(lines, w.unsubscribe+": "+l.Unsubscribe, w.preferences+": "+l.Preferences)
			if id.PrivacyURL != "" {
				lines = append(lines, w.privacy+": "+id.PrivacyURL)
			}
		}
		if len(lines) > 0 {
			out := strings.TrimRight(*textBody, "\n") + "\n\n-- \n" + strings.Join(lines, "\n") + "\n"
			textBody = &out
		}
	}
	return htmlBody, textBody
}

// UTM is the campaign attribution added to web links.
type UTM struct {
	Source   string `json:"source"`
	Medium   string `json:"medium"`
	Campaign string `json:"campaign"`
}

// Apply adds the parameters to every http(s) link in the HTML body. Links
// that already carry a utm_ parameter and links under skipPrefix (herald's
// own consent pages) keep their author's value.
func (u UTM) Apply(doc, skipPrefix string) string {
	extra := make([]string, 0, 3)
	for _, kv := range [][2]string{{"utm_source", u.Source}, {"utm_medium", u.Medium}, {"utm_campaign", u.Campaign}} {
		if kv[1] != "" {
			extra = append(extra, kv[0]+"="+url.QueryEscape(kv[1]))
		}
	}
	if len(extra) == 0 {
		return doc
	}
	add := strings.Join(extra, "&")
	return htmllink.Rewrite(doc, func(href string) string {
		p, err := url.Parse(href)
		if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" ||
			(skipPrefix != "" && strings.HasPrefix(href, skipPrefix+"/")) {
			return href
		}
		for k := range p.Query() {
			if strings.HasPrefix(strings.ToLower(k), "utm_") {
				return href
			}
		}
		// Appended textually so a signed or order-sensitive query survives.
		if p.RawQuery != "" {
			p.RawQuery += "&"
		}
		p.RawQuery += add
		return p.String()
	})
}
