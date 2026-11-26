package settle

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/anorebel/coin/sdk/go/arne"
)

// spanNode checks the node calls run inside the settlement span.
type spanNode struct {
	fakeNode
	parents []oteltrace.SpanContext
}

func (s *spanNode) SubmitTx(ctx context.Context, tx arne.Tx) (string, error) {
	s.parents = append(s.parents, oteltrace.SpanContextFromContext(ctx))
	return s.fakeNode.SubmitTx(ctx, tx)
}

func TestSettleRecordsASpanWithoutCustomerData(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	node := &spanNode{fakeNode: fakeNode{nonce: 1}}
	p, _ := pipeline(t, node)
	p.Tracer = provider.Tracer("test")
	result, err := p.Settle(context.Background(), pacs008(t))
	if err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "connector.settle" {
		t.Fatalf("spans = %v", spans)
	}
	if len(node.parents) != 1 || node.parents[0].SpanID() != spans[0].SpanContext().SpanID() {
		t.Fatal("the submission did not run inside the settlement span")
	}
	for _, attr := range spans[0].Attributes() {
		v := attr.Value.Emit()
		if strings.Contains(v, "DE89370400440532013001") || strings.Contains(v, result.To) || v == "150050" {
			t.Fatalf("span leaks customer data: %s=%s", attr.Key, v)
		}
	}

	// A failure marks the span as an error.
	node.err = context.DeadlineExceeded
	if _, err := p.Settle(context.Background(), pacs008(t)); err == nil {
		t.Fatal("expected failure")
	}
	failed := recorder.Ended()[1]
	if failed.Status().Code != codes.Error {
		t.Fatalf("status = %v", failed.Status())
	}
}
