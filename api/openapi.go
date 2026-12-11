// Package api embeds herald's machine-readable API contract.
package api

import (
	"bytes"
	_ "embed"

	"github.com/goccy/go-yaml"
)

//go:embed openapi.yaml
var specYAML []byte

var specJSON = mustJSON(specYAML)

func mustJSON(raw []byte) []byte {
	out, err := yaml.YAMLToJSON(raw)
	if err != nil {
		panic("invalid embedded openapi.yaml: " + err.Error())
	}
	return out
}

// JSON returns the embedded OpenAPI contract as JSON.
func JSON() []byte { return bytes.Clone(specJSON) }
