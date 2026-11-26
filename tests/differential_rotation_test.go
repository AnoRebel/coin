package tests

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os/exec"
	"testing"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
)

// TestDifferentialConsensusKeyRotation: Go and Python must accept and refuse
// the same consensus key rotations and reach the same root after each, since
// a mixed validator set stops on the first app-hash difference.
func TestDifferentialConsensusKeyRotation(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is required for the differential check")
	}
	const network = "arne:devnet"
	const now = uint64(1_700_000_100)
	funder, _, _ := protocol.NewKeyPair(network)
	faucet, _, _ := protocol.NewKeyPair(network)
	genesis := node.DevnetGenesis(network, 1_700_000_000, funder, faucet)
	state, err := ledger.NewGenesis(genesis)
	if err != nil {
		t.Fatal(err)
	}
	key := func() ed25519.PrivateKey {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		return k
	}
	pub := func(k ed25519.PrivateKey) []byte { return []byte(k.Public().(ed25519.PublicKey)) }
	a, b, a2, a3, c := key(), key(), key(), key(), key()
	if err := state.SetGenesisValidators([]ledger.ConsensusKey{{PubKey: pub(a), Power: 7}, {PubKey: pub(b), Power: 3}}); err != nil {
		t.Fatal(err)
	}
	state.SetHeight(5)
	snapshot := map[string]string{}
	for k, v := range state.Snapshot() {
		snapshot[k] = hex.EncodeToString(v)
	}

	rotate := func(chain string, oldKey, newKey ed25519.PrivateKey) map[string]any {
		msg, err := ledger.RotationMessage(chain, pub(oldKey), pub(newKey))
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{
			"old": pub(oldKey), "new": pub(newKey),
			"old_sig": ed25519.Sign(oldKey, msg), "new_sig": ed25519.Sign(newKey, msg),
		}
	}
	var encoded, roots []string
	var receipts []stateReceipt
	apply := func(payload map[string]any) {
		account, _ := state.Account(funder.Address)
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: genesis.Chain,
			Type: protocol.TxRotateConsensusKey, Signer: funder.Address, Nonce: account.Nonce,
			CreatedAt: 1_700_000_000, ExpiresAt: 1_700_003_600,
			FeeAsset: protocol.NativeAsset(network), MaxFee: 10_000, Payload: payload,
		}
		if err := tx.Sign(funder); err != nil {
			t.Fatal(err)
		}
		raw, _ := protocol.Encode(tx.ToCBOR())
		encoded = append(encoded, hex.EncodeToString(raw))
		r := state.ApplyTx(tx, now, 5)
		root := state.Root()
		roots = append(roots, hex.EncodeToString(root[:]))
		receipts = append(receipts, stateReceipt{Success: r.Success, Code: string(r.Code), Fee: r.Fee})
	}
	apply(rotate(genesis.Chain, a, a2))   // ok
	apply(rotate(genesis.Chain, a2, a3))  // same block as a2 became active
	apply(rotate(genesis.Chain, a, a2))   // replay
	apply(rotate(genesis.Chain, b, a))    // retired key reused
	apply(rotate("arne-testnet-1", b, c)) // signed for another chain
	bad := rotate(genesis.Chain, b, c)
	bad["new_sig"] = bad["old_sig"]
	apply(bad) // new key did not sign
	extra := rotate(genesis.Chain, b, c)
	extra["power"] = uint64(9)
	apply(extra)                         // extra field
	apply(map[string]any{"old": pub(b)}) // missing fields
	apply(rotate(genesis.Chain, b, c))   // ok

	if !receipts[0].Success || !receipts[len(receipts)-1].Success {
		t.Fatalf("the valid rotations failed in Go: %+v", receipts)
	}
	got := runStateDiff(t, differentialRecord{
		Kind: "state", Network: network, Chain: genesis.Chain,
		Snapshot: snapshot, Txs: encoded, Now: now, Height: 5,
	})
	if len(got.Roots) != len(roots) {
		t.Fatalf("python returned %d roots, want %d", len(got.Roots), len(roots))
	}
	for i := range roots {
		if got.Receipts[i] != receipts[i] {
			t.Fatalf("case %d: receipt diverged\ngo: %+v\npy: %+v", i, receipts[i], got.Receipts[i])
		}
		if got.Roots[i] != roots[i] {
			t.Fatalf("case %d: root diverged", i)
		}
	}
}
