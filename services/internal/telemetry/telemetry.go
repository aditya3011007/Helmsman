// Package telemetry is the engine + worker's thin OpenTelemetry tracing layer
// (Sprint 11 / S11-05, ADR-031).
//
// It owns three things and nothing else:
//
//  1. Init — stand up the global tracer provider (OTLP/gRPC → OTel Collector)
//     and the W3C trace-context propagator. A no-op when tracing is disabled
//     or no collector endpoint is configured, so unit tests and the
//     `engine run` CLI need no collector.
//  2. Tracer — the shared named tracer for manual spans (dispatch / execute).
//  3. TraceParentFromContext / ContextWithTraceParent — the cross-boundary
//     bridge. The engine/worker inject the active span's W3C `traceparent`
//     onto the job message (jobs.Job.TraceParent); the worker extracts it so
//     its node-execute span joins the dispatcher's trace across the Redis hop.
//
// Keeping this in one small package lets every Go binary share identical
// wiring without the exec/runner/queue cores taking an OTel dependency they
// don't need.
package telemetry

import (
	"context"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

// tracerName is the instrumentation scope shared by every manual span.
const tracerName = "github.com/helmsman/helmsman"

// Init configures the global tracer provider + propagator and returns a
// shutdown func (always non-nil, safe to defer). Tracing is enabled only when
// OTEL_TRACES_ENABLED is not falsy AND OTEL_EXPORTER_OTLP_ENDPOINT is set;
// otherwise Init wires just the W3C propagator (so Inject/Extract round-trip
// cleanly) and returns a no-op shutdown.
//
// serviceName is the fallback when OTEL_SERVICE_NAME is unset; version stamps
// service.version on every span's resource.
func Init(ctx context.Context, serviceName, version string) (func(context.Context) error, error) {
	noop := func(context.Context) error { return nil }

	// Always define the propagator so TraceParentFromContext is well-behaved
	// even when the exporter is off.
	otel.SetTextMapPropagator(propagation.TraceContext{})

	if !enabled() {
		return noop, nil
	}

	if v := strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME")); v != "" {
		serviceName = v
	}
	if version == "" {
		version = "0.1.0"
	}

	endpoint, insecure := endpointFromEnv()
	opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(endpoint)}
	if insecure {
		opts = append(opts, otlptracegrpc.WithInsecure())
	}
	exp, err := otlptracegrpc.New(ctx, opts...)
	if err != nil {
		return noop, err
	}

	res, err := resource.Merge(resource.Default(), resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName(serviceName),
		semconv.ServiceVersion(version),
	))
	if err != nil {
		res = resource.Default()
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
	)
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

// Tracer returns the shared named tracer for manual spans.
func Tracer() trace.Tracer { return otel.Tracer(tracerName) }

// TraceParentFromContext serializes ctx's active span into a W3C `traceparent`
// string for stashing on a job message. Returns "" when there's no active span
// (e.g. tracing disabled) — callers omit the field in that case.
func TraceParentFromContext(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	return carrier.Get("traceparent")
}

// ContextWithTraceParent returns a context whose remote span context is
// extracted from a W3C `traceparent` string (the inverse of
// TraceParentFromContext). An empty tp returns ctx unchanged.
func ContextWithTraceParent(ctx context.Context, tp string) context.Context {
	if tp == "" {
		return ctx
	}
	return otel.GetTextMapPropagator().Extract(ctx, propagation.MapCarrier{"traceparent": tp})
}

// enabled reports whether the OTLP exporter should be stood up.
func enabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_TRACES_ENABLED"))) {
	case "false", "0", "off", "no":
		return false
	}
	return strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) != ""
}

// endpointFromEnv parses OTEL_EXPORTER_OTLP_ENDPOINT into a gRPC host:port and
// a TLS-insecure flag. http:// (or bare host:port) → insecure; https:// → TLS.
func endpointFromEnv() (string, bool) {
	raw := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	insecure := true
	switch {
	case strings.HasPrefix(raw, "https://"):
		insecure = false
		raw = strings.TrimPrefix(raw, "https://")
	case strings.HasPrefix(raw, "http://"):
		raw = strings.TrimPrefix(raw, "http://")
	}
	raw = strings.TrimSuffix(raw, "/")
	if raw == "" {
		raw = "otel-collector:4317"
	}
	return raw, insecure
}
