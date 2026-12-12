package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func env(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func TestConfigFromEnvOtel(t *testing.T) {
	// Disabled by default: no endpoint anywhere.
	c, err := ConfigFromEnv(env(nil))
	if err != nil || c.Enabled() || c.SampleRatio != DefaultSampleRatio || c.ServiceName != "" {
		t.Fatalf("defaults: %+v, %v", c, err)
	}
	// HERALD_OTLP_ENDPOINT wins over both standard variables.
	c, err = ConfigFromEnv(env(map[string]string{
		"HERALD_OTLP_ENDPOINT":               "collector:4318",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://traces.example.com:4318/v1/traces",
		"OTEL_EXPORTER_OTLP_ENDPOINT":        "http://generic.example.com:4318",
	}))
	if err != nil || c.Endpoint != "collector:4318" || !c.Enabled() {
		t.Fatalf("HERALD precedence: %+v, %v", c, err)
	}
	// The traces-specific standard variable beats the generic one.
	c, err = ConfigFromEnv(env(map[string]string{
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://traces.example.com:4318/v1/traces",
		"OTEL_EXPORTER_OTLP_ENDPOINT":        "http://generic.example.com:4318",
	}))
	if err != nil || c.Endpoint != "http://traces.example.com:4318/v1/traces" {
		t.Fatalf("traces precedence: %+v, %v", c, err)
	}
	c, err = ConfigFromEnv(env(map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://generic.example.com:4318"}))
	if err != nil || c.Endpoint != "http://generic.example.com:4318" {
		t.Fatalf("generic fallback: %+v, %v", c, err)
	}
	// Whitespace-only values count as unset.
	c, err = ConfigFromEnv(env(map[string]string{"HERALD_OTLP_ENDPOINT": "  ", "OTEL_EXPORTER_OTLP_ENDPOINT": "collector:4318"}))
	if err != nil || c.Endpoint != "collector:4318" {
		t.Fatalf("whitespace endpoint: %+v, %v", c, err)
	}
	// Ratios: bounds are accepted, everything else is rejected.
	for raw, want := range map[string]float64{"0": 0, "0.25": 0.25, "1": 1, " 0.5 ": 0.5} {
		c, err = ConfigFromEnv(env(map[string]string{"HERALD_OTLP_SAMPLE_RATIO": raw}))
		if err != nil || c.SampleRatio != want {
			t.Fatalf("ratio %q: %+v, %v", raw, c, err)
		}
	}
	for _, raw := range []string{"-0.1", "1.1", "abc", "NaN", "+Inf"} {
		if _, err := ConfigFromEnv(env(map[string]string{"HERALD_OTLP_SAMPLE_RATIO": raw})); err == nil {
			t.Fatalf("bad ratio %q accepted", raw)
		}
	}
	// Service name passes through; empty stays empty (defaults later).
	c, err = ConfigFromEnv(env(map[string]string{"OTEL_SERVICE_NAME": "herald-eu"}))
	if err != nil || c.ServiceName != "herald-eu" {
		t.Fatalf("service name: %+v, %v", c, err)
	}
}

func TestOtelEndpointValidation(t *testing.T) {
	valid := []string{
		"localhost:4318", "collector.internal", "127.0.0.1:4318", "[::1]:4318",
		"http://localhost:4318", "http://localhost:4318/v1/traces",
		"https://otel.example.com:4318", "https://otel.example.com",
	}
	for _, ep := range valid {
		if _, err := ConfigFromEnv(env(map[string]string{"HERALD_OTLP_ENDPOINT": ep})); err != nil {
			t.Fatalf("valid endpoint %q rejected: %v", ep, err)
		}
	}
	invalid := []string{
		"ftp://localhost:4318", "http://", "://localhost:4318",
		"localhost:99999", "localhost:abc", "localhost:", "local host:4318",
		"localhost:4318/v1/traces", "http://localhost:4318/v1/traces?x=1",
		"::1:4318", "-bad-host:4318", "bad_host!:4318",
	}
	for _, ep := range invalid {
		if _, err := ConfigFromEnv(env(map[string]string{"HERALD_OTLP_ENDPOINT": ep})); err == nil {
			t.Fatalf("invalid endpoint %q accepted", ep)
		}
	}
	// A bad endpoint in a fallback variable is still an error when a
	// higher-precedence valid one is absent.
	if _, err := ConfigFromEnv(env(map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "ftp://x"})); err == nil {
		t.Fatal("invalid fallback endpoint accepted")
	}
}

func TestTracesURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://localhost:4318":            "http://localhost:4318/v1/traces",
		"http://localhost:4318/":           "http://localhost:4318/v1/traces",
		"http://localhost:4318/v1/traces":  "http://localhost:4318/v1/traces",
		"https://otel.example.com/custom":  "https://otel.example.com/custom",
		"https://otel.example.com:4318/x/": "https://otel.example.com:4318/x/",
	} {
		if got := tracesURL(in); got != want {
			t.Fatalf("tracesURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewProviderDisabledAndInMemory(t *testing.T) {
	// Disabled: nil provider (true nil interface) and a no-op shutdown.
	tp, shutdown, err := NewProvider(context.Background(), Config{})
	if err != nil || tp != nil {
		t.Fatalf("disabled provider: %v %v", tp, err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("disabled shutdown: %v", err)
	}
	// A directly constructed config with a bad ratio is rejected.
	if _, _, err := NewProvider(context.Background(), Config{Endpoint: "localhost:4318", SampleRatio: 2}); err == nil {
		t.Fatal("bad ratio accepted by NewProvider")
	}
	// In-memory exporter: a span through NewTracerProvider is recorded
	// with the configured service name.
	rec := tracetest.NewInMemoryExporter()
	tp2 := NewTracerProvider(rec, Config{Endpoint: "in-memory", SampleRatio: 1, ServiceName: "herald-test"}, false)
	_, span := tp2.Tracer("test").Start(context.Background(), "probe")
	span.SetAttributes(attribute.String("k", "v"))
	span.End()
	ended := rec.GetSpans()
	if len(ended) != 1 || ended[0].Name != "probe" {
		t.Fatalf("ended spans: %+v", ended)
	}
	var svcName string
	for _, kv := range ended[0].Resource.Attributes() {
		if string(kv.Key) == "service.name" {
			svcName = kv.Value.AsString()
		}
	}
	if svcName != "herald-test" {
		t.Fatalf("service.name = %q, want herald-test (resource %+v)", svcName, ended[0].Resource)
	}
}
