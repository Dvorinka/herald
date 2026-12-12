// Package telemetry builds herald's opt-in OpenTelemetry tracing.
//
// Tracing is disabled unless an OTLP endpoint is configured; callers pass a
// nil trace.TracerProvider around in that case and neither the HTTP
// middleware nor the worker spans are created at all. When enabled, spans
// are exported over OTLP/HTTP to a collector (see docs/deploy.md).
package telemetry

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.30.0"
	"go.opentelemetry.io/otel/trace"
)

const defaultServiceName = "herald"

// DefaultSampleRatio is the fraction of root spans sampled when
// HERALD_OTLP_SAMPLE_RATIO is unset. 1 samples everything; the sampler is
// parent-based, so a sampled upstream trace is always continued.
const DefaultSampleRatio = 1.0

// Config is the validated tracing configuration. The zero value is disabled.
type Config struct {
	// Endpoint is the OTLP/HTTP target: host[:port] (plain HTTP, exporter
	// appends /v1/traces) or an http(s) URL used as-is (a URL with no path
	// gets /v1/traces appended). Empty disables tracing.
	Endpoint string
	// SampleRatio is the root-span sampling fraction in [0, 1], applied
	// through a parent-based sampler. ConfigFromEnv defaults it to
	// DefaultSampleRatio.
	SampleRatio float64
	// ServiceName is the resource service.name; empty means "herald".
	ServiceName string
}

// Enabled reports whether tracing is on.
func (c Config) Enabled() bool { return strings.TrimSpace(c.Endpoint) != "" }

// ConfigFromEnv resolves tracing config from the environment.
//
// Endpoint precedence: HERALD_OTLP_ENDPOINT, then
// OTEL_EXPORTER_OTLP_TRACES_ENDPOINT, then OTEL_EXPORTER_OTLP_ENDPOINT.
// All empty means tracing is disabled. HERALD_OTLP_SAMPLE_RATIO (a float in
// [0, 1]) overrides the default ratio; OTEL_SERVICE_NAME overrides the
// default service name.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	endpoint := firstEnv(getenv, "HERALD_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_EXPORTER_OTLP_ENDPOINT")
	c := Config{
		Endpoint:    endpoint,
		SampleRatio: DefaultSampleRatio,
		ServiceName: strings.TrimSpace(getenv("OTEL_SERVICE_NAME")),
	}
	if err := validateEndpoint(endpoint); err != nil {
		return Config{}, err
	}
	if raw := strings.TrimSpace(getenv("HERALD_OTLP_SAMPLE_RATIO")); raw != "" {
		ratio, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 || ratio > 1 {
			return Config{}, fmt.Errorf("HERALD_OTLP_SAMPLE_RATIO %q must be a number between 0 and 1", raw)
		}
		c.SampleRatio = ratio
	}
	return c, nil
}

func firstEnv(getenv func(string) string, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v
		}
	}
	return ""
}

func validateEndpoint(endpoint string) error {
	if endpoint == "" {
		return nil
	}
	if strings.ContainsAny(endpoint, " \t\r\n") {
		return fmt.Errorf("OTLP endpoint %q contains whitespace", endpoint)
	}
	if strings.Contains(endpoint, "://") {
		u, err := url.Parse(endpoint)
		if err != nil {
			return fmt.Errorf("OTLP endpoint %q: %w", endpoint, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("OTLP endpoint %q must use http or https, or be a bare host[:port]", endpoint)
		}
		if u.Host == "" {
			return fmt.Errorf("OTLP endpoint %q has no host", endpoint)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("OTLP endpoint %q must not contain a query or fragment", endpoint)
		}
		if port := u.Port(); port != "" {
			if err := validatePort(port); err != nil {
				return fmt.Errorf("OTLP endpoint %q: %w", endpoint, err)
			}
		}
		return nil
	}
	// Bare host[:port]: the exporter appends /v1/traces and speaks plain
	// HTTP, so a path or query here would be silently mangled.
	if strings.ContainsAny(endpoint, "/?#") {
		return fmt.Errorf("OTLP endpoint %q: a schemeless endpoint is host[:port] with no path; use an http(s) URL for a custom path", endpoint)
	}
	host := endpoint
	if strings.HasPrefix(endpoint, "[") {
		h, port, err := net.SplitHostPort(endpoint)
		if err != nil {
			return fmt.Errorf("OTLP endpoint %q: %w", endpoint, err)
		}
		host = h
		if err := validatePort(port); err != nil {
			return fmt.Errorf("OTLP endpoint %q: %w", endpoint, err)
		}
	} else if strings.Count(endpoint, ":") == 1 {
		h, port, _ := strings.Cut(endpoint, ":")
		host = h
		if err := validatePort(port); err != nil {
			return fmt.Errorf("OTLP endpoint %q: %w", endpoint, err)
		}
	} else if strings.Count(endpoint, ":") > 1 {
		return fmt.Errorf("OTLP endpoint %q: a bare IPv6 address needs brackets and a port, like [::1]:4318", endpoint)
	}
	if !validHost(host) {
		return fmt.Errorf("OTLP endpoint %q: %q is not a hostname or IP", endpoint, host)
	}
	return nil
}

func validatePort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("port %q is not between 1 and 65535", port)
	}
	return nil
}

func validHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func (c Config) validate() error {
	if err := validateEndpoint(c.Endpoint); err != nil {
		return err
	}
	if math.IsNaN(c.SampleRatio) || math.IsInf(c.SampleRatio, 0) || c.SampleRatio < 0 || c.SampleRatio > 1 {
		return fmt.Errorf("OTLP sample ratio %v must be between 0 and 1", c.SampleRatio)
	}
	return nil
}

func (c Config) serviceName() string {
	if name := strings.TrimSpace(c.ServiceName); name != "" {
		return name
	}
	return defaultServiceName
}

// NewProvider builds the production tracer provider: a batch OTLP/HTTP
// exporter with a parent-based sampler over SampleRatio. When tracing is
// disabled it returns (nil, a no-op shutdown, nil) so callers can pass the
// nil provider on and skip instrumentation entirely. The returned shutdown
// flushes pending spans; call it with a fresh context (the signal context
// is already cancelled by then) during process shutdown.
func NewProvider(ctx context.Context, cfg Config) (trace.TracerProvider, func(context.Context) error, error) {
	noopShutdown := func(context.Context) error { return nil }
	if !cfg.Enabled() {
		return nil, noopShutdown, nil
	}
	if err := cfg.validate(); err != nil {
		return nil, noopShutdown, err
	}
	opts := []otlptracehttp.Option{otlptracehttp.WithTimeout(10 * time.Second)}
	if strings.Contains(cfg.Endpoint, "://") {
		opts = append(opts, otlptracehttp.WithEndpointURL(tracesURL(cfg.Endpoint)))
	} else {
		// Bare host[:port]: plain HTTP to a (usually local or private)
		// collector; the exporter appends /v1/traces.
		opts = append(opts, otlptracehttp.WithEndpoint(cfg.Endpoint), otlptracehttp.WithInsecure())
	}
	exporter, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, noopShutdown, fmt.Errorf("OTLP exporter: %w", err)
	}
	tp := NewTracerProvider(exporter, cfg, true)
	return tp, tp.Shutdown, nil
}

// tracesURL normalizes a scheme-ful endpoint to the full traces URL: a
// base URL with no path (the OTEL_EXPORTER_OTLP_ENDPOINT shape) gets
// /v1/traces appended; a URL that already carries a path is used as-is.
func tracesURL(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/traces"
	}
	return u.String()
}

// NewTracerProvider builds a tracer provider around an exporter with the
// config's sampler and service-name resource. batch selects the batching
// processor (production); without it spans export synchronously, which is
// what tests with an in-memory exporter want.
func NewTracerProvider(exporter sdktrace.SpanExporter, cfg Config, batch bool) *sdktrace.TracerProvider {
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.SampleRatio))),
		sdktrace.WithResource(resource.NewWithAttributes(semconv.SchemaURL, semconv.ServiceNameKey.String(cfg.serviceName()))),
	}
	if batch {
		opts = append(opts, sdktrace.WithBatcher(exporter))
	} else {
		opts = append(opts, sdktrace.WithSyncer(exporter))
	}
	return sdktrace.NewTracerProvider(opts...)
}
