package storage

import (
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/anorebel/coin/internal/ledger"
)

type opLog struct{ ops []string }

func (o *opLog) ObserveStorage(op string, d time.Duration) { o.ops = append(o.ops, op) }

func TestTimedReportsStoreOperations(t *testing.T) {
	inner := NewMemory()
	timed := NewTimed(inner)
	log := &opLog{}
	timed.Observer = log

	if err := timed.SaveState(1, map[string][]byte{"k": []byte("v")}); err != nil {
		t.Fatal(err)
	}
	if err := timed.SaveBlock(ledger.Block{Height: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := timed.LoadState(); err != nil || !ok {
		t.Fatalf("LoadState ok=%v err=%v", ok, err)
	}

	want := []string{"save_state", "save_block", "load_state"}
	if len(log.ops) != len(want) {
		t.Fatalf("ops = %v", log.ops)
	}
	for i := range want {
		if log.ops[i] != want[i] {
			t.Fatalf("ops = %v", log.ops)
		}
	}
}

func TestTimedWithoutObserver(t *testing.T) {
	timed := NewTimed(NewMemory())
	if err := timed.SaveBlock(ledger.Block{Height: 1}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := timed.LastBlock(); err != nil || !ok {
		t.Fatalf("LastBlock ok=%v err=%v", ok, err)
	}
}

// TestTimedEmitsSpans checks that store operations are traced with a stable
// name and the operation as an attribute.
func TestTimedEmitsSpans(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	timed := NewTimed(NewMemory())
	timed.Tracer = provider.Tracer("test")

	if err := timed.SaveBlock(ledger.Block{Height: 1}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := timed.Block(1); err != nil || !ok {
		t.Fatalf("Block ok=%v err=%v", ok, err)
	}

	spans := recorder.Ended()
	want := []string{"storage.save_block", "storage.block"}
	if len(spans) != len(want) {
		t.Fatalf("recorded %d spans, want %d", len(spans), len(want))
	}
	for i, span := range spans {
		if span.Name() != want[i] {
			t.Fatalf("span %d = %q, want %q", i, span.Name(), want[i])
		}
	}
	attrs := map[string]string{}
	for _, attr := range spans[1].Attributes() {
		attrs[string(attr.Key)] = attr.Value.Emit()
	}
	if attrs["db.operation.name"] != "block" {
		t.Fatalf("db.operation.name = %q", attrs["db.operation.name"])
	}
}
