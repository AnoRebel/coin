package consensus

import (
	"sync"
	"testing"

	cmtcfg "github.com/cometbft/cometbft/config"
)

// Pebble panics when a closed database is used, which would end the test binary.
func TestDBProviderUseWhileClosing(t *testing.T) {
	cfg := cmtcfg.DefaultConfig()
	cfg.SetRoot(t.TempDir())
	db, err := DBProvider(&cmtcfg.DBContext{ID: "blockstore", Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSync([]byte("k"), []byte("v")); err != nil {
		t.Fatal(err)
	}
	var users sync.WaitGroup
	read := make(chan struct{}, 8)
	for range cap(read) {
		users.Go(func() {
			var once sync.Once
			for { // until the closed database ends this goroutine
				if v, err := db.Get([]byte("k")); err != nil || string(v) != "v" {
					t.Errorf("get = %q, %v", v, err)
				}
				if ok, err := db.Has([]byte("k")); err != nil || !ok {
					t.Errorf("has = %v, %v", ok, err)
				}
				if err := db.Set([]byte("w"), []byte("v")); err != nil {
					t.Errorf("set: %v", err)
				}
				once.Do(func() { read <- struct{}{} })
			}
		})
	}
	for range cap(read) {
		<-read
	}
	k, v := []byte("k"), []byte("v")
	early := db.NewBatch()
	if err := early.Set(k, v); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	users.Wait()
	for name, late := range map[string]func(){
		"iterator":         func() { _, _ = db.Iterator(nil, nil) },
		"reverse iterator": func() { _, _ = db.ReverseIterator(nil, nil) },
		"set sync":         func() { _ = db.SetSync(k, v) },
		"delete":           func() { _ = db.Delete(k) },
		"delete sync":      func() { _ = db.DeleteSync(k) },
		"compact":          func() { _ = db.Compact(nil, nil) },
		"new batch":        func() { _ = db.NewBatch() },
		"write":            func() { _ = early.Write() },
		"write sync":       func() { _ = early.WriteSync() },
	} {
		users.Go(func() {
			late()
			t.Errorf("%s: returned on a closed database", name)
		})
	}
	users.Wait()
	if err := db.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}
