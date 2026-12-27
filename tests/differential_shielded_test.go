package tests

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
)

// TestDifferentialShielded replays real shielded transactions, valid and
// tampered, through the Go and Python ledgers. Both must accept and refuse
// the same ones with the same codes and fees, and reach the same root after
// every transaction. The proofs are fresh each run, so this also checks that
// Python verifies whatever Go produces.
func TestDifferentialShielded(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is required for the differential check")
	}
	const network = "arne:devnet"
	const now, height = uint64(1_700_000_100), uint64(1)
	funder, _, _ := protocol.NewKeyPair(network)
	faucet, _, _ := protocol.NewKeyPair(network)
	genesis := node.DevnetGenesis(network, 1_700_000_000, funder, faucet)
	state, err := ledger.NewGenesis(genesis)
	if err != nil {
		t.Fatal(err)
	}
	native := protocol.NativeAsset(network)
	snapshot := map[string]string{}
	for key, value := range state.Snapshot() {
		snapshot[key] = hex.EncodeToString(value)
	}

	seed := func() []byte {
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		return b
	}
	alice, _ := shielded.NewSpendKey(seed())
	bob, _ := shielded.NewSpendKey(seed())

	var encoded, roots []string
	var receipts []stateReceipt
	// apply signs with the signer's current nonce, so the sequence stays
	// valid whether a case is refused at admission or fails in execution.
	apply := func(typ string, payload map[string]any) ledger.Receipt {
		t.Helper()
		account, _ := state.Account(funder.Address)
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: genesis.Chain,
			Type: typ, Signer: funder.Address, Nonce: account.Nonce,
			CreatedAt: 1_700_000_000, ExpiresAt: 1_700_003_600,
			FeeAsset: native, MaxFee: protocol.DefaultMaxFee(typ, payload), Payload: payload,
		}
		if err := tx.Sign(funder); err != nil {
			t.Fatal(err)
		}
		raw, err := protocol.Encode(tx.ToCBOR())
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, hex.EncodeToString(raw))
		r := state.ApplyTx(tx, now, height)
		root := state.Root()
		roots = append(roots, hex.EncodeToString(root[:]))
		receipts = append(receipts, stateReceipt{Success: r.Success, Code: string(r.Code), Fee: r.Fee})
		return r
	}
	note := func(owner *shielded.SpendKey, amount uint64) shielded.Note {
		n := shielded.Note{Asset: native, Amount: amount, Owner: owner.Owner()}
		_, _ = rand.Read(n.Rcm[:])
		return n
	}
	output := func(n shielded.Note, to *shielded.SpendKey) map[string]any {
		out, err := shielded.BuildOutput(n, to.IncomingKey().Public(), nil, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{
			"cm": out.CM[:], "cv": out.CV[:], "owner": out.Owner[:],
			"d": out.D, "proof": out.Proof, "enc": out.Enc,
		}
	}
	input := func(n shielded.Note, owner *shielded.SpendKey) map[string]any {
		cm, err := n.Commitment()
		if err != nil {
			t.Fatal(err)
		}
		proof, err := owner.SignSpend(cm, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		nf := owner.Nullifier(cm)
		return map[string]any{"cm": cm[:], "nf": nf[:], "proof": proof}
	}
	flip := func(b []byte, at int) []byte {
		c := append([]byte(nil), b...)
		c[at%len(c)] ^= 0x01
		return c
	}
	shield := func(n shielded.Note, out map[string]any) map[string]any {
		return map[string]any{
			"asset": native, "amount": n.Amount, "outputs": []any{out},
			"net_r": shielded.NetBlinding(nil, []shielded.Note{n}),
		}
	}
	mustSucceed := func(r ledger.Receipt, what string) {
		t.Helper()
		if !r.Success {
			t.Fatalf("%s failed in Go: %s %s", what, r.Code, r.Error)
		}
	}
	mustFail := func(r ledger.Receipt, what string) {
		t.Helper()
		if r.Success {
			t.Fatalf("%s succeeded in Go", what)
		}
	}

	// Shield 5 to alice.
	a := note(alice, 500)
	mustSucceed(apply(protocol.TxShield, shield(a, output(a, alice))), "shield")

	// Tampered shields: range proof, value commitment, binding, net_r, and an
	// amount that does not match the note.
	for i, mutate := range []func(map[string]any){
		func(o map[string]any) { o["proof"] = flip(o["proof"].([]byte), 100) },
		func(o map[string]any) { o["cv"] = flip(o["cv"].([]byte), 7) },
		func(o map[string]any) { o["d"] = flip(o["d"].([]byte), 3) },
	} {
		n := note(alice, 50)
		out := output(n, alice)
		mutate(out)
		mustFail(apply(protocol.TxShield, shield(n, out)), "tampered shield "+string(rune('a'+i)))
	}
	n := note(alice, 50)
	p := shield(n, output(n, alice))
	p["net_r"] = flip(p["net_r"].([]byte), 0)
	mustFail(apply(protocol.TxShield, p), "shield with a wrong net_r")
	p = shield(n, output(n, alice))
	p["amount"] = uint64(51)
	mustFail(apply(protocol.TxShield, p), "shield of a different amount")

	// Alice pays bob 3 with 2 change.
	toBob, change := note(bob, 300), note(alice, 200)
	transfer := map[string]any{
		"asset": native, "inputs": []any{input(a, alice)},
		"outputs": []any{output(toBob, bob), output(change, alice)},
		"net_r":   shielded.NetBlinding([]shielded.Note{a}, []shielded.Note{toBob, change}),
	}
	mustSucceed(apply(protocol.TxShieldedTransfer, transfer), "shielded transfer")
	// Spending the same note again is a double spend.
	again := note(bob, 500)
	mustFail(apply(protocol.TxShieldedTransfer, map[string]any{
		"asset": native, "inputs": []any{input(a, alice)},
		"outputs": []any{output(again, bob)},
		"net_r":   shielded.NetBlinding([]shielded.Note{a}, []shielded.Note{again}),
	}), "double spend")
	// Bob's note spent with alice's key: the spend proof does not verify.
	stolen := note(alice, 300)
	mustFail(apply(protocol.TxShieldedTransfer, map[string]any{
		"asset": native, "inputs": []any{input(toBob, alice)},
		"outputs": []any{output(stolen, alice)},
		"net_r":   shielded.NetBlinding([]shielded.Note{toBob}, []shielded.Note{stolen}),
	}), "spend with the wrong key")
	// Outputs worth more than the inputs.
	inflated := note(bob, 201)
	mustFail(apply(protocol.TxShieldedTransfer, map[string]any{
		"asset": native, "inputs": []any{input(change, alice)},
		"outputs": []any{output(inflated, bob)},
		"net_r":   shielded.NetBlinding([]shielded.Note{change}, []shielded.Note{inflated}),
	}), "inflating transfer")

	// Bob unshields 3 to the funder's public account.
	unshield := func(amount uint64) map[string]any {
		return map[string]any{
			"asset": native, "amount": amount, "to": funder.Address,
			"inputs": []any{input(toBob, bob)},
			"net_r":  shielded.NetBlinding([]shielded.Note{toBob}, nil),
		}
	}
	mustFail(apply(protocol.TxUnshield, unshield(301)), "unshield more than the note")
	mustSucceed(apply(protocol.TxUnshield, unshield(300)), "unshield")
	mustFail(apply(protocol.TxUnshield, unshield(300)), "unshield the spent note again")

	record := differentialRecord{
		Kind: "state", Network: network, Chain: genesis.Chain,
		Snapshot: snapshot, Txs: encoded, Now: now, Height: height,
	}
	got := runStateDiff(t, record)
	if len(got.Roots) != len(roots) || len(got.Receipts) != len(receipts) {
		t.Fatalf("python returned %d roots and %d receipts, want %d", len(got.Roots), len(got.Receipts), len(roots))
	}
	for i := range roots {
		if got.Receipts[i] != receipts[i] {
			t.Fatalf("case %d: receipt diverged\ngo: %+v\npy: %+v", i, receipts[i], got.Receipts[i])
		}
		if got.Roots[i] != roots[i] {
			t.Fatalf("case %d: root diverged\ngo: %s\npy: %s", i, roots[i], got.Roots[i])
		}
	}
}

type stateDiffResult struct {
	Roots          []string          `json:"roots"`
	Receipts       []stateReceipt    `json:"receipts"`
	ProposalStatus map[string]string `json:"proposal_status,omitempty"`
}

func runStateDiff(t *testing.T, record differentialRecord) stateDiffResult {
	t.Helper()
	path := filepath.Join(t.TempDir(), "corpus.jsonl")
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("uv", "run", "python", "-m", "arne.diffcheck", path)
	cmd.Dir = ".."
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python diffcheck: %v\n%s", err, output)
	}
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<20)
	if !scanner.Scan() {
		t.Fatalf("python returned nothing: %s", output)
	}
	var got stateDiffResult
	if err := json.Unmarshal(scanner.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, scanner.Text())
	}
	return got
}
