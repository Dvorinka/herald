package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
)

// dashboardHandler is the NoRoute handler: it serves the embedded dashboard
// (webui.FS, or Deps.WebFS in tests) and keeps the JSON 404 for everything
// that is not a dashboard page. Registered API routes never reach it, so
// /v1, /healthz and /readyz are unaffected; unknown /v1 and /resend paths,
// non-GET/HEAD requests and missing asset files still answer not_found in
// the error shape, while extensionless GET paths fall back to index.html so
// the SPA router owns deep links.
func dashboardHandler(files fs.FS) gin.HandlerFunc {
	return func(c *gin.Context) {
		notFound := func() { fail(c, http.StatusNotFound, "not_found", "There is no such route.") }
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			notFound()
			return
		}
		urlPath := c.Request.URL.Path
		if reservedPath(urlPath) {
			notFound()
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+urlPath), "/")
		if name != "." && fs.ValidPath(name) {
			if f, err := files.Open(name); err == nil {
				if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
					serveDashboardFile(c, f, info, name)
					return
				}
				_ = f.Close()
			}
		}
		// A dotted last segment names a file; serving the shell for a missing
		// asset would hide the real error. Everything else is a client route.
		if path.Ext(name) != "" {
			notFound()
			return
		}
		serveIndex(c, files)
	}
}

// reservedPath reports paths owned by the API or its neighbours, never the
// dashboard: the versioned APIs (including the /resend compatibility layer
// once it registers its routes), the probes, and a future /openapi.json.
func reservedPath(p string) bool {
	switch p {
	case "/v1", "/resend", "/healthz", "/readyz", "/openapi.json":
		return true
	}
	return strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/resend/")
}

// serveDashboardFile serves one asset. Seekable files (embed.FS, MapFS)
// go straight to http.ServeContent with no copy; the io.ReadAll fallback
// covers fs.File implementations that make no Seek promise.
func serveDashboardFile(c *gin.Context, f fs.File, info fs.FileInfo, name string) {
	defer func() { _ = f.Close() }()
	c.Header("X-Content-Type-Options", "nosniff")
	switch {
	case name == "index.html":
		c.Header("Cache-Control", "no-cache")
		data, err := io.ReadAll(f)
		if err != nil {
			fail(c, http.StatusInternalServerError, "internal_error", "Something went wrong on our side. Quote the request id if you report it.")
			return
		}
		sum := sha256.Sum256(data)
		etag := `"` + hex.EncodeToString(sum[:8]) + `"`
		c.Header("ETag", etag)
		if match := c.GetHeader("If-None-Match"); match != "" && (match == "*" || strings.Contains(match, etag)) {
			c.Status(http.StatusNotModified)
			return
		}
		http.ServeContent(c.Writer, c.Request, path.Base(name), info.ModTime(), bytes.NewReader(data))
		return
	case strings.HasPrefix(name, "assets/"):
		// Vite fingerprints these names; they can be cached forever.
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	default:
		c.Header("Cache-Control", "public, max-age=3600")
	}
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, path.Base(name), info.ModTime(), rs)
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Something went wrong on our side. Quote the request id if you report it.")
		return
	}
	http.ServeContent(c.Writer, c.Request, path.Base(name), info.ModTime(), bytes.NewReader(data))
}

func serveIndex(c *gin.Context, files fs.FS) {
	f, err := files.Open("index.html")
	if err != nil {
		// A binary built from a tree where `pnpm build` never ran (see
		// web/webui.go). Say so plainly instead of a JSON 404 at /.
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>herald</title></head>
<body><h1>herald</h1>
<p>This binary was built without dashboard assets. Run <code>cd web &amp;&amp; pnpm install &amp;&amp; pnpm build</code> (or <code>just web-build</code>) and rebuild, or use the Docker image. The API lives under <code>/v1/</code>.</p>
</body></html>
`))
		return
	}
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
		serveDashboardFile(c, f, info, "index.html")
		return
	}
	_ = f.Close()
	fail(c, http.StatusNotFound, "not_found", "There is no such route.")
}
