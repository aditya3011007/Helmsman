package telemetry_test

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/helmsman/helmsman/internal/telemetry"
)

// Init with no OTLP endpoint configured must be a no-op that still wires the
// W3C propagator (so Inject/Extract are well-defined) and returns a usable
// shutdown func — the path tests and the `engine run` CLI rely on.
func TestInit_NoEndpoint_NoopButPropagatorWired(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := telemetry.Init(context.Background(), "helmsman-test", "0.0.0")
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if shutdown == nil {
		t.Fatal("Init returned a nil shutdown func")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

// The headline contract: a span's W3C traceparent serialized out of one context
// and back into another preserves the trace + span IDs and marks the recovered
// span context remote. This is exactly the engine→worker hop across the Redis
// job message.
func TestTraceParent_RoundTripPreservesIDs(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	if _, err := telemetry.Init(context.Background(), "helmsman-test", "0.0.0"); err != nil {
		t.Fatalf("Init: %v", err)
	}

	tid, err := trace.TraceIDFromHex("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	sid, err := trace.SpanIDFromHex("0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	src := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    tid,
		SpanID:     sid,
		TraceFlags: trace.FlagsSampled,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), src)

	tp := telemetry.TraceParentFromContext(ctx)
	if tp == "" {
		t.Fatal("expected a non-empty traceparent for an active sampled span")
	}

	got := trace.SpanContextFromContext(telemetry.ContextWithTraceParent(context.Background(), tp))
	if got.TraceID() != tid {
		t.Errorf("trace id: got %s want %s", got.TraceID(), tid)
	}
	if got.SpanID() != sid {
		t.Errorf("span id: got %s want %s", got.SpanID(), sid)
	}
	if !got.IsRemote() {
		t.Error("recovered span context should be marked remote (extracted from a carrier)")
	}
}

// No active span → empty traceparent → callers omit the job field.
func TestTraceParentFromContext_EmptyWithoutSpan(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	if _, err := telemetry.Init(context.Background(), "helmsman-test", "0.0.0"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if tp := telemetry.TraceParentFromContext(context.Background()); tp != "" {
		t.Errorf("expected empty traceparent without an active span, got %q", tp)
	}
}

// An empty traceparent extracts to a context with no valid remote span — the
// worker simply starts a root span in that case.
func TestContextWithTraceParent_EmptyIsNoop(t *testing.T) {
	got := trace.SpanContextFromContext(telemetry.ContextWithTraceParent(context.Background(), ""))
	if got.IsValid() {
		t.Error("empty traceparent should not yield a valid span context")
	}
}
