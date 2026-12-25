package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

func TestAcceptGzipParsingEdgeCases(t *testing.T) {
	tests := []struct {
		header string
		want   bool
	}{
		{"", false},
		{"gzip", true},
		{"gzip, deflate", true},
		{"deflate, br", false},
		{"gzip;q=0", false},
		{"gzip;q=0.5", true},
		{"gzip;q=0.000", false},
		{"gzip;q=0, *;q=1", false},
		{"*;q=1, gzip;q=0", false},
		{"*;q=0.5", true},
		{"*;q=0", false},
		{"gzip;q=2", false},
		{"gzip;q=abc", false},
		{"GZIP;Q=0", false},
		{"br, gzip;q=0.1", true},
	}
	for _, tc := range tests {
		if got := acceptsGzip(tc.header); got != tc.want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestGzipMiddlewareVaryIdentitySmallHeadAndPrecompressed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gzipMiddleware())
	preBody := []byte("PRECOMPRESSED-BYTES-NOT-TO-REWRITE")
	r.GET("/precompressed", func(c *gin.Context) {
		c.Header("Content-Type", "text/html; charset=utf-8")
		c.Header("Content-Encoding", "gzip")
		c.Header("Vary", "Accept-Encoding")
		c.Header("Content-Length", "33")
		c.Writer.WriteHeader(http.StatusOK)
		_, _ = c.Writer.Write(preBody)
	})
	r.GET("/plain", func(c *gin.Context) { c.Data(http.StatusOK, "text/plain", []byte("small")) })
	r.GET("/image", func(c *gin.Context) { c.Data(http.StatusOK, "image/png", []byte("PNGDATA")) })
	r.HEAD("/plain", func(c *gin.Context) {
		c.Header("Content-Type", "text/plain")
		c.Header("Content-Length", "5")
		c.Status(http.StatusOK)
	})

	// Compressible identity response (client does not accept gzip) still gets Vary.
	req := httptest.NewRequest(http.MethodGet, "/plain", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Header().Get("Vary") != "Accept-Encoding" || w.Header().Get("Content-Encoding") != "" {
		t.Fatalf("identity plain headers Vary=%q CE=%q", w.Header().Get("Vary"), w.Header().Get("Content-Encoding"))
	}
	// Non-compressible response has no Vary.
	req = httptest.NewRequest(http.MethodGet, "/image", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Header().Get("Vary") != "" {
		t.Fatalf("image Vary = %q, want empty", w.Header().Get("Vary"))
	}
	// HEAD: no compression, no body, Vary still present.
	req = httptest.NewRequest(http.MethodHead, "/plain", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Body.Len() != 0 || w.Header().Get("Content-Encoding") != "" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("HEAD plain status=%d body=%q CE=%q Vary=%q", w.Code, w.Body.String(), w.Header().Get("Content-Encoding"), w.Header().Get("Vary"))
	}
	// Already-encoded response is not compressed twice or mutated.
	req = httptest.NewRequest(http.MethodGet, "/precompressed", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Body.String() != string(preBody) || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("precompressed response mutated: %q CE=%q", w.Body.String(), w.Header().Get("Content-Encoding"))
	}
	// Vary is not duplicated.
	if got := strings.Join(w.Header().Values("Vary"), ","); strings.Count(got, "Accept-Encoding") != 1 {
		t.Fatalf("duplicate Vary: %q", got)
	}
}

func TestOpenAPICachingETagVaryHeadAnd304(t *testing.T) {
	r := New(deps(nil))
	rec, _ := do(t, r, http.MethodGet, "/openapi.json", map[string]string{"Accept-Encoding": "identity"})
	if rec.Code != http.StatusOK || rec.Header().Get("Vary") != "Accept-Encoding" || rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("identity openapi: %d Vary=%q CE=%q", rec.Code, rec.Header().Get("Vary"), rec.Header().Get("Content-Encoding"))
	}
	idETag := rec.Header().Get("ETag")
	if idETag == "" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("identity etag/ct = %q / %q", idETag, rec.Header().Get("Content-Type"))
	}

	recGz, _ := do(t, r, http.MethodGet, "/openapi.json", map[string]string{"Accept-Encoding": "gzip"})
	if recGz.Code != http.StatusOK || recGz.Header().Get("Content-Encoding") != "gzip" || recGz.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("gzip openapi: %d CE=%q Vary=%q", recGz.Code, recGz.Header().Get("Content-Encoding"), recGz.Header().Get("Vary"))
	}
	gzETag := recGz.Header().Get("ETag")
	if gzETag == idETag || gzETag == "" {
		t.Fatalf("per-encoding etags equal/empty: identity=%q gzip=%q", idETag, gzETag)
	}
	zr, err := gzip.NewReader(recGz.Body)
	if err != nil {
		t.Fatal(err)
	}
	unz, _ := io.ReadAll(zr)
	if !strings.Contains(string(unz), `"openapi"`) {
		t.Fatalf("gzip body not OpenAPI JSON: %q", unz[:min(80, len(unz))])
	}

	// Matching token / list / wildcard / weak form produce 304 without a body.
	for _, inm := range []string{idETag, `"nope", ` + idETag, "*", "W/" + idETag} {
		rec304, _ := do(t, r, http.MethodGet, "/openapi.json", map[string]string{"If-None-Match": inm})
		if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
			t.Fatalf("If-None-Match %q: %d body=%d, want 304 empty", inm, rec304.Code, rec304.Body.Len())
		}
		if rec304.Header().Get("ETag") != idETag || rec304.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("304 headers etag=%q vary=%q", rec304.Header().Get("ETag"), rec304.Header().Get("Vary"))
		}
	}
	// Substring collision and cross-encoding ETag do not 304.
	for _, inm := range []string{`"x` + strings.Trim(idETag, `"`) + `y"`, gzETag} {
		rec, _ := do(t, r, http.MethodGet, "/openapi.json", map[string]string{"If-None-Match": inm, "Accept-Encoding": "identity"})
		if rec.Code != http.StatusOK {
			t.Fatalf("non-matching If-None-Match %q returned %d, want 200", inm, rec.Code)
		}
	}
	// HEAD returns headers (including gzip Content-Length) and no body.
	recHead, _ := do(t, r, http.MethodHead, "/openapi.json", map[string]string{"Accept-Encoding": "gzip"})
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 || recHead.Header().Get("Content-Encoding") != "gzip" || recHead.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD openapi: %d len=%d CE=%q CL=%q", recHead.Code, recHead.Body.Len(), recHead.Header().Get("Content-Encoding"), recHead.Header().Get("Content-Length"))
	}
}

func cacheTestFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html><html><body>herald</body></html>")},
		"assets/app-abc.js": {Data: []byte("console.log('herald');" + strings.Repeat("//padding\n", 80))},
		"assets/tiny.css":   {Data: []byte("a{b:c}")},
		"icon.png":          {Data: []byte("\x89PNG\r\n\x1a\nbinary")},
	}
}

func TestDashboardPrecompressedVariantsETagVaryHeadAnd304(t *testing.T) {
	d := deps(nil)
	d.WebFS = cacheTestFS()
	r := New(d)

	// Identity asset.
	rec, _ := do(t, r, http.MethodGet, "/assets/app-abc.js", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "" || rec.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("identity asset: %d CE=%q Vary=%q", rec.Code, rec.Header().Get("Content-Encoding"), rec.Header().Get("Vary"))
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "javascript") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("asset headers CT=%q nosniff=%q", rec.Header().Get("Content-Type"), rec.Header().Get("X-Content-Type-Options"))
	}
	if rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("asset cache control = %q", rec.Header().Get("Cache-Control"))
	}
	idETag := rec.Header().Get("ETag")
	idBody := rec.Body.String()

	// Gzip asset.
	recGz, _ := do(t, r, http.MethodGet, "/assets/app-abc.js", map[string]string{"Accept-Encoding": "gzip"})
	if recGz.Code != http.StatusOK || recGz.Header().Get("Content-Encoding") != "gzip" || recGz.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("gzip asset: %d CE=%q Vary=%q", recGz.Code, recGz.Header().Get("Content-Encoding"), recGz.Header().Get("Vary"))
	}
	gzETag := recGz.Header().Get("ETag")
	if gzETag == "" || gzETag == idETag {
		t.Fatalf("per-encoding ETags: identity=%q gzip=%q", idETag, gzETag)
	}
	if recGz.Header().Get("Content-Length") != "" && recGz.Header().Get("Content-Length") != itoa(recGz.Body.Len()) {
		t.Fatalf("Content-Length=%q body=%d", recGz.Header().Get("Content-Length"), recGz.Body.Len())
	}
	zr, err := gzip.NewReader(recGz.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	unz, _ := io.ReadAll(zr)
	if string(unz) != idBody {
		t.Fatalf("gunzipped asset mismatch")
	}

	// Small text asset is also precompressed (startup compression, not size threshold).
	recTiny, _ := do(t, r, http.MethodGet, "/assets/tiny.css", map[string]string{"Accept-Encoding": "gzip"})
	if recTiny.Code != http.StatusOK || recTiny.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("tiny css gzip: %d CE=%q", recTiny.Code, recTiny.Header().Get("Content-Encoding"))
	}

	// Gzip 304 via exact token, list, weak; body empty.
	for _, inm := range []string{gzETag, `"other", ` + gzETag, "W/" + gzETag} {
		rec304, _ := do(t, r, http.MethodGet, "/assets/app-abc.js", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": inm})
		if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 || rec304.Header().Get("ETag") != gzETag || rec304.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("304 for %q: code=%d body=%d etag=%q vary=%q", inm, rec304.Code, rec304.Body.Len(), rec304.Header().Get("ETag"), rec304.Header().Get("Vary"))
		}
	}
	// Substring/cross-variant If-None-Match must not 304.
	for _, inm := range []string{`"x` + strings.Trim(gzETag, `"`) + `y"`, idETag} {
		rec, _ := do(t, r, http.MethodGet, "/assets/app-abc.js", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": inm})
		if rec.Code != http.StatusOK {
			t.Fatalf("non-matching If-None-Match %q returned %d, want 200", inm, rec.Code)
		}
	}
	// HEAD with gzip returns compressed headers without a body.
	recHead, _ := do(t, r, http.MethodHead, "/assets/app-abc.js", map[string]string{"Accept-Encoding": "gzip"})
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 || recHead.Header().Get("Content-Encoding") != "gzip" || recHead.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD asset: code=%d body=%d CE=%q CL=%q", recHead.Code, recHead.Body.Len(), recHead.Header().Get("Content-Encoding"), recHead.Header().Get("Content-Length"))
	}

	// Binary asset has no Vary/gzip and streams identity.
	recPng, _ := do(t, r, http.MethodGet, "/icon.png", map[string]string{"Accept-Encoding": "gzip"})
	if recPng.Code != http.StatusOK || recPng.Header().Get("Content-Encoding") != "" || recPng.Header().Get("Vary") != "" {
		t.Fatalf("png: %d CE=%q Vary=%q", recPng.Code, recPng.Header().Get("Content-Encoding"), recPng.Header().Get("Vary"))
	}

	// index.html: no-cache, precompressed with Vary, and deep links serve it.
	for _, path := range []string{"/", "/p/acme/emails"} {
		recIdx, _ := do(t, r, http.MethodGet, path, map[string]string{"Accept-Encoding": "gzip"})
		if recIdx.Code != http.StatusOK || recIdx.Header().Get("Cache-Control") != "no-cache" || recIdx.Header().Get("Content-Encoding") != "gzip" || recIdx.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("index %s: code=%d cache=%q CE=%q vary=%q", path, recIdx.Code, recIdx.Header().Get("Cache-Control"), recIdx.Header().Get("Content-Encoding"), recIdx.Header().Get("Vary"))
		}
	}

	// Reserved unknown API-ish paths stay JSON 404, never the SPA shell.
	for _, path := range []string{"/feedback/nope", "/metrics/nope", "/feedback"} {
		recRes, _ := do(t, r, http.MethodGet, path, nil)
		if recRes.Code != http.StatusNotFound {
			t.Fatalf("reserved path %s returned %d, want 404", path, recRes.Code)
		}
	}
	// Missing dotted asset is a 404.
	if recMissing, _ := do(t, r, http.MethodGet, "/assets/missing.js", nil); recMissing.Code != http.StatusNotFound {
		t.Fatalf("missing asset returned %d", recMissing.Code)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
