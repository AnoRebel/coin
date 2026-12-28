package node

import (
	"crypto/rand"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
	"github.com/anorebel/coin/internal/storage"
)

func TestProofGateBoundsFreeWork(t *testing.T) {
	var g ProofGate
	enter := func(signer string) func(ProofResult) {
		t.Helper()
		done, err := g.Enter(signer, "tx")
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	refuses := func(signer string, want error) {
		t.Helper()
		if _, err := g.Enter(signer, "tx"); !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", signer, err, want)
		}
	}
	a, b := enter("a"), enter("b")
	refuses("a", ErrProofsWaiting)
	refuses("c", ErrProofsBusy)
	a(ProofRefused)
	b(ProofAdmitted)
	refuses("a", ErrProofsRefused)
	refuses("b", ErrProofsWaiting)
	enter("c")(ProofDropped)
	enter("c")(ProofDropped)

	for i := len(g.pending); i < maxPendingProofs; i++ {
		enter(fmt.Sprint("signer ", i))(ProofAdmitted)
	}
	refuses("c", ErrProofsFull)
	g.Committed()
	g.Kept("b")
	refuses("b", ErrProofsWaiting)
	enter("c")(ProofAdmitted)
}

func TestProofOutcome(t *testing.T) {
	invalid := errors.New("invalid proof")
	expired := &ledger.Error{Code: ledger.CodeExpired}
	spent := &ledger.Error{Code: ledger.CodeBadNonce}
	for _, c := range []struct {
		err, precheck error
		want          ProofResult
	}{{nil, nil, ProofAdmitted}, {invalid, nil, ProofRefused}, {expired, expired, ProofRefused}, {spent, spent, ProofDropped}} {
		if got := ProofOutcome(c.err, c.precheck); got != c.want {
			t.Errorf("%v, %v: %v", c.err, c.precheck, got)
		}
	}
}

// One account must not fill the mempool with variants of one transaction.
func TestOneShieldedTransactionPerAccount(t *testing.T) {
	const network = "arne:devnet"
	first, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	genesis := DevnetGenesis(network, 1_700_000_000, first, second)
	n, err := New(Config{
		Network: network, Chain: genesis.Chain, Params: ledger.DefaultParams(),
		Proposer: first.Address, Faucet: second, FaucetAmount: 1, Devnet: true,
	}, genesis, storage.NewMemory())
	if err != nil {
		t.Fatal(err)
	}
	native := protocol.NativeAsset(network)
	spend, err := shielded.NewSpendKey(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	note := shielded.Note{Asset: native, Amount: 1000, Owner: spend.Owner(), Rcm: [32]byte{1}}
	out, err := shielded.BuildOutput(note, spend.IncomingKey().Public(), nil, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Now().Unix())
	check := func(kp *protocol.KeyPair, variant uint64) error {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: genesis.Chain,
			Type: protocol.TxShield, Signer: kp.Address, CreatedAt: now, ExpiresAt: now + 3600 + variant,
			FeeAsset: native, MaxFee: 1_000_000_000,
			Payload: map[string]any{
				"asset": native, "amount": uint64(1000), "net_r": shielded.NetBlinding(nil, []shielded.Note{note}),
				"outputs": []any{map[string]any{
					"cm": out.CM[:], "cv": out.CV[:], "owner": out.Owner[:], "d": out.D, "proof": out.Proof, "enc": out.Enc,
				}},
			},
		}
		if err := tx.Sign(kp); err != nil {
			t.Fatal(err)
		}
		raw, err := protocol.Encode(tx.ToCBOR())
		if err != nil {
			t.Fatal(err)
		}
		_, err = n.CheckRaw(raw, false)
		return err
	}
	if err := check(first, 0); err != nil {
		t.Fatal(err)
	}
	if err := check(first, 1); !errors.Is(err, ErrProofsWaiting) {
		t.Fatalf("variant: %v", err)
	}
	if err := check(second, 0); err != nil {
		t.Fatalf("another account: %v", err)
	}
}

func TestRepeatedRefusalsWaitLonger(t *testing.T) {
	var g ProofGate
	now := time.Now()
	for i, want := range []time.Duration{1, 2, 4, 8, 16, 32, 64, 64} {
		g.refuse("a", "tx", now)
		if got := g.refused["a"].until.Sub(now); got != want*time.Minute {
			t.Fatalf("refusal %d: waits %v, want %v minutes", i+1, got, int(want))
		}
		now = g.refused["a"].until
	}
	// Sending a refused transaction again must not keep its signer waiting.
	g.refused["a"] = refusals{pause: time.Minute, txs: g.refused["a"].txs, until: time.Now().Add(-time.Second)}
	if _, err := g.Enter("a", "tx"); !errors.Is(err, ErrProofsRefused) {
		t.Fatal(err)
	}
	if _, err := g.Enter("a", "corrected"); err != nil {
		t.Fatal(err)
	}
	g.refused["a"] = refusals{until: now}
	g.refuse("b", "tx", now.Add(maxRefusalPause+time.Second))
	if _, ok := g.refused["a"]; ok {
		t.Fatal("an old refusal was not forgotten")
	}
}
