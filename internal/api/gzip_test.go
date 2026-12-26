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
	r.HEAD("/big.json", func(c *gin.Context) { c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(bigJSON)) })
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

	t.Run("HEAD compresses headers without a body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodHead, "/big.json", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d", w.Code)
		}
		if w.Body.Len() != 0 {
			t.Fatalf("HEAD body len = %d, want 0", w.Body.Len())
		}
		if got := w.Header().Get("Content-Encoding"); got != "" && got != "gzip" {
			t.Fatalf("Content-Encoding = %q", got)
		}
		if w.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("Vary = %q", w.Header().Get("Vary"))
		}
	})

	t.Run("streaming SSE bypass flushes without compression", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		stream := gin.New()
		stream.Use(gzipMiddleware())
		stream.GET("/v1/events/stream", func(c *gin.Context) {
			c.Header("Content-Type", "text/event-stream")
			c.Status(http.StatusOK)
			_, _ = c.Writer.WriteString("data: {\"id\":\"ev_1\"}\n\n")
			c.Writer.Flush()
			_, _ = c.Writer.WriteString("data: {\"id\":\"ev_2\"}\n\n")
		})
		stream.GET("/other-stream", func(c *gin.Context) {
			c.Header("Content-Type", "text/event-stream")
			c.Status(http.StatusOK)
			_, _ = c.Writer.WriteString(strings.Repeat(": ok\n", 200))
			c.Writer.Flush()
		})
		for _, path := range []string{"/v1/events/stream", "/other-stream"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			w := httptest.NewRecorder()
			stream.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s status = %d", path, w.Code)
			}
			if ce := w.Header().Get("Content-Encoding"); ce != "" {
				t.Fatalf("%s Content-Encoding = %q, want empty", path, ce)
			}
			if !strings.Contains(w.Body.String(), "data:") && !strings.Contains(w.Body.String(), ": ok") {
				t.Fatalf("%s stream body = %q", path, w.Body.String())
			}
			if w.Flushed == false {
				t.Fatalf("%s was not flushed", path)
			}
		}
	})

	t.Run("pre-set headers are preserved", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		h := gin.New()
		h.Use(gzipMiddleware())
		body := strings.Repeat(`{"padding":"x"}`, 80)
		h.GET("/cached.json", func(c *gin.Context) {
			c.Header("Cache-Control", "public, max-age=60")
			c.Header("Vary", "Accept-Encoding, Origin")
			c.Data(http.StatusOK, "application/json", []byte(body))
		})
		h.GET("/encoded", func(c *gin.Context) {
			c.Header("Content-Type", "text/plain")
			c.Header("Content-Encoding", "gzip")
			c.Header("Vary", "Accept-Encoding")
			c.Header("Cache-Control", "private")
			c.Writer.WriteHeader(http.StatusOK)
			_, _ = c.Writer.Write([]byte("already-encoded"))
		})
		h.GET("/small-cached.json", func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Data(http.StatusOK, "application/json", []byte(`{"ok":true}`))
		})

		req := httptest.NewRequest(http.MethodGet, "/cached.json", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("cached.json status=%d CE=%q", w.Code, w.Header().Get("Content-Encoding"))
		}
		if got := w.Header().Get("Cache-Control"); got != "public, max-age=60" {
			t.Fatalf("Cache-Control = %q, want preserved", got)
		}
		varyTokens := map[string]int{}
		for _, v := range w.Header().Values("Vary") {
			for _, tok := range strings.Split(v, ",") {
				varyTokens[strings.TrimSpace(tok)]++
			}
		}
		if varyTokens["Accept-Encoding"] != 1 || varyTokens["Origin"] != 1 {
			t.Fatalf("Vary tokens = %v, want one Accept-Encoding and one Origin", varyTokens)
		}

		req = httptest.NewRequest(http.MethodGet, "/encoded", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if got := w.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("pre-encoded Content-Encoding = %q", got)
		}
		if got := w.Header().Get("Cache-Control"); got != "private" {
			t.Fatalf("pre-encoded Cache-Control = %q", got)
		}
		if w.Body.String() != "already-encoded" {
			t.Fatalf("pre-encoded body = %q, want untouched", w.Body.String())
		}
		if got := w.Header().Get("Vary"); got != "Accept-Encoding" {
			t.Fatalf("pre-encoded Vary = %q", got)
		}

		req = httptest.NewRequest(http.MethodGet, "/small-cached.json", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("small-cached Cache-Control = %q", got)
		}
		if w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("small-cached Content-Encoding = %q", w.Header().Get("Content-Encoding"))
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
