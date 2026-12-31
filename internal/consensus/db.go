package consensus

import (
	"runtime"
	"sync"

	dbm "github.com/cometbft/cometbft-db"
	cmtcfg "github.com/cometbft/cometbft/config"
)

// DBProvider opens CometBFT's databases so that a stopping node cannot crash.
// CometBFT v1.0.1 closes its stores without waiting for the goroutines it runs
// for each peer. One that is still reading makes Pebble panic, which ends the
// process before the stores after it are closed. Drop this once
// CometBFT waits for all of its peer routines before it closes its stores.
func DBProvider(ctx *cmtcfg.DBContext) (dbm.DB, error) {
	db, err := cmtcfg.DefaultDBProvider(ctx)
	if err != nil {
		return nil, err
	}
	return &closableDB{DB: db}, nil
}

// closableDB lets running calls finish before it closes, and ends any goroutine
// that calls it afterwards. An error would not do: the block store panics on one.
// A write that comes too late is lost, as it would be in a crash; the blocks are
// safe, because CometBFT waits for consensus and block sync before it closes.
// Iterators are only guarded while they open: one still in use would crash, but
// only CometBFT's pruner could hold one, and no app here lets it prune.
type closableDB struct {
	dbm.DB
	mu     sync.RWMutex
	closed bool
}

// use must be followed by a deferred mu.RUnlock.
func (d *closableDB) use() {
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		runtime.Goexit()
	}
}

func (d *closableDB) Get(key []byte) ([]byte, error) {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.Get(key)
}

func (d *closableDB) Has(key []byte) (bool, error) {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.Has(key)
}

func (d *closableDB) Iterator(start, end []byte) (dbm.Iterator, error) {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.Iterator(start, end)
}

func (d *closableDB) ReverseIterator(start, end []byte) (dbm.Iterator, error) {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.ReverseIterator(start, end)
}

func (d *closableDB) Set(key, value []byte) error {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.Set(key, value)
}

func (d *closableDB) SetSync(key, value []byte) error {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.SetSync(key, value)
}

func (d *closableDB) Delete(key []byte) error {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.Delete(key)
}

func (d *closableDB) DeleteSync(key []byte) error {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.DeleteSync(key)
}

func (d *closableDB) Compact(start, end []byte) error {
	d.use()
	defer d.mu.RUnlock()
	return d.DB.Compact(start, end)
}

func (d *closableDB) NewBatch() dbm.Batch {
	d.use()
	defer d.mu.RUnlock()
	return &closableBatch{Batch: d.DB.NewBatch(), db: d}
}

type closableBatch struct {
	dbm.Batch
	db *closableDB
}

func (b *closableBatch) Write() error {
	b.db.use()
	defer b.db.mu.RUnlock()
	return b.Batch.Write()
}

func (b *closableBatch) WriteSync() error {
	b.db.use()
	defer b.db.mu.RUnlock()
	return b.Batch.WriteSync()
}

func (d *closableDB) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return d.DB.Close()
}
