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

func TestVersionAliasesAndJSONNeedNoConfigOrDatabase(t *testing.T) {
	for _, argv := range [][]string{{"--version"}, {"-V"}, {"version", "--json"}, {"--version", "--json"}} {
		var out bytes.Buffer
		if err := run(context.Background(), argv, func(string) string { return "" }, &out); err != nil {
			t.Fatalf("%v: %v", argv, err)
		}
		got := strings.TrimSpace(out.String())
		if strings.Contains(strings.Join(argv, " "), "--json") {
			if !strings.Contains(got, `"name":"herald"`) || !strings.Contains(got, `"version":`) {
				t.Fatalf("%v output = %q, want JSON object", argv, got)
			}
		} else if !strings.HasPrefix(got, "herald ") {
			t.Fatalf("%v output = %q, want 'herald <version>'", argv, got)
		}
	}
	var out bytes.Buffer
	err := run(context.Background(), []string{"--version", "--bogus"}, func(string) string { return "" }, &out)
	if err == nil || exitCodeOf(err) != exitUsage {
		t.Fatalf("bad version flag err=%v, want usage error", err)
	}
}

func TestUnknownCommandFailsBeforeDatabaseConfig(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), []string{"definitely-not-a-command"}, func(string) string { return "" }, &out)
	if err == nil || exitCodeOf(err) != exitUsage || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("unknown command err=%v, want usage error naming unknown command", err)
	}
}
