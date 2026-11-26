package channel

import (
	"os"
	"testing"
	"time"
)

func TestFileStoreSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	clock := time.Unix(1_700_000_000, 0)
	cfg := Config{Retention: time.Hour, Dir: dir, Now: func() time.Time { return clock }}

	store, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, duplicate, err := store.Publish(Message{Channel: "general/ops", Sender: "alice", ClientID: "m1", Text: "hello"})
	if err != nil || duplicate {
		t.Fatalf("publish: %v duplicate=%v", err, duplicate)
	}
	if _, _, err := store.Publish(Message{Channel: "general/ops", Sender: "bob", ClientID: "m1", Text: "hi"}); err != nil {
		t.Fatal(err)
	}

	reopened, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	page, err := reopened.Read("general/ops", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || page[0].Seq != 1 || page[0].Text != "hello" || page[1].Seq != 2 {
		t.Fatalf("reloaded = %+v", page)
	}

	// A retry after the restart is still a duplicate; a changed body conflicts.
	retry, duplicate, err := reopened.Publish(Message{Channel: "general/ops", Sender: "alice", ClientID: "m1", Text: "hello"})
	if err != nil || !duplicate || retry.ID != first.ID || retry.Seq != 1 {
		t.Fatalf("retry: %+v duplicate=%v err=%v", retry, duplicate, err)
	}
	if _, _, err := reopened.Publish(Message{Channel: "general/ops", Sender: "alice", ClientID: "m1", Text: "changed"}); err == nil {
		t.Fatal("changed body was accepted as a retry")
	}

	// Retention drops both messages, rewrites the file, and the rewrite survives
	// another restart.
	clock = clock.Add(2 * time.Hour)
	if removed := reopened.Prune(); removed != 2 {
		t.Fatalf("pruned = %d", removed)
	}
	after, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if page, err := after.Read("general/ops", 0, 10); err != nil || len(page) != 0 {
		t.Fatalf("after prune = %+v err=%v", page, err)
	}
}

func TestFileStoreIgnoresTruncatedTail(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Retention: time.Hour, Dir: dir}
	store, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Publish(Message{Channel: "team", Sender: "alice", ClientID: "m1", Text: "kept"}); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(channelFile(dir, "team"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"channel":"team","sender":"bob"`); err != nil {
		t.Fatal(err)
	}
	file.Close()

	reopened, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	page, err := reopened.Read("team", 0, 10)
	if err != nil || len(page) != 1 || page[0].Text != "kept" {
		t.Fatalf("reloaded = %+v err=%v", page, err)
	}
	// The next append starts after the message that survived.
	next, _, err := reopened.Publish(Message{Channel: "team", Sender: "bob", ClientID: "m2", Text: "next"})
	if err != nil || next.Seq != 2 {
		t.Fatalf("next = %+v err=%v", next, err)
	}
}
