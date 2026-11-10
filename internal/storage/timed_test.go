package storage

import (
	"testing"
	"time"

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
