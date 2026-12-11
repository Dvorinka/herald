// Package webui embeds the built dashboard (web/dist) in the herald binary.
//
// The assets are a build artifact, not source: a fresh checkout holds only
// dist/.gitkeep so `go build ./...` still compiles, and the Dockerfile (and
// `just web-build`) run the Vite build before compiling the binary. The API
// handler serves a short notice instead of the app when index.html is
// absent from this build (see internal/api/dashboard.go).
package webui

import "embed"

//go:embed all:dist
var FS embed.FS
