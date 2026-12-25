// Package api embeds herald's machine-readable API contract.
package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"

	"github.com/goccy/go-yaml"
)

//go:embed openapi.yaml
var specYAML []byte

var (
	specJSON     = mustJSON(specYAML)
	specJSONGzip = mustGzip(specJSON)
	specETag     = mustETag(specJSON)
	specETagGzip = mustETag(specJSONGzip)
)

func mustJSON(raw []byte) []byte {
	out, err := yaml.YAMLToJSON(raw)
	if err != nil {
		panic("invalid embedded openapi.yaml: " + err.Error())
	}
	return out
}

func mustGzip(raw []byte) []byte {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		panic("gzip openapi.json: " + err.Error())
	}
	if _, err := w.Write(raw); err != nil {
		panic("gzip openapi.json write: " + err.Error())
	}
	if err := w.Close(); err != nil {
		panic("gzip openapi.json close: " + err.Error())
	}
	return buf.Bytes()
}

func mustETag(raw []byte) string {
	sum := sha256.Sum256(raw)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

// JSON returns a cloned copy of the embedded OpenAPI contract as JSON.
func JSON() []byte { return bytes.Clone(specJSON) }

// JSONBytes returns the read-only embedded OpenAPI contract bytes without cloning.
func JSONBytes() []byte { return specJSON }

// JSONGzip returns the pre-compressed gzip representation of openapi.json.
func JSONGzip() []byte { return specJSONGzip }

// ETag returns the quoted SHA-256 prefix ETag for the identity openapi.json
// representation.
func ETag() string { return specETag }

// ETagGzip returns the ETag for the gzip openapi.json representation.
func ETagGzip() string { return specETagGzip }
