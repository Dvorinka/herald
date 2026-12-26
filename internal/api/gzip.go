package api

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

const gzipMinBytes = 512

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

// acceptsGzip reports whether Accept-Encoding permits gzip. An explicit
// gzip entry wins over "*", q=0 excludes, invalid q values are treated as 0,
// and matching is token-based (gzip;q=0, *;q=1 is false).
func acceptsGzip(header string) bool {
	if header == "" {
		return false
	}
	var gzipQ, starQ *float64
	for _, part := range strings.Split(header, ",") {
		tok := strings.TrimSpace(strings.ToLower(part))
		if tok == "" {
			continue
		}
		enc, params, _ := strings.Cut(tok, ";")
		enc = strings.TrimSpace(enc)
		if enc != "gzip" && enc != "*" {
			continue
		}
		q := 1.0
		valid := true
		for _, p := range strings.Split(params, ";") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			k, v, ok := strings.Cut(p, "=")
			if !ok || strings.TrimSpace(k) != "q" {
				continue
			}
			parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || math.IsNaN(parsed) || parsed < 0 || parsed > 1 {
				valid = false
				break
			}
			q = parsed
		}
		if !valid {
			q = 0
		}
		qq := q
		if enc == "gzip" {
			gzipQ = &qq
		} else {
			starQ = &qq
		}
	}
	if gzipQ != nil {
		return *gzipQ > 0
	}
	if starQ != nil {
		return *starQ > 0
	}
	return false
}

func skipGzipPath(urlPath string) bool {
	if urlPath == "/v1/events/stream" || urlPath == "/openapi.json" {
		return true
	}
	if strings.HasPrefix(urlPath, "/v1/inbound/") && (strings.HasSuffix(urlPath, "/raw") || strings.Contains(urlPath, "/attachments/")) {
		return true
	}
	if strings.HasPrefix(urlPath, "/v1/emails/") && strings.Contains(urlPath, "/attachments/") {
		return true
	}
	if strings.HasPrefix(urlPath, "/v1/voice/calls/") && strings.HasSuffix(urlPath, "/recording") {
		return true
	}
	switch strings.ToLower(path.Ext(urlPath)) {
	case ".woff2", ".woff", ".webp", ".png", ".jpg", ".jpeg", ".gif", ".gz", ".br", ".zip", ".mp3", ".wav", ".ogg", ".mp4":
		return true
	}
	return false
}

func isCompressibleType(ct string) bool {
	if ct == "" {
		return false
	}
	media, _, _ := strings.Cut(strings.ToLower(ct), ";")
	media = strings.TrimSpace(media)
	if strings.HasPrefix(media, "text/") {
		return media != "text/event-stream"
	}
	switch media {
	case "application/json", "application/javascript", "text/javascript", "image/svg+xml", "application/xml", "application/x-ndjson":
		return true
	}
	return strings.HasSuffix(media, "+json") || strings.HasSuffix(media, "+xml")
}

// addVary appends one Vary token unless it is already present (case-insensitive).
func addVary(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for _, tok := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}

// gzipMiddleware compresses eligible 2xx responses >= 512 bytes with gzip
// (BestSpeed) while bypassing SSE streams, raw MIME/attachment downloads,
// pre-compressed assets, and already-encoded responses. Compressible
// responses always carry Vary: Accept-Encoding, including identity answers
// and HEAD requests.
func gzipMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if skipGzipPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		orig := c.Writer
		gw := &gzipResponseWriter{
			ResponseWriter: orig,
			acceptGzip:     acceptsGzip(c.GetHeader("Accept-Encoding")),
			head:           c.Request.Method == http.MethodHead,
		}
		c.Writer = gw
		defer func() {
			if p := recover(); p != nil {
				// A handler panicked after buffering or recording a 2xx
				// status. Do not flush that partial response over the
				// 500 recovery() is about to write: drop the buffer,
				// recycle any gzip writer without touching orig, and
				// let the outer recovery middleware see the panic.
				gw.abort()
				c.Writer = orig
				panic(p)
			}
			_ = gw.finish()
			c.Writer = orig
		}()
		c.Next()
	}
}

type gzipResponseWriter struct {
	gin.ResponseWriter
	acceptGzip  bool
	head        bool
	buf         bytes.Buffer
	gz          *gzip.Writer
	decided     bool
	compressing bool
	wroteHeader bool
	status      int
}

