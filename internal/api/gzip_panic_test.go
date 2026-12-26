package api

import (
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func panicRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(recovery(slog.New(slog.NewTextHandler(io.Discard, nil))), gzipMiddleware())
	r.GET("/panic-buffered", func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		c.Writer.WriteHeader(http.StatusOK)
		_, _ = c.Writer.Write([]byte(`{"partial":true`))
		panic("boom after buffered write")
	})
	r.GET("/panic-header", func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		c.Writer.WriteHeader(http.StatusOK)
		panic("boom after header")
	})
	r.GET("/panic-empty", func(c *gin.Context) {
		c.Header("Content-Type", "text/plain")
		panic("boom before write")
	})
	r.GET("/panic-cache", func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		c.Header("Cache-Control", "public, max-age=300")
		c.Header("Vary", "Accept-Encoding, Origin")
		c.Header("ETag", `"partial-etag"`)
		c.Header("Last-Modified", "Wed, 21 Oct 2015 07:28:00 GMT")
		c.Header("Content-Disposition", `attachment; filename="partial.json"`)
		c.Writer.WriteHeader(http.StatusOK)
		_, _ = c.Writer.Write([]byte(`{"partial":true`))
		panic("boom after cached partial write")
	})
	r.GET("/ok", func(c *gin.Context) {
		big := `{"data":"` + strings.Repeat("herald-message-payload-", 80) + `"}`
		c.Data(http.StatusOK, "application/json", []byte(big))
	})
	return r
}

func TestGzipMiddlewarePanicDoesNotFlushPartialResponse(t *testing.T) {
	r := panicRouter()
	for _, path := range []string{"/panic-buffered", "/panic-header", "/panic-empty"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500 (headers: %v)", w.Code, w.Header())
			}
			if ce := w.Header().Get("Content-Encoding"); ce != "" {
				t.Fatalf("Content-Encoding = %q, want empty on the 500", ce)
			}
			if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Fatalf("Content-Type = %q, want JSON error envelope", ct)
			}
			body := w.Body.String()
			if strings.Contains(body, "partial") {
				t.Fatalf("buffered partial body leaked into the 500 response: %q", body)
			}
			if !strings.Contains(body, `"internal_error"`) {
				t.Fatalf("body = %q, want the recovery error envelope", body)
			}
		})
	}
}

func TestGzipMiddlewarePoolUsableAfterPanic(t *testing.T) {
	r := panicRouter()
	req := httptest.NewRequest(http.MethodGet, "/panic-buffered", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(httptest.NewRecorder(), req)

	req = httptest.NewRequest(http.MethodGet, "/ok", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("after panic: status=%d CE=%q", w.Code, w.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatalf("gzip reader after panic: %v", err)
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip after panic: %v", err)
	}
	if !strings.Contains(string(out), "herald-message-payload-") {
		t.Fatalf("decompressed body missing payload: %q", out[:min(60, len(out))])
	}
}

func TestGzipMiddlewarePanicClearsCacheHeadersOn500(t *testing.T) {
	r := panicRouter()
	req := httptest.NewRequest(http.MethodGet, "/panic-cache", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store on recovery 500", got)
	}
	for _, h := range []string{"Content-Encoding", "Content-Disposition", "ETag", "Last-Modified", "Expires", "Pragma"} {
		if got := w.Header().Get(h); got != "" {
			t.Errorf("%s = %q, want cleared on recovery 500", h, got)
		}
	}
	if strings.Contains(w.Body.String(), "partial") || !strings.Contains(w.Body.String(), `"internal_error"`) {
		t.Fatalf("body = %q, want only the recovery error envelope", w.Body.String())
	}
}
