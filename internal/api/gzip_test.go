package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestGzipMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gzipMiddleware())
	bigJSON := `{"data":"` + strings.Repeat("herald-message-payload-", 80) + `"}`
	r.GET("/big.json", func(c *gin.Context) { c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(bigJSON)) })
	r.GET("/small.json", func(c *gin.Context) { c.Data(http.StatusOK, "application/json", []byte(`{"ok":true}`)) })
	r.GET("/v1/inbound/in_1/raw", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/plain", []byte(strings.Repeat("From: a@b.test\r\n", 80)))
	})
	r.GET("/v1/events/stream", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/event-stream", []byte(strings.Repeat(": ok\n\n", 150)))
	})
	r.GET("/assets/font.woff2", func(c *gin.Context) { c.Data(http.StatusOK, "font/woff2", []byte(strings.Repeat("0", 1024))) })

	t.Run("compresses large JSON when accepted", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/big.json", nil)
		req.Header.Set("Accept-Encoding", "gzip, deflate")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d", w.Code)
		}
		if got := w.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if w.Body.Len() >= len(bigJSON) {
			t.Fatalf("compressed len %d not smaller than raw %d", w.Body.Len(), len(bigJSON))
		}
		gr, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatalf("gzip reader: %v", err)
		}
		defer gr.Close()
		out, err := io.ReadAll(gr)
		if err != nil {
			t.Fatalf("gunzip: %v", err)
		}
		if string(out) != bigJSON {
			t.Fatalf("gunzipped body mismatch")
		}
	})

	t.Run("skips small JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/small.json", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("unexpected Content-Encoding: %q", w.Header().Get("Content-Encoding"))
		}
		if w.Body.String() != `{"ok":true}` {
			t.Fatalf("body = %q", w.Body.String())
		}
	})

	for _, tc := range []struct{ name, path, ae string }{
		{"bypasses raw inbound MIME", "/v1/inbound/in_1/raw", "gzip"},
		{"bypasses SSE stream", "/v1/events/stream", "gzip"},
		{"bypasses woff2 font", "/assets/font.woff2", "gzip"},
		{"respects gzip q=0", "/big.json", "gzip;q=0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Accept-Encoding", tc.ae)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Header().Get("Content-Encoding") != "" {
				t.Fatalf("unexpected Content-Encoding %q on %s", w.Header().Get("Content-Encoding"), tc.path)
			}
		})
	}
}
