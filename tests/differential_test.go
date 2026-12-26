package tests

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
)

// differentialRecord is one line of the corpus shared with arne.diffcheck.
type differentialRecord struct {
	Kind       string            `json:"kind,omitempty"`
	Hex        string            `json:"hex,omitempty"`
	Network    string            `json:"network,omitempty"`
	Chain      string            `json:"chain,omitempty"`
	Snapshot   map[string]string `json:"snapshot,omitempty"`
	Txs        []string          `json:"txs,omitempty"`
	Advances   []uint64          `json:"advances,omitempty"`
	Now        uint64            `json:"now,omitempty"`
	Height     uint64            `json:"height,omitempty"`
	Governance *governanceRecord `json:"governance,omitempty"`
	Contracts  *contractRecord   `json:"contracts,omitempty"`
	Templates  *templateRecord   `json:"templates,omitempty"`
}

// stateReceipt is the receipt subset compared across implementations.
type stateReceipt struct {
	Success bool   `json:"success"`
	Code    string `json:"code,omitempty"`
	Fee     uint64 `json:"fee"`
}

// TestDifferentialCBORParity feeds the same canonical frames to the Go and
// Python implementations and requires identical re-encoding and hashes.
func TestDifferentialCBORParity(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv is required for the differential check")
	}
	const network = "arne:devnet"
	chain, err := protocol.ChainID(network)
	if err != nil {
		t.Fatal(err)
	}
	kp, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	var corpus []differentialRecord
	var expectedHex, expectedHash []string
	var expectedRoots [][]string
	var expectedReceipts [][]stateReceipt
	for i := 0; i < 300; i++ {
		if i%3 == 0 {
			tx := randomTx(rng, network, chain, kp.Address)
			raw, err := protocol.Encode(tx.ToCBOR())
			if err != nil {
				t.Fatal(err)
			}
			hash, err := tx.Hash()
			if err != nil {
				t.Fatal(err)
			}
			corpus = append(corpus, differentialRecord{Kind: "tx", Hex: fmt.Sprintf("%x", raw)})
			expectedHex = append(expectedHex, fmt.Sprintf("%x", raw))
			expectedHash = append(expectedHash, hash)
			expectedRoots = append(expectedRoots, nil)
			expectedReceipts = append(expectedReceipts, nil)
			continue
		}
		value := randomValue(rng, 0)
		raw, err := protocol.Encode(value)
		if err != nil {
			t.Fatal(err)
		}
		corpus = append(corpus, differentialRecord{Hex: fmt.Sprintf("%x", raw)})
		expectedHex = append(expectedHex, fmt.Sprintf("%x", raw))
		expectedHash = append(expectedHash, "")
		expectedRoots = append(expectedRoots, nil)
		expectedReceipts = append(expectedReceipts, nil)
	}

	stateRecord, roots, receipts := stateTransitionCase(t)
	corpus = append(corpus, stateRecord)
	expectedHex = append(expectedHex, "")
	expectedHash = append(expectedHash, "")
	expectedRoots = append(expectedRoots, roots)
	expectedReceipts = append(expectedReceipts, receipts)

	dir := t.TempDir()
	corpusPath := filepath.Join(dir, "corpus.jsonl")
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, item := range corpus {
		if err := enc.Encode(item); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(corpusPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("uv", "run", "python", "-m", "arne.diffcheck", corpusPath)
	cmd.Dir = ".."
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python diffcheck: %v\n%s", err, output)
	}
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<20)
	for i := 0; scanner.Scan(); i++ {
		if i >= len(corpus) {
			t.Fatalf("python returned extra results: %s", scanner.Text())
		}
		var got struct {
			Hex      string         `json:"hex"`
			Hash     string         `json:"hash"`
			Reject   string         `json:"reject"`
			Roots    []string       `json:"roots"`
			Receipts []stateReceipt `json:"receipts"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &got); err != nil {
			t.Fatalf("case %d: %v: %s", i, err, scanner.Text())
		}
		if got.Reject != "" {
			t.Fatalf("case %d: python rejected a canonical frame: %s", i, got.Reject)
		}
		if got.Hex != expectedHex[i] {
			t.Fatalf("case %d: encoding diverged\ngo: %s\npy: %s\ninput: %s", i, expectedHex[i], got.Hex, corpus[i].Hex)
		}
		if corpus[i].Kind == "tx" && got.Hash != expectedHash[i] {
			t.Fatalf("case %d: transaction hash diverged\ngo: %s\npy: %s", i, expectedHash[i], got.Hash)
		}
		if expectedRoots[i] != nil {
			if len(got.Roots) != len(expectedRoots[i]) {
				t.Fatalf("case %d: %d state roots, want %d", i, len(got.Roots), len(expectedRoots[i]))
			}
			for j := range expectedRoots[i] {
				if got.Roots[j] != expectedRoots[i][j] {
					t.Fatalf("case %d tx %d: state root diverged\ngo: %s\npy: %s", i, j, expectedRoots[i][j], got.Roots[j])
				}
				if got.Receipts[j] != expectedReceipts[i][j] {
					t.Fatalf("case %d tx %d: receipt diverged\ngo: %+v\npy: %+v", i, j, expectedReceipts[i][j], got.Receipts[j])
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
}

func randomValue(rng *rand.Rand, depth int) any {
	if depth >= 4 {
		return randomScalar(rng)
	}
	switch rng.Intn(8) {
	case 0:
		items := make([]any, rng.Intn(4))
		for i := range items {
			items[i] = randomValue(rng, depth+1)
		}
		return items
	case 1:
		m := map[string]any{}
		for i := 0; i < rng.Intn(4); i++ {
			m[randomKey(rng)] = randomValue(rng, depth+1)
		}
		return m
	default:
		return randomScalar(rng)
	}
}

func randomScalar(rng *rand.Rand) any {
	switch rng.Intn(8) {
	case 0:
		return nil
	case 1:
		return rng.Intn(2) == 0
	case 2:
		return rng.Uint64()
	case 3:
		return -int64(rng.Uint64()&0x7fffffffffffffff) - 1
	case 4:
		return fmt.Sprintf("text-%d-é日", rng.Intn(1000))
	case 5:
		b := make([]byte, rng.Intn(16))
		rng.Read(b)
		return b
	case 6:
		return strings.Repeat("x", rng.Intn(24))
	default:
		return uint64(rng.Intn(24))
	}
}

func randomKey(rng *rand.Rand) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	n := 1 + rng.Intn(12)
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[rng.Intn(len(alphabet))]
	}
	return string(b)
}

func randomTx(rng *rand.Rand, network, chain, signer string) protocol.Tx {
	types := []string{
		protocol.TxTransfer, protocol.TxBatch, protocol.TxRegisterAsset,
		protocol.TxCreateEscrow, protocol.TxApprove, protocol.TxCreateIntent,
		protocol.TxCreateSub,
	}
	now := uint64(1_700_000_000 + rng.Intn(1_000_000))
	payload := map[string]any{}
	for i := 0; i < rng.Intn(4); i++ {
		payload[randomKey(rng)] = randomValue(rng, 1)
	}
	sig := protocol.Signature{
		Suite:  "ed25519-v1",
		PubKey: make([]byte, 32),
		Sig:    make([]byte, 64),
	}
	rng.Read(sig.PubKey)
	rng.Read(sig.Sig)
	return protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: network, Chain: chain,
		Type: types[rng.Intn(len(types))], Signer: signer,
		Nonce: uint64(rng.Intn(1 << 20)), CreatedAt: now,
		ExpiresAt:   now + uint64(rng.Intn(86_400)),
		FeeAsset:    "arce:mainnet",
		MaxFee:      uint64(rng.Intn(1_000_000)),
		PriorityFee: uint64(rng.Intn(10_000)),
		Payload:     payload, Signatures: []protocol.Signature{sig},
	}
}

// stateTransitionCase builds one shared snapshot and a deterministic sequence
// of signed transactions, returning the expected roots and receipts.
func stateTransitionCase(t *testing.T) (differentialRecord, []string, []stateReceipt) {
	t.Helper()
	const network = "arne:devnet"
	funder, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	faucet, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	const now, height = uint64(1_700_000_100), uint64(1)
	genesis := node.DevnetGenesis(network, 1_700_000_000, funder, faucet)
	state, err := ledger.NewGenesis(genesis)
	if err != nil {
		t.Fatal(err)
	}
	native := protocol.NativeAsset(network)
	nonces := map[string]uint64{}
	sign := func(kp *protocol.KeyPair, typ string, payload map[string]any, nonce uint64) protocol.Tx {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: genesis.Chain,
			Type: typ, Signer: kp.Address, Nonce: nonce,
			CreatedAt: 1_700_000_000, ExpiresAt: 1_700_003_600,
			FeeAsset: native, MaxFee: 10_000, Payload: payload,
		}
		if err := tx.Sign(kp); err != nil {
			t.Fatal(err)
		}
		return tx
	}
	next := func(kp *protocol.KeyPair, typ string, payload map[string]any) protocol.Tx {
		tx := sign(kp, typ, payload, nonces[kp.Address])
		nonces[kp.Address]++
		return tx
	}
	transfer := func(from *protocol.KeyPair, to *protocol.KeyPair, amount uint64) protocol.Tx {
		return next(from, protocol.TxTransfer, map[string]any{
			"asset": native, "to": to.Address, "amount": amount,
		})
	}

	txs := []protocol.Tx{
		transfer(funder, faucet, 1_000_000),
		transfer(faucet, funder, 2_000_000),
		transfer(funder, faucet, 10_000_000_000_000), // insufficient funds
		next(funder, protocol.TxApprove, map[string]any{
			"spender": faucet.Address, "asset": native, "amount": uint64(5_000_000), "expires_at": uint64(0),
		}),
		next(faucet, protocol.TxTransferFrom, map[string]any{
			"from": funder.Address, "to": faucet.Address, "asset": native, "amount": uint64(1_000_000),
		}),
		sign(funder, protocol.TxTransfer, map[string]any{
			"asset": native, "to": faucet.Address, "amount": uint64(1),
		}, 0), // stale nonce
		next(funder, protocol.TxBatch, map[string]any{
			"items": []any{
				map[string]any{"asset": native, "to": faucet.Address, "amount": uint64(11)},
				map[string]any{"asset": native, "to": faucet.Address, "amount": uint64(12)},
			},
		}),
		next(funder, protocol.TxCreateIntent, map[string]any{
			"reference": "invoice-7", "asset": native, "amount": uint64(7_000),
		}),
		next(faucet, protocol.TxCreateSub, map[string]any{
			"payee": funder.Address, "asset": native,
			"amount_per_period": uint64(100), "period": uint64(30), "total_cap": uint64(1_000),
		}),
		next(funder, protocol.TxTransfer, map[string]any{
			"asset": "usd:devnet", "to": faucet.Address, "amount": uint64(1),
		}), // unknown asset
		transfer(funder, faucet, 500_000),
	}
	expired := sign(funder, protocol.TxTransfer, map[string]any{
		"asset": native, "to": faucet.Address, "amount": uint64(1),
	}, nonces[funder.Address])
	expired.ExpiresAt = 1_600_000_000
	if err := expired.Sign(funder); err != nil {
		t.Fatal(err)
	}
	txs = append(txs, expired)

	snapshot := map[string]string{}
	for key, value := range state.Snapshot() {
		snapshot[key] = hex.EncodeToString(value)
	}
	var encoded []string
	var roots []string
	var receipts []stateReceipt
	record := func(tx protocol.Tx) {
		raw, err := protocol.Encode(tx.ToCBOR())
		if err != nil {
			t.Fatal(err)
		}
		encoded = append(encoded, hex.EncodeToString(raw))
		r := state.ApplyTx(tx, now, height)
		root := state.Root()
		roots = append(roots, hex.EncodeToString(root[:]))
		receipts = append(receipts, stateReceipt{Success: r.Success, Code: string(r.Code), Fee: r.Fee})
	}
	for _, tx := range txs {
		record(tx)
	}
	// Governance transactions start from the committed nonce: the sequence
	// above deliberately contains failures that do not consume one.
	account, _ := state.Account(funder.Address)
	govNonce := account.Nonce
	govTx := func(typ string, payload map[string]any) protocol.Tx {
		tx := sign(funder, typ, payload, govNonce)
		govNonce++
		return tx
	}
	bond := govTx(protocol.TxBond, map[string]any{"amount": uint64(5_000_000_000)})
	submit := govTx(protocol.TxSubmitProposal, map[string]any{
		"kind": "parameter", "title": "vector proposal", "deposit": uint64(100_000_000),
		"activation_height": uint64(10),
		"actions": []any{map[string]any{
			"type":   "set_parameter",
			"params": map[string]any{"name": "base_fee", "value": uint64(2000)},
		}},
	})
	proposalID := governance.ProposalID(network, funder.Address, submit.Nonce)
	for _, tx := range []protocol.Tx{
		bond,
		submit,
		govTx(protocol.TxVoteProposal, map[string]any{
			"id": proposalID, "option": "yes",
		}), // still in the deposit period, so it is rejected
	} {
		record(tx)
	}
	// The rejected vote did not consume a nonce.
	account, _ = state.Account(funder.Address)
	record(sign(funder, protocol.TxCancelProposal, map[string]any{"id": proposalID}, account.Nonce))
	return differentialRecord{
		Kind: "state", Network: network, Chain: genesis.Chain,
		Snapshot: snapshot, Txs: encoded, Now: now, Height: height,
	}, roots, receipts
}
