package node

import (
	"errors"
	"sync"
	"time"
)

var (
	// ErrProofsBusy refuses a transaction while others are being checked.
	ErrProofsBusy = errors.New("busy checking other shielded transactions, try again shortly")
	// ErrProofsRefused refuses a signer whose last checked transaction failed.
	ErrProofsRefused = errors.New("a shielded transaction from this account was just refused, try again in a minute")
)

// refusalPause is how long a signer waits after a shielded transaction was
// refused. Checking one can cost seconds, and a refused one pays no fee.
const refusalPause = time.Minute

// ProofGate bounds the unpaid work peers can cause with shielded transactions.
// It never queues one, because a block commit waits for every mempool check in
// progress. The zero value is ready to use.
type ProofGate struct {
	mu     sync.Mutex
	active int
	paused map[string]time.Time
}

const proofSlots = 2

// Enter takes a slot. The caller must call done, and says whether the ledger
// refused the transaction. Its signature must have been verified, or anyone
// could make a signer wait.
func (g *ProofGate) Enter(signer string) (done func(refused bool), err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().Before(g.paused[signer]) {
		return nil, ErrProofsRefused
	}
	if g.active >= proofSlots {
		return nil, ErrProofsBusy
	}
	g.active++
	return func(refused bool) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.active--
		if !refused {
			return
		}
		now := time.Now()
		for other, until := range g.paused {
			if !now.Before(until) {
				delete(g.paused, other)
			}
		}
		if g.paused == nil {
			g.paused = map[string]time.Time{}
		}
		g.paused[signer] = now.Add(refusalPause)
	}, nil
}
