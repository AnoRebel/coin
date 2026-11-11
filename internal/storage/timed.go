package storage

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/telemetry"
)

// Observer receives the duration of each store operation.
type Observer interface {
	ObserveStorage(op string, d time.Duration)
}

// Timed wraps a Store and reports operation latency. A nil Observer disables
// metrics, so the wrapper is safe in tests and embedders.
type Timed struct {
	Store
	Observer Observer
	// Tracer records one span per store operation. Never nil after NewTimed.
	Tracer oteltrace.Tracer
}

// NewTimed wraps store. Set Observer after construction when the metrics
// registry is not ready yet.
func NewTimed(store Store) *Timed {
	return &Timed{Store: store, Tracer: telemetry.Default().Tracer("arne/storage")}
}

func (t *Timed) start(op string) oteltrace.Span {
	_, span := t.Tracer.Start(context.Background(), "storage."+op,
		oteltrace.WithSpanKind(oteltrace.SpanKindInternal),
		oteltrace.WithAttributes(attribute.String("db.operation.name", op)))
	return span
}

func (t *Timed) observe(op string, start time.Time, span oteltrace.Span, err error) {
	d := time.Since(start)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
	if t.Observer != nil {
		t.Observer.ObserveStorage(op, d)
	}
}

func (t *Timed) SaveBlock(b ledger.Block) error {
	start := time.Now()
	span := t.start("save_block")
	err := t.Store.SaveBlock(b)
	t.observe("save_block", start, span, err)
	return err
}

func (t *Timed) Block(height uint64) (ledger.Block, bool, error) {
	start := time.Now()
	span := t.start("block")
	b, ok, err := t.Store.Block(height)
	t.observe("block", start, span, err)
	return b, ok, err
}

func (t *Timed) LastBlock() (ledger.Block, bool, error) {
	start := time.Now()
	span := t.start("last_block")
	b, ok, err := t.Store.LastBlock()
	t.observe("last_block", start, span, err)
	return b, ok, err
}

func (t *Timed) SaveState(height uint64, snapshot map[string][]byte) error {
	start := time.Now()
	span := t.start("save_state")
	err := t.Store.SaveState(height, snapshot)
	t.observe("save_state", start, span, err)
	return err
}

func (t *Timed) SaveCommit(b ledger.Block, snapshot map[string][]byte) error {
	start := time.Now()
	span := t.start("save_commit")
	err := t.Store.SaveCommit(b, snapshot)
	t.observe("save_commit", start, span, err)
	return err
}

func (t *Timed) Prune(before uint64) error {
	start := time.Now()
	span := t.start("prune")
	err := t.Store.Prune(before)
	t.observe("prune", start, span, err)
	return err
}

func (t *Timed) Migrate(target uint32) error {
	start := time.Now()
	span := t.start("migrate")
	err := t.Store.Migrate(target)
	t.observe("migrate", start, span, err)
	return err
}

func (t *Timed) SchemaVersion() (uint32, error) {
	start := time.Now()
	span := t.start("schema_version")
	v, err := t.Store.SchemaVersion()
	t.observe("schema_version", start, span, err)
	return v, err
}

func (t *Timed) LoadState() (map[string][]byte, uint64, bool, error) {
	start := time.Now()
	span := t.start("load_state")
	s, h, ok, err := t.Store.LoadState()
	t.observe("load_state", start, span, err)
	return s, h, ok, err
}

func (t *Timed) Close() error {
	start := time.Now()
	span := t.start("close")
	err := t.Store.Close()
	t.observe("close", start, span, err)
	return err
}
