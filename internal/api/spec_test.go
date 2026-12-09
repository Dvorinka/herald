package api

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// Every /v1 route must be an operation in api/openapi.yaml: the spec is the
// contract the dashboard and SDKs are generated from, so the server never
// grows a route the contract lacks. Change the spec first.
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
		if !strings.HasPrefix(rt.Path, "/v1/") {
			continue
		}
		path := param.ReplaceAllString(rt.Path, "{$1}")
		if _, ok := spec.Paths[path][strings.ToLower(rt.Method)]; !ok {
			t.Errorf("%s %s is registered but api/openapi.yaml has no such operation", rt.Method, path)
		}
	}
}
