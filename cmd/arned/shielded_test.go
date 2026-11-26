package main

import (
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/ledger"
)

func notesOf(amounts ...uint64) *shieldedFile {
	f := &shieldedFile{}
	for _, a := range amounts {
		f.Notes = append(f.Notes, shieldedNote{Asset: "arce:devnet", Amount: a})
	}
	return f
}

func TestPickNotesLargestFirst(t *testing.T) {
	f := notesOf(1, 50, 2, 30)
	f.Notes = append(f.Notes, shieldedNote{Asset: "usd:devnet", Amount: 1000})
	f.Notes[1].Spent = true
	idx, total, err := pickNotes(f, "arce:devnet", 31)
	if err != nil {
		t.Fatal(err)
	}
	// 30 then 2: the spent 50 and the other asset are ignored.
	if len(idx) != 2 || idx[0] != 3 || idx[1] != 2 || total != 32 {
		t.Fatalf("picked %v total %d", idx, total)
	}
	if _, _, err := pickNotes(f, "arce:devnet", 100); err == nil || !strings.Contains(err.Error(), "need 100") {
		t.Fatalf("short balance: %v", err)
	}
}

func TestPickNotesSuggestsConsolidation(t *testing.T) {
	amounts := make([]uint64, ledger.MaxShieldedItems+4)
	for i := range amounts {
		amounts[i] = 1
	}
	f := notesOf(amounts...)
	// The balance covers 10, but 8 inputs hold only 8.
	_, _, err := pickNotes(f, "arce:devnet", 10)
	if err == nil || !strings.Contains(err.Error(), "shielded consolidate") {
		t.Fatalf("err = %v", err)
	}
	if idx, _, err := pickNotes(f, "arce:devnet", 8); err != nil || len(idx) != ledger.MaxShieldedItems {
		t.Fatalf("exactly eight: %v %v", idx, err)
	}
}

func TestConsolidationRoundSmallestFirst(t *testing.T) {
	f := notesOf(9, 1, 8, 2, 7, 3, 6, 4, 5, 100)
	idx := consolidationRound(f, "arce:devnet")
	if len(idx) != ledger.MaxShieldedItems {
		t.Fatalf("round size = %d", len(idx))
	}
	for _, i := range idx {
		if f.Notes[i].Amount > 8 {
			t.Fatalf("merged a large note: %d", f.Notes[i].Amount)
		}
	}
	if consolidationRound(notesOf(5), "arce:devnet") != nil {
		t.Fatal("a single note was merged")
	}
}
