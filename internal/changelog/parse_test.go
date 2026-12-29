package changelog_test

import (
	"testing"

	"github.com/Dvorinka/herald"
	"github.com/Dvorinka/herald/internal/changelog"
)

func TestParseEmbeddedChangelog(t *testing.T) {
	releases := changelog.Parse(herald.ChangelogMarkdown)
	if len(releases) < 3 {
		t.Fatalf("expected at least 3 releases, got %d", len(releases))
	}
	found := map[string]changelog.Release{}
	for _, r := range releases {
		found[r.Version] = r
	}
	for _, ver := range []string{"v1.12.0", "v1.11.0", "v1.9.0"} {
		r, ok := found[ver]
		if !ok {
			t.Fatalf("missing release %s in embedded CHANGELOG.md", ver)
		}
		if len(r.Sections) == 0 {
			t.Fatalf("release %s has no sections", ver)
		}
	}
}

func TestParseSyntheticEdgeCases(t *testing.T) {
	md := `# Changelog

## [Unreleased]

## [v2.0.0] - 2026-12-30

### Added
- First line of a wrapped
  bullet item.
- Second item.

## [v1.0.0]

### Fixed
- Only fix.
`
	releases := changelog.Parse(md)
	if len(releases) != 2 {
		t.Fatalf("got %d releases, want 2 (empty Unreleased skipped)", len(releases))
	}
	if releases[0].Version != "v2.0.0" || releases[0].Date != "2026-12-30" {
		t.Fatalf("unexpected first release: %+v", releases[0])
	}
	if len(releases[0].Sections) != 1 || len(releases[0].Sections[0].Items) != 2 {
		t.Fatalf("unexpected sections: %+v", releases[0].Sections)
	}
	wantItem := "First line of a wrapped bullet item."
	if got := releases[0].Sections[0].Items[0]; got != wantItem {
		t.Fatalf("wrapped item = %q, want %q", got, wantItem)
	}
	if releases[1].Version != "v1.0.0" || releases[1].Date != "" {
		t.Fatalf("unexpected second release: %+v", releases[1])
	}
}
