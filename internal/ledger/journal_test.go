package ledger

import "testing"

// TestNestedCommitJoinsEnclosingSection guards the undo journal: an inner
// section that commits must still be undone when its enclosing section rolls
// back. CheckTx and SimulateTx rely on that to leave state untouched.
func TestNestedCommitJoinsEnclosingSection(t *testing.T) {
	f := newFixture(t)
	s := f.state
	root := s.Root()

	s.Begin()
	s.set("test/outer", []byte("o"))
	s.Begin()
	s.set("test/inner", []byte("i"))
	s.Commit()
	s.Rollback()
	if _, ok := s.get("test/inner"); ok {
		t.Fatal("inner write survived the outer rollback")
	}
	if _, ok := s.get("test/outer"); ok {
		t.Fatal("outer write survived its rollback")
	}
	if s.Root() != root {
		t.Fatal("state root changed after a full rollback")
	}

	// An inner rollback undoes only the inner section.
	s.Begin()
	s.set("test/outer", []byte("o"))
	s.Begin()
	s.set("test/inner", []byte("i"))
	s.Rollback()
	s.Commit()
	if _, ok := s.get("test/inner"); ok {
		t.Fatal("rolled-back inner write survived")
	}
	if v, ok := s.get("test/outer"); !ok || string(v) != "o" {
		t.Fatal("outer write lost after an inner rollback")
	}
	if len(s.journal) != 0 || s.depth != 0 {
		t.Fatalf("journal left behind: %d entries, depth %d", len(s.journal), s.depth)
	}
}
