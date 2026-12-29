package changelog

import (
	"regexp"
	"strings"
)

// Section groups bullet items under a Keep-a-Changelog heading (Added, Changed, Fixed, etc.).
type Section struct {
	Heading string   `json:"heading"`
	Items   []string `json:"items"`
}

// Release represents one versioned (or Unreleased) entry parsed from CHANGELOG.md.
type Release struct {
	Version    string    `json:"version"`
	Date       string    `json:"date,omitempty"`
	Unreleased bool      `json:"unreleased"`
	Sections   []Section `json:"sections"`
}

var releaseHeaderRe = regexp.MustCompile(`^## \[([^\]]+)\](?:\s*-\s*(\S+))?\s*$`)

// Parse extracts Keep-a-Changelog releases, skipping empty [Unreleased] stubs.
func Parse(markdown string) []Release {
	var releases []Release
	var cur *Release
	var curSec *Section
	inItem := false

	flushSection := func() {
		if cur != nil && curSec != nil && len(curSec.Items) > 0 {
			cur.Sections = append(cur.Sections, *curSec)
		}
		curSec = nil
		inItem = false
	}
	flushRelease := func() {
		flushSection()
		if cur == nil {
			return
		}
		if cur.Unreleased && len(cur.Sections) == 0 {
			cur = nil
			return
		}
		releases = append(releases, *cur)
		cur = nil
	}

	for _, raw := range strings.Split(markdown, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if m := releaseHeaderRe.FindStringSubmatch(line); m != nil {
			flushRelease()
			ver := strings.TrimSpace(m[1])
			cur = &Release{
				Version:    ver,
				Date:       strings.TrimSpace(m[2]),
				Unreleased: strings.EqualFold(ver, "unreleased"),
			}
			continue
		}
		if cur == nil {
			continue
		}
		if strings.HasPrefix(line, "### ") {
			flushSection()
			curSec = &Section{Heading: strings.TrimSpace(strings.TrimPrefix(line, "### "))}
			continue
		}
		if curSec == nil {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") {
			curSec.Items = append(curSec.Items, strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			inItem = true
			continue
		}
		if trimmed == "" {
			inItem = false
			continue
		}
		if inItem && len(curSec.Items) > 0 && (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")) {
			idx := len(curSec.Items) - 1
			curSec.Items[idx] += " " + trimmed
		}
	}
	flushRelease()
	return releases
}
