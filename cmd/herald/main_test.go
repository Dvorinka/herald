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
