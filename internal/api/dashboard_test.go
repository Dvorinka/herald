package api

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// nonSeekFS wraps an fs.FS so Open returns files that hide io.Seeker,
// exercising serveDashboardFile's ReadAll fallback (embed.FS files are
// seekable and take the zero-copy path).
type nonSeekFS struct{ inner fs.FS }

func (n nonSeekFS) Open(name string) (fs.File, error) {
	f, err := n.inner.Open(name)
	if err != nil {
		return nil, err
	}
	return nonSeekFile{f}, nil
}

type nonSeekFile struct{ fs.File }

func dashboardFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html><title>herald app</title>")},
		"assets/app-abc.js": {Data: []byte("console.log(1)")},
		"favicon.svg":       {Data: []byte("<svg/>")},
	}
}

func dashboardRouter(t *testing.T, files fstest.MapFS) *Deps {
	t.Helper()
	d := deps(nil)
	d.WebFS = files
	return &d
}

func TestDashboardServesShellAndAssets(t *testing.T) {
	d := dashboardRouter(t, dashboardFS())
	r := New(*d)

	cases := []struct {
		name      string
		path      string
		wantBody  string
		wantCache string
		wantType  string
	}{
		{"root", "/", "herald app", "no-cache", "text/html"},
		{"spa deep link", "/p/acme/emails/em_123", "herald app", "no-cache", "text/html"},
		{"hashed asset", "/assets/app-abc.js", "console.log(1)", "public, max-age=31536000, immutable", "javascript"},
		{"public file", "/favicon.svg", "<svg/>", "public, max-age=3600", "svg"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := do(t, r, http.MethodGet, tc.path, nil)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("GET %s: %d %q, want the dashboard asset", tc.path, rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.wantCache {
				t.Fatalf("GET %s: Cache-Control %q, want %q", tc.path, got, tc.wantCache)
			}
			if got := rec.Header().Get("Content-Type"); !strings.Contains(got, tc.wantType) {
				t.Fatalf("GET %s: Content-Type %q, want it to contain %q", tc.path, got, tc.wantType)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("GET %s: X-Content-Type-Options %q", tc.path, got)
			}
		})
	}

	// HEAD serves headers without a body.
	rec, _ := do(t, r, http.MethodHead, "/", nil)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD /: %d with a %d-byte body", rec.Code, rec.Body.Len())
	}
}

func TestDashboardSeekableAndNonSeekableServeRanges(t *testing.T) {
	variants := []struct {
		name  string
		files fs.FS
	}{
		{"seekable MapFS", dashboardFS()},
		{"non-seekable wrapper", nonSeekFS{dashboardFS()}},
	}
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			d := deps(nil)
			d.WebFS = v.files
			r := New(d)
			// Full body plus cache headers.
			rec, _ := do(t, r, http.MethodGet, "/assets/app-abc.js", nil)
			if rec.Code != http.StatusOK || rec.Body.String() != "console.log(1)" {
				t.Fatalf("GET asset: %d %q", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
				t.Fatalf("Cache-Control %q", got)
			}
			// Range request: ServeContent must honor it on both paths.
			rec, _ = do(t, r, http.MethodGet, "/assets/app-abc.js", map[string]string{"Range": "bytes=0-3"})
			if rec.Code != http.StatusPartialContent || rec.Body.String() != "cons" {
				t.Fatalf("range GET: %d %q, want 206 cons", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Range"); !strings.HasPrefix(got, "bytes 0-3/") {
				t.Fatalf("Content-Range %q", got)
			}
		})
	}
}

func TestDashboardLeavesAPIAndUnknownPathsJSON(t *testing.T) {
	d := dashboardRouter(t, dashboardFS())
	r := New(*d)

	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"unknown v1 route", http.MethodGet, "/v1/nope"},
		{"unknown resend route", http.MethodGet, "/resend/nope"},
		{"missing asset", http.MethodGet, "/assets/missing.js"},
		{"missing root file", http.MethodGet, "/missing.png"},
		{"post to a page", http.MethodPost, "/p/acme/emails"},
		{"post to root", http.MethodPost, "/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, body := do(t, r, tc.method, tc.path, nil)
			if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
				t.Fatalf("%s %s: %d %q, want 404 not_found JSON", tc.method, tc.path, rec.Code, rec.Body)
			}
		})
	}

	// The registered probes are untouched by the fallback.
	if rec, _ := do(t, r, http.MethodGet, "/healthz", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz: %d", rec.Code)
	}
}

func TestDashboardWithoutBuiltAssetsSaysSo(t *testing.T) {
	d := dashboardRouter(t, fstest.MapFS{".gitkeep": {Data: nil}})
	r := New(*d)

	rec, _ := do(t, r, http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "built without dashboard assets") {
		t.Fatalf("GET / without index.html: %d %q", rec.Code, rec.Body)
	}
	rec, body := do(t, r, http.MethodGet, "/assets/missing.js", nil)
	if rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("missing asset without a build: %d %q", rec.Code, rec.Body)
	}
}
