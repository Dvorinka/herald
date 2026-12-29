package campaign

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Check levels. A fail means the campaign breaks a legal or mailbox
// provider requirement; a warn is worth fixing but may be deliberate.
const (
	Pass = "pass"
	Warn = "warn"
	Fail = "fail"
)

// Check is one preflight result.
type Check struct {
	ID      string `json:"id"`
	Group   string `json:"group"` // legal | sender | content | audience
	Level   string `json:"level"`
	Message string `json:"message"`
}

// gmailClipBytes is where Gmail truncates a message, hiding whatever
// follows, usually the unsubscribe link.
const gmailClipBytes = 102 * 1024

var shorteners = map[string]bool{
	"bit.ly": true, "tinyurl.com": true, "goo.gl": true, "t.co": true, "ow.ly": true,
	"is.gd": true, "buff.ly": true, "rebrand.ly": true, "cutt.ly": true, "rb.gy": true,
}

// spamPhrases stays short on purpose: only wording that filters and
// consumer-protection rules both treat as deceptive.
var spamPhrases = []string{
	"100% free", "act now", "risk-free", "risk free", "guaranteed income", "no obligation",
	"you have been selected", "you are a winner", "you won", "make money fast", "double your",
	"zaručený výdělek", "vyhráli jste", "bez rizika",
}

var fakeReply = regexp.MustCompile(`(?i)^\s*(re|fw|fwd|odp)\s*:`)

type content struct {
	links      []string
	mismatched string // a link whose text shows another domain
	images     int
	missingAlt int
	active     []string // script, form, iframe...
	text       int      // visible characters
}

var visibleHost = regexp.MustCompile(`(?i)^\s*(?:https?://)?((?:[a-z0-9-]+\.)+[a-z]{2,})(?:[/?#]\S*)?\s*$`)

func parseContent(doc string) content {
	var c content
	z := html.NewTokenizer(strings.NewReader(doc))
	skip, active := "", map[string]bool{}
	href, linkText := "", ""
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return c
		}
		tok := z.Token()
		if skip != "" {
			if tt == html.EndTagToken && tok.Data == skip {
				skip = ""
			}
			continue
		}
		switch tt {
		case html.TextToken:
			c.text += utf8.RuneCountInString(strings.Join(strings.Fields(tok.Data), " "))
			if href != "" {
				linkText += tok.Data
			}
		case html.EndTagToken:
			if tok.Data == "a" && href != "" {
				if m := visibleHost.FindStringSubmatch(linkText); m != nil && c.mismatched == "" {
					if u, err := url.Parse(href); err == nil && u.Hostname() != "" && !sameSite(m[1], u.Hostname()) {
						c.mismatched = strings.TrimSpace(linkText)
					}
				}
				href, linkText = "", ""
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			attr := func(name string) (string, bool) {
				for _, a := range tok.Attr {
					if a.Key == name {
						return a.Val, true
					}
				}
				return "", false
			}
			switch tok.Data {
			case "a", "area":
				if v, ok := attr("href"); ok {
					c.links = append(c.links, v)
					if tok.Data == "a" && tt == html.StartTagToken {
						href, linkText = v, ""
					}
				}
			case "img":
				c.images++
				if _, ok := attr("alt"); !ok {
					c.missingAlt++
				}
			case "script", "iframe", "form", "object", "embed":
				if !active[tok.Data] {
					active[tok.Data] = true
					c.active = append(c.active, tok.Data)
				}
				if tok.Data == "script" && tt == html.StartTagToken {
					skip = tok.Data
				}
			case "style", "title":
				if tt == html.StartTagToken {
					skip = tok.Data
				}
			}
		}
	}
}

func sameSite(a, b string) bool {
	a, b = strings.TrimPrefix(strings.ToLower(a), "www."), strings.TrimPrefix(strings.ToLower(b), "www.")
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

// Lint checks the rendered message a recipient would receive.
func Lint(subject string, htmlBody, textBody *string) []Check {
	var out []Check
	add := func(id, level, msg string) {
		out = append(out, Check{ID: id, Group: "content", Level: level, Message: msg})
	}

	letters, upper := 0, 0
	for _, r := range subject {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsUpper(r) {
				upper++
			}
		}
	}
	lower := strings.ToLower(subject)
	phrase := ""
	for _, p := range spamPhrases {
		if strings.Contains(lower, p) {
			phrase = p
			break
		}
	}
	switch {
	case strings.TrimSpace(subject) == "":
		add("subject", Fail, "The subject is empty.")
	case fakeReply.MatchString(subject):
		add("subject", Fail, "The subject starts like a reply or forward. Anti-spam law bans misleading subjects.")
	case letters >= 8 && upper*10 > letters*7:
		add("subject", Warn, "The subject is mostly capital letters, which spam filters penalise.")
	case strings.Contains(subject, "!!") || strings.Count(subject, "!")+strings.Count(subject, "$") > 2:
		add("subject", Warn, "The subject has repeated exclamation marks or currency signs.")
	case phrase != "":
		add("subject", Warn, fmt.Sprintf("The subject uses wording spam filters look for: %q.", phrase))
	case utf8.RuneCountInString(subject) > 70:
		add("subject", Warn, fmt.Sprintf("The subject is %d characters. Phones cut it at about 40, desktops at about 70.", utf8.RuneCountInString(subject)))
	default:
		add("subject", Pass, "The subject is a sensible length and not misleading.")
	}

	if textBody == nil || strings.TrimSpace(*textBody) == "" {
		add("plain_text", Warn, "There is no plain-text version. Some filters and screen readers rely on it.")
	} else {
		add("plain_text", Pass, "A plain-text version is included.")
	}
	if htmlBody == nil {
		return out
	}

	c := parseContent(*htmlBody)
	if n := len(*htmlBody); n > gmailClipBytes {
		add("size", Warn, fmt.Sprintf("The HTML is %d KB. Gmail cuts messages at 102 KB and can hide the unsubscribe link.", n/1024))
	} else {
		add("size", Pass, fmt.Sprintf("The HTML is %d KB, under Gmail's 102 KB limit.", (n+1023)/1024))
	}
	switch {
	case c.images > 0 && c.text < 200:
		add("images", Warn, "Most of the message is images. Many clients block them, and filters distrust image-only mail.")
	case c.missingAlt > 0:
		add("images", Warn, fmt.Sprintf("%d of %d images have no alt text, so blocked images say nothing.", c.missingAlt, c.images))
	default:
		add("images", Pass, "Images and text are balanced.")
	}
	if len(c.active) > 0 {
		add("active_content", Fail, "Mail clients strip or block these elements: "+strings.Join(c.active, ", ")+".")
	}

	var insecure, short, raw string
	for _, l := range c.links {
		u, err := url.Parse(strings.TrimSpace(l))
		if err != nil {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if u.Scheme == "http" && insecure == "" {
			insecure = host
		}
		if shorteners[host] && short == "" {
			short = host
		}
		if net.ParseIP(host) != nil && raw == "" {
			raw = host
		}
	}
	switch {
	case c.mismatched != "":
		add("links", Fail, fmt.Sprintf("The link text %q points to a different site, which filters treat as phishing.", c.mismatched))
	case raw != "":
		add("links", Fail, "A link points at a bare IP address ("+raw+"), which filters treat as phishing.")
	case short != "":
		add("links", Warn, "A link uses the shortener "+short+". Shorteners are blocklisted often; link directly.")
	case insecure != "":
		add("links", Warn, "A link to "+insecure+" uses http instead of https.")
	default:
		add("links", Pass, fmt.Sprintf("%d links checked, none look deceptive.", len(c.links)))
	}
	return out
}
