package api

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// Every /v1 and /resend route must be an operation in api/openapi.yaml: the
// spec is the contract the dashboard, SDKs and Resend migrations are
// generated from, so the server never grows a route the contract lacks.
// Change the spec first.
func TestRoutesAreInTheSpec(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse api/openapi.yaml: %v", err)
	}
	if len(spec.Paths) == 0 {
		t.Fatal("api/openapi.yaml has no paths; the check below would pass vacuously")
	}

	param := regexp.MustCompile(`:([A-Za-z_]+)`)
	for _, rt := range New(deps(nil)).Routes() {
		if !strings.HasPrefix(rt.Path, "/v1/") && !strings.HasPrefix(rt.Path, "/resend/") && !strings.HasPrefix(rt.Path, "/feedback/") {
			continue
		}
		path := param.ReplaceAllString(rt.Path, "{$1}")
		if _, ok := spec.Paths[path][strings.ToLower(rt.Method)]; !ok {
			t.Errorf("%s %s is registered but api/openapi.yaml has no such operation", rt.Method, path)
		}
	}
}

// docs/api-stability.md makes x-herald-since the machine-readable record of
// when each operation shipped; every operation must carry one (a release
// like v1.0, or the historical proposed label) for that record to be complete.
func TestEveryOperationHasXHeraldSince(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse api/openapi.yaml: %v", err)
	}
	methods := map[string]bool{
		"get": true, "put": true, "post": true, "delete": true,
		"options": true, "head": true, "patch": true, "trace": true,
	}
	since := regexp.MustCompile(`^(v\d+\.\d+|proposed)$`)
	ops := 0
	for path, byMethod := range spec.Paths {
		for method, op := range byMethod {
			if !methods[method] {
				continue
			}
			ops++
			obj, ok := op.(map[string]any)
			if !ok {
				t.Errorf("%s %s: operation is not a mapping", strings.ToUpper(method), path)
				continue
			}
			v, ok := obj["x-herald-since"].(string)
			if !ok || !since.MatchString(v) {
				t.Errorf("%s %s: x-herald-since %v is missing or not vMAJOR.MINOR/proposed (docs/api-stability.md)",
					strings.ToUpper(method), path, obj["x-herald-since"])
			}
		}
	}
	if ops == 0 {
		t.Fatal("api/openapi.yaml has no operations; the check above would pass vacuously")
	}
}

// The catalog in ROADMAP §9 must be representable in the public event
// contract. This pins its v0.1 names and guards stale parser event names.
func TestV01EventCatalogIsInTheSpec(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas struct {
				EventType struct {
					Enum []string `yaml:"enum"`
				} `yaml:"EventType"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse api/openapi.yaml: %v", err)
	}
	have := map[string]bool{}
	for _, typ := range spec.Components.Schemas.EventType.Enum {
		have[typ] = true
	}
	for _, typ := range []string{
		"email.attempted", "email.queued", "email.suppression_checked", "email.sent", "email.failed", "email.suppressed",
		"inbound.received", "inbound.stored", "inbound.duplicate", "inbound.failed",
		"domain.verified", "domain.failed", "webhook.test", "webhook.endpoint_disabled",
	} {
		if !have[typ] {
			t.Errorf("api/openapi.yaml EventType lacks v0.1 catalog event %s", typ)
		}
	}
	for _, stale := range []string{"inbound.parse_failed", "inbound.parsed"} {
		if have[stale] {
			t.Errorf("api/openapi.yaml still exposes %s, which is not an event in ROADMAP §9", stale)
		}
	}
	if !have["domain.degraded"] {
		t.Error("api/openapi.yaml EventType lacks the catalog's later domain.degraded event")
	}
}
