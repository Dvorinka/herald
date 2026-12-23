package main

import (
	"context"
	"strings"
	"testing"
)

func TestStorageMigrateArgParsing(t *testing.T) {
	for _, args := range [][]string{
		{"bogus"},
		{"reverse", "forward"},
		{"forward", "reverse"},
		{"reverse", "reverse"},
		{"dry-run", "sideways"},
	} {
		err := storageMigrate(context.Background(), config{}, args, nil, &strings.Builder{})
		if err == nil || !strings.Contains(err.Error(), "unknown storage-migrate argument") {
			t.Fatalf("args %v: err = %v, want unknown-argument usage error", args, err)
		}
	}
}

func TestParseInitArgs(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantSlug string
		wantName string
		wantErr  bool
	}{
		{name: "no args defaults", args: nil, wantSlug: "default", wantName: "Default workspace"},
		{name: "slug only", args: []string{"acme"}, wantSlug: "acme", wantName: "acme"},
		{name: "slug and name", args: []string{"acme", "Acme Inc"}, wantSlug: "acme", wantName: "Acme Inc"},
		{name: "slug and empty name", args: []string{"acme", ""}, wantSlug: "acme", wantName: "acme"},
		{name: "invalid slug", args: []string{"Acme_Bad"}, wantErr: true},
		{name: "too many args", args: []string{"a", "b", "c"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotSlug, gotName, err := parseInitArgs(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for args %v", tc.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for args %v: %v", tc.args, err)
			}
			if gotSlug != tc.wantSlug || gotName != tc.wantName {
				t.Fatalf("got (%q, %q), want (%q, %q)", gotSlug, gotName, tc.wantSlug, tc.wantName)
			}
		})
	}
}
