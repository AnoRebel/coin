package tests

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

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
	type record struct {
		Kind string `json:"kind,omitempty"`
		Hex  string `json:"hex"`
	}
	var corpus []record
	var expectedHex, expectedHash []string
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
			corpus = append(corpus, record{Kind: "tx", Hex: fmt.Sprintf("%x", raw)})
			expectedHex = append(expectedHex, fmt.Sprintf("%x", raw))
			expectedHash = append(expectedHash, hash)
			continue
		}
		value := randomValue(rng, 0)
		raw, err := protocol.Encode(value)
		if err != nil {
			t.Fatal(err)
		}
		corpus = append(corpus, record{Hex: fmt.Sprintf("%x", raw)})
		expectedHex = append(expectedHex, fmt.Sprintf("%x", raw))
		expectedHash = append(expectedHash, "")
	}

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
			Hex    string `json:"hex"`
			Hash   string `json:"hash"`
			Reject string `json:"reject"`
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
