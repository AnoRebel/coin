package storage

import (
	"time"

	"github.com/anorebel/coin/internal/ledger"
)

// Observer receives the duration of each store operation.
type Observer interface {
	ObserveStorage(op string, d time.Duration)
}

// Timed wraps a Store and reports operation latency. A nil Observer disables
// reporting, so the wrapper is safe in tests and embedders.
type Timed struct {
	Store
	Observer Observer
}

// NewTimed wraps store. Set Observer after construction when the metrics
// registry is not ready yet.
func NewTimed(store Store) *Timed { return &Timed{Store: store} }

func (t *Timed) observe(op string, start time.Time) {
	if t.Observer != nil {
		t.Observer.ObserveStorage(op, time.Since(start))
	}
}

func (t *Timed) SaveBlock(b ledger.Block) error {
	start := time.Now()
	err := t.Store.SaveBlock(b)
	t.observe("save_block", start)
	return err
}

func (t *Timed) Block(height uint64) (ledger.Block, bool, error) {
	start := time.Now()
	b, ok, err := t.Store.Block(height)
	t.observe("block", start)
	return b, ok, err
}

func (t *Timed) LastBlock() (ledger.Block, bool, error) {
	start := time.Now()
	b, ok, err := t.Store.LastBlock()
	t.observe("last_block", start)
	return b, ok, err
}

func (t *Timed) SaveState(height uint64, snapshot map[string][]byte) error {
	start := time.Now()
	err := t.Store.SaveState(height, snapshot)
	t.observe("save_state", start)
	return err
}

func (t *Timed) SaveCommit(b ledger.Block, snapshot map[string][]byte) error {
	start := time.Now()
	err := t.Store.SaveCommit(b, snapshot)
	t.observe("save_commit", start)
	return err
}

func (t *Timed) Prune(before uint64) error {
	start := time.Now()
	err := t.Store.Prune(before)
	t.observe("prune", start)
	return err
}

func (t *Timed) Migrate(target uint32) error {
	start := time.Now()
	err := t.Store.Migrate(target)
	t.observe("migrate", start)
	return err
}

func (t *Timed) SchemaVersion() (uint32, error) {
	start := time.Now()
	v, err := t.Store.SchemaVersion()
	t.observe("schema_version", start)
	return v, err
}

func (t *Timed) LoadState() (map[string][]byte, uint64, bool, error) {
	start := time.Now()
	s, h, ok, err := t.Store.LoadState()
	t.observe("load_state", start)
	return s, h, ok, err
}

func (t *Timed) Close() error {
	start := time.Now()
	err := t.Store.Close()
	t.observe("close", start)
	return err
}
