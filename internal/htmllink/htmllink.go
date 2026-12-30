// Package htmllink rewrites link targets in email HTML while leaving every
// other byte of the author's markup untouched.
package htmllink

import (
	"strings"

	"golang.org/x/net/html"
)

func isHTMLSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '\f':
		return true
	}
	return false
}

// RewriteStartTag rewrites href attribute values on one start tag while
// preserving every other byte (attribute order, quoting, case and entities
// on untouched attributes). It handles double-, single-quoted and unquoted
// values; rewrite receives the raw attribute value and returns either the
// exact original bytes or a replacement.
func RewriteStartTag(raw string, rewrite func(string) string) string {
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

// Rewrite applies rewrite to the unescaped href of every a and area element.
// Returning the value unchanged keeps the original bytes.
func Rewrite(doc string, rewrite func(string) string) string {
	z := html.NewTokenizer(strings.NewReader(doc))
	var b strings.Builder
	b.Grow(len(doc))
	for {
		tt := z.Next()
		raw := string(z.Raw())
		if tt == html.ErrorToken {
			b.WriteString(raw)
			return b.String()
		}
		if tt == html.StartTagToken || tt == html.SelfClosingTagToken {
			if tag, _ := z.TagName(); string(tag) == "a" || string(tag) == "area" {
				raw = RewriteStartTag(raw, func(v string) string {
					plain := html.UnescapeString(v)
					if next := rewrite(plain); next != plain {
						return html.EscapeString(next)
					}
					return v
				})
			}
		}
		b.WriteString(raw)
	}
}

// Attr returns the unescaped value of the first attribute named name
// (case-insensitive) on a raw start tag. A boolean attribute (no "=") exists
// with an empty value. The tag is not required to be well-formed.
func Attr(raw, name string) (string, bool) {
	if len(raw) < 2 || raw[0] != '<' {
		return "", false
	}
	i := 1
	for i < len(raw) && !isHTMLSpace(raw[i]) && raw[i] != '>' && raw[i] != '/' {
		i++
	}
	for i < len(raw) {
		for i < len(raw) && isHTMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] == '>' || raw[i] == '/' {
			return "", false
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
			if strings.EqualFold(raw[nameStart:nameEnd], name) {
				return "", true
			}
			continue
		}
		i++
		for i < len(raw) && isHTMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) {
			return "", false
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
		if strings.EqualFold(raw[nameStart:nameEnd], name) {
			return html.UnescapeString(raw[valStart:valEnd]), true
		}
	}
	return "", false
}
