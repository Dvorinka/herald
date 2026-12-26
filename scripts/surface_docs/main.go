// Command surface_docs regenerates docs/api-coverage.md, docs/cli.md,
// docs/mcp.md and llms.txt from the OpenAPI contract, the coverage decisions
// and the MCP registry. Run with --check to fail when any file is stale.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Dvorinka/herald/internal/agentdocs"
)

func main() {
	check := flag.Bool("check", false, "fail when any generated file differs from the checked-in copy")
	flag.Parse()
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "surface_docs:", err)
		os.Exit(1)
	}
	if *check {
		problems, err := agentdocs.Check(root)
		if err != nil {
			fmt.Fprintln(os.Stderr, "surface_docs:", err)
			os.Exit(1)
		}
		if len(problems) > 0 {
			fmt.Fprintln(os.Stderr, "surface_docs: generated docs are stale:\n  "+strings.Join(problems, "\n  "))
			os.Exit(1)
		}
		fmt.Println("generated docs are up to date")
		return
	}
	names, err := agentdocs.Write(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "surface_docs:", err)
		os.Exit(1)
	}
	for _, n := range names {
		fmt.Println("wrote", n)
	}
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}
