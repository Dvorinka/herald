package id

import (
	"regexp"
	"testing"
	"time"
)

var shape = regexp.MustCompile(`^em_[0-9A-HJKMNP-TV-Z]{26}$`)

func TestShape(t *testing.T) {
	for range 1000 {
		if got := New("em"); !shape.MatchString(got) {
			t.Fatalf("New(em) = %q, want em_ and 26 Crockford base32 characters", got)
		}
	}
}

func TestSortsByTime(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC)
	prev := at("em", t0)
	for i := range 500 {
		next := at("em", t0.Add(time.Duration(i+1)*time.Millisecond))
		if next <= prev {
			t.Fatalf("id %d (%s) does not sort after %s", i, next, prev)
		}
		prev = next
	}
}

func TestTimePrefix(t *testing.T) {
	// The first 10 characters encode the millisecond time and nothing else.
	t0 := time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC)
	a, b := at("em", t0), at("em", t0)
	if a[:13] != b[:13] {
		t.Fatalf("same millisecond, different time part: %s vs %s", a, b)
	}
	if a == b {
		t.Fatalf("two ids in the same millisecond collided: %s", a)
	}
}

func TestUnique(t *testing.T) {
	seen := make(map[string]bool, 10000)
	for range 10000 {
		v := New("em")
		if seen[v] {
			t.Fatalf("duplicate id %s", v)
		}
		seen[v] = true
	}
}
