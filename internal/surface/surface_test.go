package surface

import (
	"strings"
	"testing"
)

func TestAPICoverageComplete(t *testing.T) {
	spec, err := Load()
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	cov, err := Coverage()
	if err != nil {
		t.Fatalf("load coverage: %v", err)
	}
	if len(spec.Operations) == 0 {
		t.Fatal("OpenAPI has no operations")
	}
	problems := Validate(cov, spec)
	if len(problems) > 0 {
		t.Fatalf("API coverage is incomplete (add a CLI/MCP decision or explicit exclusion to internal/surface/coverage.yaml for each):\n  %s", strings.Join(problems, "\n  "))
	}
}

func TestSurfaceCountsAndMetadata(t *testing.T) {
	spec := MustLoad()
	cov := MustCoverage()
	excluded, cli, mcp, mcpExcluded := 0, 0, 0, 0
	for _, op := range spec.Operations {
		dec := cov.Operations[op.ID]
		switch {
		case dec.Excluded != "":
			excluded++
		default:
			if dec.CLI != "" {
				cli++
			}
			if dec.MCP != "" {
				mcp++
			}
			if dec.MCPExcluded != "" {
				mcpExcluded++
			}
		}
	}
	if len(spec.Operations) == 0 || cli == 0 || mcp == 0 || excluded == 0 {
		t.Fatalf("unexpected surface counts ops=%d cli=%d mcp=%d mcp_excluded=%d excluded=%d", len(spec.Operations), cli, mcp, mcpExcluded, excluded)
	}
	idx := BuildCommands(spec, cov)
	if len(idx.Commands) < 100 {
		t.Fatalf("CLI command index has only %d commands", len(idx.Commands))
	}
	for _, cmd := range idx.Commands {
		if len(cmd.Words) < 2 {
			t.Errorf("CLI command %q is not a <noun> <verb> path", cmd.Text)
		}
	}

	send, ok := spec.ByID["sendEmail"]
	if !ok {
		t.Fatal("sendEmail missing from spec")
	}
	if !send.HasBody || len(send.BodyFields) == 0 {
		t.Fatal("sendEmail body metadata did not parse")
	}
	from, ok := send.LookupField("from")
	if !ok || !from.Required {
		t.Fatalf("sendEmail from field = %+v ok=%v, want required body field", from, ok)
	}
	if !IsRisky(send) || IsDestructive(send) {
		t.Fatalf("sendEmail risky=%v destructive=%v, want risky and not destructive", IsRisky(send), IsDestructive(send))
	}
	del := spec.ByID["deleteDomain"]
	if del == nil || !IsDestructive(del) || !IsRisky(del) {
		t.Fatalf("deleteDomain classification wrong: %+v", del)
	}
}