func (w *gzipResponseWriter) WriteHeader(code int) {
	if code <= 0 || w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = code
	// Defer Content-Type inspection until Write because Gin calls Status()
	// before renderers populate the Content-Type header.
	if code < 200 || code >= 300 || code == http.StatusNoContent || w.Header().Get("Content-Encoding") != "" {
		w.decided = true
		w.compressing = false
		if isCompressibleType(w.Header().Get("Content-Type")) {
			addVary(w.Header(), "Accept-Encoding")
		}
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *gzipResponseWriter) WriteHeaderNow() {
	if !w.decided && w.buf.Len() == 0 {
		// Gin's Render calls WriteHeaderNow on empty/streaming responses.
		w.startBypass()
	}
	if w.decided {
		w.ResponseWriter.WriteHeaderNow()
	}
}

func (w *gzipResponseWriter) startBypass() {
	if w.decided {
		return
	}
	w.decided = true
	w.compressing = false
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if isCompressibleType(w.Header().Get("Content-Type")) {
		addVary(w.Header(), "Accept-Encoding")
	}
	w.ResponseWriter.WriteHeader(w.status)
	if w.buf.Len() > 0 {
		_, _ = w.ResponseWriter.Write(w.buf.Bytes())
		w.buf.Reset()
	}
}

func (w *gzipResponseWriter) startCompress() {
	w.decided = true
	w.compressing = true
	if w.status == 0 {
		w.status = http.StatusOK
	}
	h := w.Header()
	addVary(h, "Accept-Encoding")
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	w.ResponseWriter.WriteHeader(w.status)
	// SAFETY: pool only stores *gzip.Writer constructed in gzipWriterPool.New.
	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(w.ResponseWriter)
	w.gz = gz
	if w.buf.Len() > 0 {
		_, _ = w.gz.Write(w.buf.Bytes())
		w.buf.Reset()
	}
}

func (w *gzipResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.head {
		if !w.decided {
			w.startBypass()
		}
		return len(p), nil
	}
	if w.decided {
		if w.compressing {
			return w.gz.Write(p)
		}
		return w.ResponseWriter.Write(p)
	}
	// Re-check Content-Type in case Gin set it lazily just before Write.
	if w.Header().Get("Content-Encoding") != "" || !isCompressibleType(w.Header().Get("Content-Type")) {
		w.startBypass()
		return w.ResponseWriter.Write(p)
	}
	if !w.acceptGzip {
		w.startBypass()
		return w.ResponseWriter.Write(p)
	}
	n, _ := w.buf.Write(p)
	if w.buf.Len() >= gzipMinBytes {
		w.startCompress()
	}
	return n, nil
}

func (w *gzipResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *gzipResponseWriter) Flush() {
	if !w.decided {
		w.startBypass()
	} else if w.compressing && w.gz != nil {
		_ = w.gz.Flush()
	}
	w.ResponseWriter.Flush()
}

func (w *gzipResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijack not supported")
	}
	return hj.Hijack()
}

// abort discards a partially produced response after a panic. Any bytes
// already flushed to the underlying writer cannot be recalled, but the
// buffered prefix is dropped and the pooled writer is returned without a
// trailer so it never writes to the connection after abort. Limitation: once
// startCompress or startBypass has written the status/headers to the
// underlying writer (compressed responses over 512 bytes or identity
// bypasses), that response is already committed and recovery cannot turn it
// into a 500; only buffered responses are fully replaceable.
func (w *gzipResponseWriter) abort() {
	w.buf.Reset()
	if w.gz != nil {
		w.gz.Reset(io.Discard)
		gzipWriterPool.Put(w.gz)
		w.gz = nil
	}
	w.decided = true
	w.compressing = false
}

func (w *gzipResponseWriter) finish() error {
	if !w.decided {
		// Response ended below gzipMinBytes (or empty): send uncompressed.
		if w.wroteHeader || w.buf.Len() > 0 {
			w.startBypass()
		} else if isCompressibleType(w.Header().Get("Content-Type")) {
			addVary(w.Header(), "Accept-Encoding")
		}
		return nil
	}
	if w.compressing && w.gz != nil {
		err := w.gz.Close()
		w.gz.Reset(io.Discard)
		gzipWriterPool.Put(w.gz)
		w.gz = nil
		return err
	}
	return nil
}
