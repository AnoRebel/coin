package consensus

import (
	"sync"
	"testing"

	cmtcfg "github.com/cometbft/cometbft/config"
)

// Pebble panics when a closed database is read, which would end the test binary.
func TestDBProviderReadsWhileClosing(t *testing.T) {
	cfg := cmtcfg.DefaultConfig()
	cfg.SetRoot(t.TempDir())
	db, err := DBProvider(&cmtcfg.DBContext{ID: "blockstore", Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSync([]byte("k"), []byte("v")); err != nil {
		t.Fatal(err)
	}
	var readers sync.WaitGroup
	read := make(chan struct{}, 8)
	for range cap(read) {
		readers.Go(func() {
			var once sync.Once
			for { // until the closed database ends this goroutine
				if v, err := db.Get([]byte("k")); err != nil || string(v) != "v" {
					t.Errorf("get = %q, %v", v, err)
				}
				if ok, err := db.Has([]byte("k")); err != nil || !ok {
					t.Errorf("has = %v, %v", ok, err)
				}
				once.Do(func() { read <- struct{}{} })
			}
		})
	}
	for range cap(read) {
		<-read
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	readers.Wait()
	for name, late := range map[string]func(){
		"iterator":         func() { _, _ = db.Iterator(nil, nil) },
		"reverse iterator": func() { _, _ = db.ReverseIterator(nil, nil) },
	} {
		readers.Go(func() {
			late()
			t.Errorf("%s: opened on a closed database", name)
		})
	}
	readers.Wait()
	if err := db.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}
