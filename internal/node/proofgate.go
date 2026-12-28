package node

import (
	"errors"
	"sync"
	"time"

	"github.com/anorebel/coin/internal/ledger"
)

var (
	// ErrProofsBusy refuses a transaction while others are being checked.
	ErrProofsBusy = errors.New("busy checking other shielded transactions, try again shortly")
	// ErrProofsFull refuses a transaction while enough of them wait for a block.
	ErrProofsFull = errors.New("too many shielded transactions are waiting for a block, try again shortly")
	// ErrProofsWaiting refuses a second transaction from one signer.
	ErrProofsWaiting = errors.New("a shielded transaction from this account is already waiting for a block")
	// ErrProofsRefused refuses a signer whose last checked transaction failed.
	ErrProofsRefused = errors.New("a shielded transaction from this account was just refused, try again later")
)

// A signer waits refusalPause after a shielded transaction was refused, and twice
// as long after each further one, up to maxRefusalPause. Checking one costs a node
// much more than an ordinary transaction, and a refused one pays no fee. The count
// starts again after maxRefusalPause without a refusal.
const (
	refusalPause    = time.Minute
	maxRefusalPause = 64 * refusalPause
)

type refusals struct {
	until time.Time
	pause time.Duration
	// txs are the refused hashes. Anyone who saw one could send it again after the
	// wait, and so keep its signer waiting.
	txs map[string]bool
}

// ProofGate bounds the unpaid work peers can cause with shielded transactions.
// It never queues one, because a block commit waits for every mempool check in
// progress. The zero value is ready to use.
type ProofGate struct {
	mu      sync.Mutex
	active  map[string]bool // signers whose proofs are being checked
	pending map[string]bool // signers with a transaction in the mempool
	refused map[string]refusals
}

const (
	proofSlots = 2
	// maxPendingProofs bounds the shielded transactions in the mempool, which are
	// looked at again after every block. It is several full blocks of them.
	maxPendingProofs = 64
)

// ProofResult is how a check that passed Enter ended.
type ProofResult int

const (
	ProofDropped  ProofResult = iota // not admitted, through no fault of the signer
	ProofAdmitted                    // now in the mempool
	ProofRefused                     // the signer must wait before the next one
)

// ProofOutcome names the end of a check. err is why the ledger did not admit the
// transaction, and precheck the result of the cheap checks run again after that.
// If those fail too, a block changed the state meanwhile, unless it merely
// expired: a signer could time that to have proofs checked for nothing. Changing the
// state costs a signer the fee of an ordinary transaction.
func ProofOutcome(err, precheck error) ProofResult {
	switch {
	case err == nil:
		return ProofAdmitted
	case precheck == nil, ledger.CodeOf(precheck) == ledger.CodeExpired:
		return ProofRefused
	}
	return ProofDropped
}

// Committed forgets who has a transaction pending. The mempool checks each
// remaining one again right after a block, and Kept records it.
func (g *ProofGate) Committed() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pending = nil
}

// Kept records a transaction that stays in the mempool after a block.
func (g *ProofGate) Kept(signer string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hold(signer)
}

func (g *ProofGate) hold(signer string) {
	if g.pending == nil {
		g.pending = map[string]bool{}
	}
	g.pending[signer] = true
}

// Enter takes a slot. The caller must call done with the result. The signature
// must have been verified, or anyone could make a signer wait.
func (g *ProofGate) Enter(signer, hash string) (done func(ProofResult), err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r := g.refused[signer]; r.txs[hash] || time.Now().Before(r.until) {
		return nil, ErrProofsRefused
	}
	// One each. A signer could otherwise fill every place with variants of one
	// transaction, of which only one can ever pay a fee.
	if g.pending[signer] || g.active[signer] {
		return nil, ErrProofsWaiting
	}
	if len(g.pending)+len(g.active) >= maxPendingProofs {
		return nil, ErrProofsFull
	}
	if len(g.active) >= proofSlots {
		return nil, ErrProofsBusy
	}
	if g.active == nil {
		g.active = map[string]bool{}
	}
	g.active[signer] = true
	return func(result ProofResult) {
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.active, signer)
		switch result {
		case ProofAdmitted:
			g.hold(signer)
		case ProofRefused:
			g.refuse(signer, hash, time.Now())
		}
	}, nil
}

func (g *ProofGate) refuse(signer, hash string, now time.Time) {
	for other, r := range g.refused {
		if now.After(r.until.Add(maxRefusalPause)) {
			delete(g.refused, other)
		}
	}
	if g.refused == nil {
		g.refused = map[string]refusals{}
	}
	r := g.refused[signer]
	r.pause = min(max(refusalPause, 2*r.pause), maxRefusalPause)
	r.until = now.Add(r.pause)
	if r.txs == nil {
		r.txs = map[string]bool{}
	}
	r.txs[hash] = true
	g.refused[signer] = r
}
