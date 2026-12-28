package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// runVersion handles `herald version`, `--version` and `-V` without loading
// configuration or opening a database connection. `--json` prints a stable
// object for scripts.
func runVersion(args []string, stdout io.Writer) error {
	jsonOut := false
	skipFirst := false
	if len(args) > 0 && (args[0] == "version" || args[0] == "--version" || args[0] == "-V") {
		skipFirst = true
	}
	rest := args
	if skipFirst {
		rest = args[1:]
	}
	for _, a := range rest {
		switch strings.TrimSpace(a) {
		case "--json":
			jsonOut = true
		default:
			return exitErr(exitUsage, fmt.Errorf("unknown version argument %q; usage: herald version [--json] | herald --version", a))
		}
	}
	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(map[string]string{"name": "herald", "version": version})
	}
	_, err := fmt.Fprintf(stdout, "herald %s\n", version)
	return err
}
