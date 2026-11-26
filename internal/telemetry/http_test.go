package telemetry

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
)

func TestTransportPropagatesAndRecords(t *testing.T) {
	var got oteltrace.SpanContext
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		got = oteltrace.SpanContextFromContext(ctx)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer server.Close()
	recorder := tracetest.NewSpanRecorder()
	transport := &Transport{
		Base:   http.DefaultTransport,
		Tracer: sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test"),
	}
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/v1/status?api_key=secret", nil)
	res, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if req.Header.Get("traceparent") != "" {
		t.Fatal("the caller's request was modified")
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "GET /v1/status" {
		t.Fatalf("spans = %v", spans)
	}
	if !got.IsValid() || got.SpanID() != spans[0].SpanContext().SpanID() {
		t.Fatal("the server did not receive the client span as parent")
	}
	for _, attr := range spans[0].Attributes() {
		if attr.Value.Emit() == "secret" || attr.Key == "url.query" || attr.Key == "url.full" {
			t.Fatalf("span records the query: %s", attr.Key)
		}
	}
}
