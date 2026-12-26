package surface

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"
)

//go:embed coverage.yaml
var coverageYAML []byte

// Decision is the coverage decision for one API operation.
type Decision struct {
	CLI         string `yaml:"cli"`
	MCP         string `yaml:"mcp"`
	MCPExcluded string `yaml:"mcp_excluded"`
	Excluded    string `yaml:"excluded"`
	Note        string `yaml:"note"`
}

// Tool returns the MCP tool and action when MCP coverage is declared.
func (d Decision) Tool() (tool, action string, ok bool) {
	tool, action, ok = strings.Cut(d.MCP, "/")
	return tool, action, ok && tool != "" && action != ""
}

// Coverage is the checked-in decision table.
type CoverageTable struct {
	Operations map[string]Decision `yaml:"operations"`
}

var (
	covOnce sync.Once
	covVal  *CoverageTable
	covErr  error
)

// Coverage loads internal/surface/coverage.yaml once per process.
func Coverage() (*CoverageTable, error) {
	covOnce.Do(func() {
		var c CoverageTable
		if err := yaml.Unmarshal(coverageYAML, &c); err != nil {
			covErr = fmt.Errorf("parse coverage.yaml: %w", err)
			return
		}
		covVal = &c
	})
	return covVal, covErr
}

// MustCoverage panics when coverage.yaml is unparsable.
func MustCoverage() *CoverageTable {
	c, err := Coverage()
	if err != nil {
		panic(err)
	}
	return c
}

// Validate checks that every API operation has a decision, every decision
// names a real operation, and each non-excluded operation is covered by the
// CLI and either an MCP tool/action or an explicit MCP exclusion reason.
func Validate(cov *CoverageTable, spec *Spec) []string {
	var problems []string
	if cov == nil {
		return []string{"coverage decisions are missing"}
	}
	if spec == nil {
		return []string{"OpenAPI operations are missing"}
	}
	for _, op := range spec.Operations {
		dec, ok := cov.Operations[op.ID]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s (%s %s) has no CLI/MCP/exclusion decision in internal/surface/coverage.yaml", op.ID, op.Method, op.Path))
			continue
		}
		if dec.Excluded != "" {
			if strings.TrimSpace(dec.Excluded) == "" {
				problems = append(problems, fmt.Sprintf("%s: excluded reason is blank", op.ID))
			}
			if dec.CLI != "" || dec.MCP != "" || dec.MCPExcluded != "" {
				problems = append(problems, fmt.Sprintf("%s: excluded operation must not also declare cli, mcp or mcp_excluded", op.ID))
			}
			continue
		}
		if strings.TrimSpace(dec.CLI) == "" {
			problems = append(problems, fmt.Sprintf("%s: missing cli decision (or explicit excluded reason)", op.ID))
		} else if len(strings.Fields(dec.CLI)) == 0 {
			problems = append(problems, fmt.Sprintf("%s: cli decision is blank", op.ID))
		}
		if dec.MCP == "" && strings.TrimSpace(dec.MCPExcluded) == "" {
			problems = append(problems, fmt.Sprintf("%s: missing mcp tool/action decision (or mcp_excluded reason)", op.ID))
		}
		if dec.MCP != "" {
			tool, action, ok := dec.Tool()
			if !ok {
				problems = append(problems, fmt.Sprintf("%s: mcp decision %q must be <tool>/<action>", op.ID, dec.MCP))
			} else if tool == "" || action == "" {
				problems = append(problems, fmt.Sprintf("%s: mcp decision %q has an empty tool or action", op.ID, dec.MCP))
			}
		}
	}
	for id := range cov.Operations {
		if _, ok := spec.ByID[id]; !ok {
			problems = append(problems, fmt.Sprintf("coverage.yaml names unknown operation %q", id))
		}
	}
	sort.Strings(problems)
	return problems
}

// Command is one CLI command path mapped to an operation.
type Command struct {
	Words []string // e.g. [voice calls list]
	Text  string
	OpID  string
	Op    *Operation
}

// CommandIndex is the canonical CLI command lookup.
type CommandIndex struct {
	Commands []Command // longest first for prefix matching
	Exact    map[string]Command
}

// BuildCommands derives the canonical command table from coverage decisions.
// Resend compatibility aliases collapse onto the native command they map to.
func BuildCommands(spec *Spec, cov *CoverageTable) *CommandIndex {
	if spec == nil || cov == nil {
		return &CommandIndex{Exact: map[string]Command{}}
	}
	chosen := map[string]string{}
	for i := range spec.Operations {
		op := &spec.Operations[i]
		dec, ok := cov.Operations[op.ID]
		if !ok || dec.Excluded != "" || strings.TrimSpace(dec.CLI) == "" {
			continue
		}
		key := strings.Join(strings.Fields(strings.ToLower(dec.CLI)), " ")
		if key == "" {
			continue
		}
		prev, exists := chosen[key]
		if !exists || (spec.ByID[prev].IsResend() && !op.IsResend()) {
			chosen[key] = op.ID
		}
	}
	idx := &CommandIndex{Exact: map[string]Command{}}
	keys := make([]string, 0, len(chosen))
	for k := range chosen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		cmd := Command{Words: strings.Fields(key), Text: key, OpID: chosen[key], Op: spec.ByID[chosen[key]]}
		idx.Exact[key] = cmd
		idx.Commands = append(idx.Commands, cmd)
	}
	sort.SliceStable(idx.Commands, func(i, j int) bool {
		if len(idx.Commands[i].Words) != len(idx.Commands[j].Words) {
			return len(idx.Commands[i].Words) > len(idx.Commands[j].Words)
		}
		return idx.Commands[i].Text < idx.Commands[j].Text
	})
	return idx
}

// Match finds the longest command prefix in args (which must not start with
// a flag) and returns the command plus the number of consumed words.
func (idx *CommandIndex) Match(args []string) (Command, int, bool) {
	for _, cmd := range idx.Commands {
		if len(cmd.Words) > len(args) {
			continue
		}
		ok := true
		for i, w := range cmd.Words {
			if strings.HasPrefix(args[i], "-") || strings.ToLower(args[i]) != w {
				ok = false
				break
			}
		}
		if ok {
			return cmd, len(cmd.Words), true
		}
	}
	return Command{}, 0, false
}
