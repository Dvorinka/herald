package campaign

import (
	"strings"
	"testing"
)

func ptr(s string) *string { return &s }

func TestAddFooter(t *testing.T) {
	id := Identity{Name: "Acme <b>", PostalAddress: "Main 1\nPrague", PrivacyURL: "https://acme.test/p", Locale: "cs"}
	links := Links{Unsubscribe: "https://h.test/unsubscribe/t", Preferences: "https://h.test/preferences/t"}

	html, text := AddFooter(ptr("<html><body><p>Hi</p></body></html>"), ptr("Hi"), id, links)
	for _, want := range []string{links.Unsubscribe, "Acme &lt;b&gt;", "Prague", id.PrivacyURL} {
		if !strings.Contains(*html, want) {
			t.Errorf("html footer lacks %q: %s", want, *html)
		}
	}
	if strings.Contains(*html, "Acme <b>") {
		t.Error("the sender name was not escaped")
	}
	if strings.Index(*html, links.Unsubscribe) > strings.Index(*html, "</body>") {
		t.Error("the footer landed after </body>")
	}
	if !strings.Contains(*text, links.Unsubscribe) || !strings.Contains(*text, "Acme <b>") {
		t.Errorf("text footer: %s", *text)
	}
	if h, x := AddFooter(nil, ptr("Hi"), id, links); h != nil || x == nil {
		t.Error("a missing part must stay missing")
	}
}

func TestUTMApply(t *testing.T) {
	u := UTM{Source: "news letter", Campaign: "spring"}
	for in, want := range map[string]string{
		`<a href="https://a.test/x">`:                "utm_source=news+letter&utm_campaign=spring",
		`<a href="https://a.test/x?sig=1#top">`:      "sig=1",
		`<a href="https://a.test/?utm_source=mine">`: "utm_source=mine",
	} {
		if got := u.Apply(in, "https://h.test"); !strings.Contains(strings.ReplaceAll(got, "&amp;", "&"), want) {
			t.Errorf("Apply(%s) = %s, want %s", in, got, want)
		}
	}
	for _, same := range []string{
		`<a href="mailto:a@b.co">`, `<a href="https://h.test/unsubscribe/t">`, `<a href="https://a.test/?utm_source=mine">`, `<a href="#top">`,
	} {
		if got := u.Apply(same, "https://h.test"); got != same {
			t.Errorf("Apply changed %s to %s", same, got)
		}
	}
}

func TestLint(t *testing.T) {
	level := func(checks []Check, id string) string {
		for _, c := range checks {
			if c.ID == id {
				return c.Level
			}
		}
		return ""
	}
	for _, tc := range []struct{ subject, html, text, id, want string }{
		{"Our autumn update", "<p>Hi</p>", "Hi", "subject", Pass},
		{"", "<p>Hi</p>", "Hi", "subject", Fail},
		{"Re: your order", "<p>Hi</p>", "Hi", "subject", Fail},
		{"HUGE AUTUMN SALE", "<p>Hi</p>", "Hi", "subject", Warn},
		{"News", "<p>Hi</p>", "", "plain_text", Warn},
		{"News", `<img src="https://a.test/x.png">`, "Hi", "images", Warn},
		{"News", "<script>x()</script><p>Hi</p>", "Hi", "active_content", Fail},
		{"News", `<a href="https://evil.test/">bank.test</a>`, "Hi", "links", Fail},
		{"News", `<a href="https://203.0.113.9/">Hi</a>`, "Hi", "links", Fail},
		{"News", `<a href="https://bit.ly/x">Hi</a>`, "Hi", "links", Warn},
		{"News", `<a href="https://www.bank.test/a">bank.test</a>`, "Hi", "links", Pass},
		{"News", "<p>" + strings.Repeat("x", 110*1024) + "</p>", "Hi", "size", Warn},
	} {
		if got := level(Lint(tc.subject, ptr(tc.html), ptr(tc.text)), tc.id); got != tc.want {
			t.Errorf("Lint(%q, %.60q) %s = %q, want %q", tc.subject, tc.html, tc.id, got, tc.want)
		}
	}
}
