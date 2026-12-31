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
// (*consensus.Reactor).OnStop waits for its gossip and query routines.
func DBProvider(ctx *cmtcfg.DBContext) (dbm.DB, error) {
	db, err := cmtcfg.DefaultDBProvider(ctx)
	if err != nil {
		return nil, err
	}
	return &closableDB{DB: db}, nil
}

// closableDB lets running reads finish before it closes, and ends any goroutine
// that reads afterwards. An error would not do: the block store panics on one.
// Writes need no guard, because CometBFT waits for the routines that write.
type closableDB struct {
	dbm.DB
	mu     sync.RWMutex
	closed bool
}

// reading must be followed by a deferred mu.RUnlock, which Goexit also runs.
func (d *closableDB) reading() {
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		runtime.Goexit()
	}
}

func (d *closableDB) Get(key []byte) ([]byte, error) {
	d.reading()
	defer d.mu.RUnlock()
	return d.DB.Get(key)
}

func (d *closableDB) Has(key []byte) (bool, error) {
	d.reading()
	defer d.mu.RUnlock()
	return d.DB.Has(key)
}

func (d *closableDB) Iterator(start, end []byte) (dbm.Iterator, error) {
	d.reading()
	defer d.mu.RUnlock()
	return d.DB.Iterator(start, end)
}

func (d *closableDB) ReverseIterator(start, end []byte) (dbm.Iterator, error) {
	d.reading()
	defer d.mu.RUnlock()
	return d.DB.ReverseIterator(start, end)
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
