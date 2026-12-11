package api

import (
	"encoding/json"
	"testing"
)

func TestEmbeddedOpenAPIJSON(t *testing.T) {
	raw := JSON()
	if !json.Valid(raw) {
		t.Fatal("embedded OpenAPI contract did not convert to valid JSON")
	}
	var spec struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" {
		t.Fatalf("openapi version %q, want 3.1.0", spec.OpenAPI)
	}
	if _, ok := spec.Paths["/v1/emails"]["post"]; !ok {
		t.Fatal("converted spec lacks POST /v1/emails")
	}
}
