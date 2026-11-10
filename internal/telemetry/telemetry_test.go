package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/propagation"
)

const parentTrace = "4bf92f3577b34da6a3ce929d0e0e4736"

func start(t *testing.T) *Provider {
	t.Helper()
	p, err := Setup(context.Background(), Config{ServiceName: "test", Version: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
	return p
}

func TestSpanContinuesInboundTrace(t *testing.T) {
	p := start(t)
	carrier := propagation.HeaderCarrier{"Traceparent": []string{"00-" + parentTrace + "-00f067aa0ba902b7-01"}}
	ctx := p.Propagator().Extract(context.Background(), carrier)
	_, span := p.Tracer("test").Start(ctx, "GET /v1/status")
	defer span.End()

	sc := span.SpanContext()
	if !sc.IsValid() || !sc.IsSampled() {
		t.Fatalf("span = %+v", sc)
	}
	if got := sc.TraceID().String(); got != parentTrace {
		t.Fatalf("trace id = %s", got)
	}
	if got := sc.SpanID().String(); got == "00f067aa0ba902b7" {
		t.Fatal("span id was not renewed")
	}
}

func TestMalformedTraceparentStartsNewTrace(t *testing.T) {
	p := start(t)
	carrier := propagation.HeaderCarrier{"Traceparent": []string{"not-a-trace\r\nX-Evil: 1"}}
	ctx := p.Propagator().Extract(context.Background(), carrier)
	_, span := p.Tracer("test").Start(ctx, "GET /v1/status")
	defer span.End()

	sc := span.SpanContext()
	if !sc.IsValid() || sc.TraceID().String() == parentTrace {
		t.Fatalf("span = %+v", sc)
	}
}

func TestUnsampledParentIsHonoured(t *testing.T) {
	p := start(t)
	carrier := propagation.HeaderCarrier{"Traceparent": []string{"00-" + parentTrace + "-00f067aa0ba902b7-00"}}
	ctx := p.Propagator().Extract(context.Background(), carrier)
	_, span := p.Tracer("test").Start(ctx, "GET /v1/status")
	defer span.End()

	if span.SpanContext().IsSampled() {
		t.Fatal("an unsampled parent was sampled")
	}
}

func TestSetupRejectsMalformedEndpoint(t *testing.T) {
	if _, err := Setup(context.Background(), Config{ServiceName: "test", Endpoint: "://collector"}); err == nil {
		t.Fatal("malformed OTLP endpoint accepted")
	}
}

func TestDefaultIsStable(t *testing.T) {
	if Default() != Default() {
		t.Fatal("Default returned different providers")
	}
}
