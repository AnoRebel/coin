package shielded

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"

	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/smt"
)

const (
	notePrefix      = "shielded/note/"
	nullifierPrefix = "shielded/nullifier/"
)

// Pool is the on-chain shielded state: the commitment tree and the nullifier
// set. Both live in one sparse Merkle tree, so one root covers note inclusion
// and spend status.
type Pool struct{ tree *smt.Tree }

// NewPool returns an empty pool.
func NewPool() *Pool { return &Pool{tree: smt.New()} }

// Root is the commitment tree root.
func (p *Pool) Root() [32]byte {
	return [32]byte(p.tree.Root())
}

// Insert records a note commitment and its owner. It rejects a duplicate.
func (p *Pool) Insert(note Note) ([32]byte, error) {
	cm, err := note.Commitment()
	if err != nil {
		return [32]byte{}, err
	}
	key := notePrefix + hex.EncodeToString(cm[:])
	if _, ok := p.tree.Get(key); ok {
		return [32]byte{}, fmt.Errorf("%w: duplicate commitment", ErrNote)
	}
	record, err := protocol.Encode(map[string]any{"owner": note.Owner})
	if err != nil {
		return [32]byte{}, err
	}
	p.tree.Set(key, record)
	return cm, nil
}

// Contains reports whether a commitment is in the tree.
func (p *Pool) Contains(cm [32]byte) bool {
	_, ok := p.tree.Get(notePrefix + hex.EncodeToString(cm[:]))
	return ok
}

// Owner returns the public spend key recorded for a commitment.
func (p *Pool) Owner(cm [32]byte) ([]byte, bool) {
	raw, ok := p.tree.Get(notePrefix + hex.EncodeToString(cm[:]))
	if !ok {
		return nil, false
	}
	m, err := protocol.DecodeMap(raw)
	if err != nil {
		return nil, false
	}
	owner, ok := m["owner"].([]byte)
	return owner, ok
}

// Spend marks a note spent. The owner must sign (nullifier, commitment), the
// nullifier must not be used before, and the commitment must exist.
func (p *Pool) Spend(cm, nullifier [32]byte, signature []byte) error {
	owner, ok := p.Owner(cm)
	if !ok {
		return ErrUnknown
	}
	if bytes.Equal(nullifier[:], make([]byte, 32)) {
		return fmt.Errorf("%w: empty nullifier", ErrForged)
	}
	if len(owner) != ed25519.PublicKeySize || !ed25519.Verify(ed25519.PublicKey(owner), spendAuthMessage(nullifier, cm), signature) {
		return ErrForged
	}
	key := nullifierPrefix + hex.EncodeToString(nullifier[:])
	if _, seen := p.tree.Get(key); seen {
		return ErrDoubleUse
	}
	p.tree.Set(key, cm[:])
	return nil
}

// Spent reports whether a nullifier is recorded.
func (p *Pool) Spent(nullifier [32]byte) bool {
	_, ok := p.tree.Get(nullifierPrefix + hex.EncodeToString(nullifier[:]))
	return ok
}
