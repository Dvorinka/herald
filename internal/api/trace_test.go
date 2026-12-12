package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func attrString(span sdktrace.ReadOnlySpan, key string) string {
	for _, kv := range span.Attributes() {
		if string(kv.Key) == key {
			return kv.Value.AsString()
		}
	}
	return ""
}

func attrInt(span sdktrace.ReadOnlySpan, key string) int64 {
	for _, kv := range span.Attributes() {
		if string(kv.Key) == key {
			return kv.Value.AsInt64()
		}
	}
	return -1
}

// TestTraceMiddlewareRecordsSpan drives the tracing middleware on a bare
// engine (no database) and asserts the recorded span's name and attributes.
func TestTraceMiddlewareRecordsSpan(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	defer func() { _ = tp.Shutdown(t.Context()) }()

	var handlerTraceID string
	r := gin.New()
	r.Use(requestID(), traceMiddleware(tp))
	r.GET("/v1/emails/:id", func(c *gin.Context) {
		handlerTraceID = trace.SpanContextFromContext(c.Request.Context()).TraceID().String()
		c.JSON(http.StatusCreated, gin.H{"id": c.Param("id")})
	})
	r.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })

	req := httptest.NewRequest(http.MethodGet, "/v1/emails/em_123", nil)
	req.Header.Set("X-Request-Id", "req_trace1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	ended := rec.Ended()
	if len(ended) != 1 {
		t.Fatalf("ended spans = %d, want 1: %+v", len(ended), ended)
	}
	span := ended[0]
	if span.Name() != "GET /v1/emails/:id" {
		t.Fatalf("span name = %q, want route template", span.Name())
	}
	if got := attrString(span, "http.request.method"); got != "GET" {
		t.Fatalf("http.request.method = %q", got)
	}
	if got := attrString(span, "http.route"); got != "/v1/emails/:id" {
		t.Fatalf("http.route = %q", got)
	}
	if got := attrInt(span, "http.response.status_code"); got != 201 {
		t.Fatalf("http.response.status_code = %d, want 201", got)
	}
	if got := attrString(span, "herald.request_id"); got != "req_trace1" {
		t.Fatalf("herald.request_id = %q, want the caller's request id", got)
	}
	if handlerTraceID == "" || handlerTraceID == "00000000000000000000000000000000" {
		t.Fatal("handler did not see a span context on the request")
	}
	if span.SpanContext().TraceID().String() != handlerTraceID {
		t.Fatalf("span trace id %s != handler trace id %s", span.SpanContext().TraceID(), handlerTraceID)
	}

	// Non-/v1 routes are not traced.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if got := len(rec.Ended()); got != 1 {
		t.Fatalf("ended spans after /healthz = %d, want still 1", got)
	}
}

// TestTraceMiddlewareDisabled is the nil-provider pass-through: no span,
// request untouched apart from requestID.
func TestTraceMiddlewareDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(requestID(), traceMiddleware(nil))
	r.GET("/v1/emails/:id", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{}) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/emails/em_1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
}
