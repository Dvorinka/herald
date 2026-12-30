package api

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/web"
)

type dashboardAsset struct {
	data         []byte
	gzipData     []byte
	contentType  string
	etag         string
	gzipETag     string
	compressible bool
	modTime      time.Time
}

type dashboardAssets map[string]dashboardAsset

func assetContentType(name string, data []byte) string {
	ext := strings.ToLower(path.Ext(name))
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json", ".map":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".xml":
		return "application/xml; charset=utf-8"
	case ".webmanifest":
		return "application/manifest+json; charset=utf-8"
	}
	return http.DetectContentType(data)
}

func buildDashboardAsset(name string, data []byte, modTime time.Time) dashboardAsset {
	ct := assetContentType(name, data)
	a := dashboardAsset{
		data:        data,
		contentType: ct,
		etag:        strongETag(data),
		modTime:     modTime,
	}
	if isCompressibleType(ct) {
		var buf bytes.Buffer
		zw, zerr := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if zerr == nil {
			if _, werr := zw.Write(data); werr == nil {
				if cerr := zw.Close(); cerr == nil {
					a.compressible = true
					a.gzipData = buf.Bytes()
					a.gzipETag = strongETag(a.gzipData)
				}
			}
		}
	}
	return a
}

func buildDashboardAssets(files fs.FS) dashboardAssets {
	out := dashboardAssets{}
	if files == nil {
		return out
	}
	// WalkDir needs ReadDir; an fs.FS that only implements Open falls back to
	// the lazy per-path loader in dashboardHandler.
	_ = fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			return nil
		}
		data, rerr := fs.ReadFile(files, name)
		if rerr != nil {
			return nil
		}
		out[name] = buildDashboardAsset(name, data, info.ModTime())
		return nil
	})
	return out
}

func cacheControlFor(name string) string {
	switch {
	case name == "index.html":
		return "no-cache"
	case strings.HasPrefix(name, "assets/"):
		return "public, max-age=31536000, immutable"
	default:
		return "public, max-age=3600"
	}
}

// dashboardCSP is applied to index.html and the fallback shell. It allows
// same-origin scripts/workers/API, inline styles (React/Motion/tokens),
// data: SVG masks/fonts, and blob: media/sandboxed-preview frames.
const dashboardCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; media-src 'self' blob:; worker-src 'self'; frame-src 'self' blob:; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

func (a dashboardAsset) serve(c *gin.Context, name string) {
	c.Header("X-Content-Type-Options", "nosniff")
	if name == "index.html" {
		c.Header("Content-Security-Policy", dashboardCSP)
	}
	c.Header("Cache-Control", cacheControlFor(name))
	c.Header("Content-Type", a.contentType)
	data := a.data
	etag := a.etag
	if a.compressible {
		addVary(c.Writer.Header(), "Accept-Encoding")
		if a.gzipData != nil && acceptsGzip(c.GetHeader("Accept-Encoding")) {
			data = a.gzipData
			etag = a.gzipETag
			c.Header("Content-Encoding", "gzip")
		}
	}
	c.Header("ETag", etag)
	if etagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	if c.Request.Method == http.MethodHead {
		c.Header("Content-Length", strconv.Itoa(len(data)))
		c.Status(http.StatusOK)
		return
	}
	c.Header("Content-Length", strconv.Itoa(len(data)))
	http.ServeContent(c.Writer, c.Request, path.Base(name), a.modTime, bytes.NewReader(data))
}

// dashboardHandler is the NoRoute handler: it serves the embedded dashboard
// (webui.FS, or Deps.WebFS in tests) and keeps the JSON 404 for everything
// that is not a dashboard page. Assets are read and pre-compressed once when
// the handler is constructed, so requests only copy bytes and set headers.
// embeddedDashboardAssets pre-compresses the embedded web/dist tree once per
// process. Every api.New call (and every test) used to repeat the walk and
// gzip pass, which dominated internal/api test runtime.
var embeddedDashboardAssets = sync.OnceValue(func() dashboardAssets {
	sub, err := fs.Sub(webui.FS, "dist")
	if err != nil {
		return dashboardAssets{}
	}
	return buildDashboardAssets(sub)
})

func dashboardHandler(files fs.FS) gin.HandlerFunc {
	return dashboardHandlerWithAssets(files, buildDashboardAssets(files))
}

func dashboardHandlerWithAssets(files fs.FS, shared dashboardAssets) gin.HandlerFunc {
	// Copy the shared map: each handler owns its lazy-load mutex and may add
	// entries for a custom or partially walked tree.
	assets := make(dashboardAssets, len(shared))
	for k, v := range shared {
		assets[k] = v
	}
	var mu sync.RWMutex
	get := func(name string) (dashboardAsset, bool) {
		mu.RLock()
		a, ok := assets[name]
		mu.RUnlock()
		return a, ok
	}
	load := func(name string) (dashboardAsset, bool) {
		if a, ok := get(name); ok {
			return a, true
		}
		if files == nil || name == "" || !fs.ValidPath(name) {
			return dashboardAsset{}, false
		}
		f, err := files.Open(name)
		if err != nil {
			return dashboardAsset{}, false
		}
		info, err := f.Stat()
		_ = f.Close()
		if err != nil || !info.Mode().IsRegular() {
			return dashboardAsset{}, false
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return dashboardAsset{}, false
		}
		a := buildDashboardAsset(name, data, info.ModTime())
		mu.Lock()
		assets[name] = a
		mu.Unlock()
		return a, true
	}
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
		if a, ok := get(name); ok {
			a.serve(c, name)
			return
		}
		// A dotted last segment names a file; serving the shell for a missing
		// asset would hide the real error. Everything else is a client route.
		if path.Ext(name) != "" {
			if a, ok := load(name); ok {
				a.serve(c, name)
				return
			}
			notFound()
			return
		}
		if a, ok := load("index.html"); ok {
			a.serve(c, "index.html")
			return
		}
		serveIndexFallback(c)
	}
}

// reservedPath reports paths owned by the API or its neighbours, never the
// dashboard: the versioned APIs (including the /resend compatibility layer
// and /feedback callbacks), the probes, /metrics and the OpenAPI spec.
func reservedPath(p string) bool {
	switch p {
	case "/v1", "/resend", "/feedback", "/metrics", "/healthz", "/readyz", "/openapi.json", "/mcp":
		return true
	}
	return strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/resend/") ||
		strings.HasPrefix(p, "/feedback/") || strings.HasPrefix(p, "/metrics/") ||
		strings.HasPrefix(p, "/mcp/")
}

func serveIndexFallback(c *gin.Context) {
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", dashboardCSP)
	c.Header("Cache-Control", "no-cache")
	c.Header("Vary", "Accept-Encoding")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>herald</title></head>
<body><h1>herald</h1>
<p>This binary was built without dashboard assets. Run <code>cd web &amp;&amp; pnpm install &amp;&amp; pnpm build</code> (or <code>just web-build</code>) and rebuild, or use the Docker image. The API lives under <code>/v1/</code>.</p>
</body></html>
`))
}
