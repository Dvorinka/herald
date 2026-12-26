package agentdocs_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/agentdocs"
)

func TestGeneratedDocsAreCurrent(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(wd, "..", "..")
	problems, err := agentdocs.Check(root)
	if err != nil {
		t.Fatalf("render generated docs: %v", err)
	}
	if len(problems) > 0 {
		t.Fatalf("generated docs are stale (run `just coverage` and commit):\n  %s", strings.Join(problems, "\n  "))
	}
}
