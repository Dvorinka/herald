package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// traceMiddleware records one server span per /v1 request. It runs after
// requestID, so the span carries herald's request_id, and it extracts any
// upstream traceparent so herald continues the caller's trace; handlers
// and store calls below it inherit the span through the request context.
// The span is named after the route template (never the raw path) once
// routing has settled, and carries the method, route and status code.
// Non-/v1 traffic (health probes, the dashboard, /metrics) is not traced.
//
// A nil provider means tracing is disabled: the middleware is a pass-
// through, and router.New does not register it at all in that case.
func traceMiddleware(tp trace.TracerProvider) gin.HandlerFunc {
	if tp == nil {
		return func(c *gin.Context) { c.Next() }
	}
	tracer := tp.Tracer("herald/http")
	propagator := propagation.TraceContext{}
	return func(c *gin.Context) {
		if c.Request.URL.Path != "/v1" && !strings.HasPrefix(c.Request.URL.Path, "/v1/") {
			c.Next()
			return
		}
		ctx := propagator.Extract(c.Request.Context(), propagation.HeaderCarrier(c.Request.Header))
		ctx, span := tracer.Start(ctx, "http.request", trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()
		c.Request = c.Request.WithContext(ctx)
		c.Next()

		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		status := c.Writer.Status()
		span.SetName(c.Request.Method + " " + route)
		span.SetAttributes(
			attribute.String("http.request.method", c.Request.Method),
			attribute.String("http.route", route),
			attribute.Int("http.response.status_code", status),
			attribute.String("herald.request_id", c.GetString(ctxRequestID)),
		)
		if status >= 500 {
			span.SetStatus(codes.Error, http.StatusText(status))
		}
	}
}
