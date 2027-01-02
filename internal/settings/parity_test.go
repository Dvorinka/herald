package settings

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRegistryParityWithConfigGo(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "cmd", "herald", "config.go"))
	if err != nil {
		t.Fatalf("read config.go: %v", err)
	}
	re := regexp.MustCompile(`\b(?:HERALD|AWS|RESEND)_[A-Z0-9_]+\b`)
	matches := re.FindAllString(string(raw), -1)
	seen := map[string]bool{}
	var missing []string
	for _, m := range matches {
		if seen[m] || strings.HasSuffix(m, "_") {
			continue
		}
		seen[m] = true
		if _, ok := byEnv[m]; !ok {
			missing = append(missing, m)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("env vars referenced in cmd/herald/config.go missing from settings registry: %v", missing)
	}
	if len(registry) < 80 {
		t.Fatalf("unexpectedly small registry: %d entries", len(registry))
	}
}
