package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestVersionCommandNeedsNoConfigOrDatabase(t *testing.T) {
	var out bytes.Buffer
	// getenv returns nothing: version must short-circuit before config/DB.
	if err := run(context.Background(), []string{"version"}, func(string) string { return "" }, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasPrefix(got, "herald ") || strings.TrimSpace(got) == "herald" {
		t.Fatalf("version output = %q, want 'herald <version>'", got)
	}
}
