package mls

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/anorebel/coin/internal/memo"
)

// stream returns a deterministic byte stream: SHA-256(prefix || counter).
func stream(prefix string) io.Reader {
	var buf bytes.Buffer
	var ctr [8]byte
	for i := uint64(0); buf.Len() < 64*1024; i++ {
		binary.BigEndian.PutUint64(ctr[:], i)
		h := sha256.New()
		h.Write([]byte(prefix))
		h.Write(ctr[:])
		buf.Write(h.Sum(nil))
	}
	return &buf
}

type actor struct {
	id   string
	seed []byte
	key  ed25519.PrivateKey
}

func newActor(name string) actor {
	seed := sha256.Sum256([]byte("mls-actor-" + name))
	return actor{id: name, seed: seed[:], key: ed25519.NewKeyFromSeed(seed[:])}
}

func (a actor) member(t *testing.T) Member {
	t.Helper()
	pub, err := memo.PublicKey(a.seed)
	if err != nil {
		t.Fatal(err)
	}
	return Member{ID: a.id, Identity: a.key.Public().(ed25519.PublicKey), Key: pub}
}

func (a actor) signer() Signer { return Signer{ID: a.id, Key: a.key} }

func TestEpochRotationRemovesAccess(t *testing.T) {
	alice, bob := newActor("alice"), newActor("bob")
	group, err := New("team", []Member{alice.member(t), bob.member(t)}, stream("init"))
	if err != nil {
		t.Fatal(err)
	}
	welcome, err := group.Welcome(bob.id, stream("welcome-bob"))
	if err != nil {
		t.Fatal(err)
	}
	bobView, err := Join(welcome, bob.id, bob.seed)
	if err != nil {
		t.Fatal(err)
	}

	before, err := group.Seal([]byte("before removal"), stream("seal-1"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := bobView.Open(before); err != nil || string(got) != "before removal" {
		t.Fatalf("bob open before removal = %q, %v", got, err)
	}

	commit, err := group.Commit(Remove, Member{ID: bob.id}, alice.signer(), stream("remove-bob"))
	if err != nil {
		t.Fatal(err)
	}
	if err := group.Apply(commit, alice.id, alice.seed); err != nil {
		t.Fatal(err)
	}
	if err := bobView.Apply(commit, bob.id, bob.seed); !errors.Is(err, ErrNotMember) {
		t.Fatalf("removed member applied the commit: %v", err)
	}
	if bobView.Epoch != 0 || group.Epoch != 1 {
		t.Fatalf("epochs = bob %d, alice %d", bobView.Epoch, group.Epoch)
	}

	after, err := group.Seal([]byte("after removal"), stream("seal-2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bobView.Open(after); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("removed member decrypted the new epoch: %v", err)
	}
	if got, err := group.Open(after); err != nil || string(got) != "after removal" {
		t.Fatalf("alice open after removal = %q, %v", got, err)
	}
	// Removal protects later epochs only; history stays readable.
	if got, err := bobView.Open(before); err != nil || string(got) != "before removal" {
		t.Fatalf("bob history = %q, %v", got, err)
	}
}

func TestAddUpdateAndTamperRejection(t *testing.T) {
	alice, bob, carol := newActor("alice"), newActor("bob"), newActor("carol")
	group, err := New("team", []Member{alice.member(t), bob.member(t)}, stream("init"))
	if err != nil {
		t.Fatal(err)
	}

	add, err := group.Commit(Add, carol.member(t), alice.signer(), stream("add-carol"))
	if err != nil {
		t.Fatal(err)
	}
	if err := group.Apply(add, alice.id, alice.seed); err != nil {
		t.Fatal(err)
	}
	welcome, err := group.Welcome(carol.id, stream("welcome-carol"))
	if err != nil {
		t.Fatal(err)
	}
	carolView, err := Join(welcome, carol.id, carol.seed)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := group.Seal([]byte("hello carol"), stream("seal-carol"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := carolView.Open(msg); err != nil || string(got) != "hello carol" {
		t.Fatalf("carol open = %q, %v", got, err)
	}

	// A member added twice is rejected.
	if _, err := group.Commit(Add, carol.member(t), alice.signer(), stream("add-again")); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate add = %v", err)
	}
	// A non-member cannot sign a commit.
	mallory := newActor("mallory")
	if _, err := group.Commit(Remove, Member{ID: bob.id}, mallory.signer(), stream("bad-signer")); !errors.Is(err, ErrNotMember) {
		t.Fatalf("non-member commit = %v", err)
	}
	// Removing an unknown member fails.
	if _, err := group.Commit(Remove, Member{ID: "mallory"}, alice.signer(), stream("bad-remove")); !errors.Is(err, ErrMember) {
		t.Fatalf("unknown remove = %v", err)
	}

	// A tampered member list no longer verifies.
	probe, err := group.Commit(Remove, Member{ID: bob.id}, alice.signer(), stream("probe"))
	if err != nil {
		t.Fatal(err)
	}
	tampered := probe
	tampered.Members = cloneMembers(probe.Members)
	tampered.Members[0].Key[0] ^= 1
	if err := group.Apply(tampered, alice.id, alice.seed); !errors.Is(err, ErrSignature) {
		t.Fatalf("tampered commit = %v", err)
	}
	// A stale commit is refused.
	remove, err := group.Commit(Remove, Member{ID: bob.id}, alice.signer(), stream("remove-bob"))
	if err != nil {
		t.Fatal(err)
	}
	if err := group.Apply(remove, alice.id, alice.seed); err != nil {
		t.Fatal(err)
	}
	if err := carolView.Apply(remove, carol.id, carol.seed); err != nil {
		t.Fatal(err)
	}
	if err := group.Apply(remove, alice.id, alice.seed); !errors.Is(err, ErrStale) {
		t.Fatalf("replayed commit = %v", err)
	}

	// Updating carol's key locks out the old key material.
	nextCarol := newActor("carol-v2")
	nextCarol.id = carol.id
	update, err := group.Commit(Update, nextCarol.member(t), alice.signer(), stream("update-carol"))
	if err != nil {
		t.Fatal(err)
	}
	if err := carolView.Apply(update, carol.id, carol.seed); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("old key applied the update: %v", err)
	}
	if err := group.Apply(update, alice.id, alice.seed); err != nil {
		t.Fatal(err)
	}
	fresh, err := group.Welcome(carol.id, stream("welcome-carol-v2"))
	if err != nil {
		t.Fatal(err)
	}
	freshView, err := Join(fresh, carol.id, nextCarol.seed)
	if err != nil {
		t.Fatal(err)
	}
	msg, err = group.Seal([]byte("new key only"), stream("seal-v2"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := freshView.Open(msg); err != nil || string(got) != "new key only" {
		t.Fatalf("new carol open = %q, %v", got, err)
	}
	if _, err := carolView.Open(msg); !errors.Is(err, ErrDecrypt) {
		t.Fatal("old carol key decrypted the new epoch")
	}
}

func TestSealBoundsAndWelcomeChecks(t *testing.T) {
	alice, bob := newActor("alice"), newActor("bob")
	group, err := New("team", []Member{alice.member(t), bob.member(t)}, stream("init"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := group.Seal(make([]byte, MaxPlaintext+1), stream("big")); !errors.Is(err, ErrGroup) {
		t.Fatalf("oversize seal = %v", err)
	}
	welcome, err := group.Welcome(bob.id, stream("welcome"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Join(welcome, bob.id, alice.seed); !errors.Is(err, ErrNotMember) {
		t.Fatalf("welcome opened with the wrong key = %v", err)
	}
	if _, err := Join(welcome, "mallory", bob.seed); !errors.Is(err, ErrMember) {
		t.Fatalf("welcome for an unknown member = %v", err)
	}
}

func TestDocumentRestoreAndPublicCommit(t *testing.T) {
	alice, bob := newActor("alice"), newActor("bob")
	group, err := New("team", []Member{alice.member(t), bob.member(t)}, stream("init"))
	if err != nil {
		t.Fatal(err)
	}
	doc := group.Document()
	if err := ValidateDocument(doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Wrapped) != 2 {
		t.Fatalf("wrapped = %d", len(doc.Wrapped))
	}

	// A node with only the document can accept a member's commit.
	commit, err := group.Commit(Remove, Member{ID: bob.id}, alice.signer(), stream("remove"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyCommit(doc, commit); err != nil {
		t.Fatal(err)
	}
	if err := group.Apply(commit, alice.id, alice.seed); err != nil {
		t.Fatal(err)
	}

	// A fresh joiner recovers the current epoch from the document alone.
	carol := newActor("carol")
	doc = group.Document()
	fresh, err := Restore(State{Doc: doc}, carol.id, carol.seed)
	if !errors.Is(err, ErrNotMember) {
		t.Fatalf("restore for an outsider = %v", err)
	}
	_ = fresh

	add, err := group.Commit(Add, carol.member(t), alice.signer(), stream("add-carol"))
	if err != nil {
		t.Fatal(err)
	}
	if err := group.Apply(add, alice.id, alice.seed); err != nil {
		t.Fatal(err)
	}
	doc = group.Document()
	carolView, err := Restore(State{Doc: doc}, carol.id, carol.seed)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := group.Seal([]byte("welcome carol"), stream("seal-carol"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := carolView.Open(msg); err != nil || string(got) != "welcome carol" {
		t.Fatalf("carol open = %q, %v", got, err)
	}

	// The persisted state round-trips, including earlier epochs.
	state := group.State()
	restored, err := Restore(state, alice.id, alice.seed)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := restored.Open(msg); err != nil || string(got) != "welcome carol" {
		t.Fatalf("restored open = %q, %v", got, err)
	}
}

func TestPublicCommitRejectsTamperAndStale(t *testing.T) {
	alice, bob := newActor("alice"), newActor("bob")
	group, err := New("team", []Member{alice.member(t), bob.member(t)}, stream("init"))
	if err != nil {
		t.Fatal(err)
	}
	doc := group.Document()

	commit, err := group.Commit(Remove, Member{ID: bob.id}, alice.signer(), stream("remove"))
	if err != nil {
		t.Fatal(err)
	}
	tampered := commit
	tampered.Members = cloneMembers(commit.Members)
	tampered.Members[0].Key[0] ^= 1
	if err := VerifyCommit(doc, tampered); !errors.Is(err, ErrSignature) {
		t.Fatalf("tampered = %v", err)
	}
	if err := VerifyCommit(doc, commit); err != nil {
		t.Fatal(err)
	}
	advanced := Document{V: doc.V, Group: doc.Group, Epoch: doc.Epoch + 1, Members: doc.Members, Wrapped: doc.Wrapped}
	if err := VerifyCommit(advanced, commit); !errors.Is(err, ErrStale) {
		t.Fatalf("stale = %v", err)
	}
	missing := commit
	missing.Wrapped = map[string][]byte{}
	if err := VerifyCommit(doc, missing); err == nil {
		t.Fatal("commit without wrapped secrets was accepted")
	}
}
