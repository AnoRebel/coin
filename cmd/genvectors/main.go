// Command genvectors writes the shared conformance vectors in spec/vectors.
// Run it from the repository root: go run ./cmd/genvectors
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/anorebel/coin/internal/ledger"
	arnememo "github.com/anorebel/coin/internal/memo"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
	"github.com/anorebel/coin/internal/smt"
)

const mnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"

func main() {
	dir := "spec/vectors"
	check := flag.Bool("check", false, "verify the checked-in vectors instead of writing them")
	flag.Parse()

	files := map[string][]byte{
		"cbor.json":     marshal(cborVectors()),
		"keys.json":     marshal(keyVectors()),
		"smt.json":      marshal(smtVectors()),
		"ledger.json":   marshal(ledgerVectors()),
		"tx.json":       marshal(txVectors()),
		"memo.json":     marshal(memoVectors()),
		"shielded.json": marshal(shieldedVectors()),
		"supply.json":   marshal(supplyVectors()),
	}
	if *check {
		if stale := verify(dir, files); stale > 0 {
			fmt.Fprintf(os.Stderr, "%d stale vector file(s); run go run ./cmd/genvectors\n", stale)
			os.Exit(1)
		}
		fmt.Println("vectors up to date")
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			panic(err)
		}
	}
	fmt.Println("wrote vectors to", dir)
}

func marshal(v any) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(b, '\n')
}

// verify reports generated files that differ from the checked-in copies.
func verify(dir string, files map[string][]byte) int {
	stale := 0
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(got, want) {
			fmt.Fprintln(os.Stderr, "stale:", filepath.Join(dir, name))
			stale++
		}
	}
	return stale
}

// txVectors pins the transaction envelope bytes, hash, and closed-schema
// rejection cases shared by both implementations.
func txVectors() map[string]any {
	const network = "arne:devnet"
	chain, _ := protocol.ChainID(network)
	kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 0, network)
	if err != nil {
		panic(err)
	}
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: network, Chain: chain,
		Type: protocol.TxTransfer, Signer: kp.Address, Nonce: 0,
		CreatedAt: 1_700_000_000, ExpiresAt: 1_700_003_600,
		FeeAsset: protocol.NativeAsset(network), MaxFee: 1_000,
		PriorityFee: 0,
		Payload:     map[string]any{"to": kp.Address, "asset": protocol.NativeAsset(network), "amount": uint64(1_000_000)},
	}
	encode := func(m map[string]any) string {
		b, err := protocol.Encode(m)
		if err != nil {
			panic(err)
		}
		return hex.EncodeToString(b)
	}
	unsigned := encode(tx.ToCBOR())
	unsignedHash, err := tx.Hash()
	if err != nil {
		panic(err)
	}
	if err := tx.Sign(kp); err != nil {
		panic(err)
	}
	signed := encode(tx.ToCBOR())
	signedHash, err := tx.Hash()
	if err != nil {
		panic(err)
	}

	withField := func(m map[string]any, key string, value any) string {
		m[key] = value
		return encode(m)
	}
	badSignature := tx.ToCBOR()
	badSignature["signatures"] = []any{map[string]any{
		"suite": tx.Signatures[0].Suite, "pubkey": tx.Signatures[0].PubKey,
		"sig": tx.Signatures[0].Sig, "kid": "key-1",
	}}
	return map[string]any{
		"envelope": map[string]any{
			"name": "transfer", "network": network, "chain": chain,
			"signer": kp.Address,
		},
		"valid": []map[string]any{
			{"name": "unsigned", "cbor": unsigned, "hash": unsignedHash, "signed": false},
			{"name": "signed", "cbor": signed, "hash": signedHash, "signed": true},
		},
		"invalid": []map[string]any{
			{"name": "unknown-envelope-field", "cbor": withField(tx.ToCBOR(), "crit", []any{"ext"})},
			{"name": "unknown-signature-field", "cbor": encode(badSignature)},
		},
	}
}

// memoVectors pins key derivation and ciphertext bytes with fixed entropy so
// both implementations can decrypt and reproduce the same sealed memo.
func memoVectors() map[string]any {
	const network = "arne:devnet"
	recipient, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, 1, network)
	if err != nil {
		panic(err)
	}
	seed := recipient.Private.Seed()
	pub, err := arnememo.PublicKey(seed)
	if err != nil {
		panic(err)
	}
	seq := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i + 1)
		}
		return b
	}
	ephemeral, nonce := seq(32), seq(12)
	sealed, err := arnememo.Seal(pub, []byte("invoice 42"), bytes.NewReader(append(ephemeral, nonce...)))
	if err != nil {
		panic(err)
	}
	return map[string]any{
		"mnemonic": mnemonic, "network": network, "recipient_index": 1,
		"recipient_public": hex.EncodeToString(pub),
		"plaintext":        "invoice 42",
		"ephemeral_seed":   hex.EncodeToString(ephemeral),
		"nonce":            hex.EncodeToString(nonce),
		"sealed":           hex.EncodeToString(sealed),
	}
}

type cborCase struct {
	Name string `json:"name"`
	Hex  string `json:"hex"`
	JSON any    `json:"json"`
}

func cborVectors() map[string]any {
	bytesVal := func(b []byte) map[string]any { return map[string]any{"$bytes": hex.EncodeToString(b)} }
	cases := []struct {
		name string
		val  any
	}{
		{"nil", nil},
		{"false", false},
		{"true", true},
		{"uint-0", uint64(0)},
		{"uint-23", uint64(23)},
		{"uint-24", uint64(24)},
		{"uint-255", uint64(255)},
		{"uint-256", uint64(256)},
		{"uint-max", uint64(18446744073709551615)},
		{"neg-1", int64(-1)},
		{"neg-1000", int64(-1000)},
		{"text-empty", ""},
		{"text-arne", "arne"},
		{"text-unicode", "AnoRebelCoin ⚡"},
		{"bytes-empty", []byte{}},
		{"bytes", []byte{0, 1, 2, 254, 255}},
		{"array", []any{uint64(1), "two", []byte{3}}},
		{"map-short-keys", map[string]any{"a": uint64(1), "bb": uint64(2), "ccc": uint64(3)}},
		{"map-nested", map[string]any{"k": map[string]any{"x": []any{true, nil}}}},
	}
	var out []cborCase
	for _, c := range cases {
		enc, err := protocol.Encode(c.val)
		if err != nil {
			panic(err)
		}
		var jsonVal any = c.val
		switch v := c.val.(type) {
		case []byte:
			jsonVal = bytesVal(v)
		case []any:
			parts := make([]any, len(v))
			for i, item := range v {
				if b, ok := item.([]byte); ok {
					parts[i] = bytesVal(b)
				} else {
					parts[i] = item
				}
			}
			jsonVal = parts
		}
		out = append(out, cborCase{Name: c.name, Hex: hex.EncodeToString(enc), JSON: jsonVal})
	}
	return map[string]any{"cases": out}
}

type derivation struct {
	Path    []uint32          `json:"path"`
	Private string            `json:"private"`
	Public  string            `json:"public"`
	Address map[string]string `json:"address"`
}

func keyVectors() map[string]any {
	var derivations []derivation
	for _, idx := range []uint32{0, 1, 2} {
		priv, err := protocol.DerivePath(mnemonic, "", 0, 0, idx)
		if err != nil {
			panic(err)
		}
		kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, idx, "arne:devnet")
		if err != nil {
			panic(err)
		}
		derivations = append(derivations, derivation{
			Path: []uint32{44, 9999, 0, 0, idx}, Private: hex.EncodeToString(priv),
			Public: hex.EncodeToString(kp.Public),
			Address: map[string]string{
				"arne:devnet":          kp.Address,
				"arne:mainnet":         protocol.AddressFromPubKey(kp.Public, "arne:mainnet"),
				"arne:consortium/acme": protocol.AddressFromPubKey(kp.Public, "arne:consortium/acme"),
			},
		})
	}
	return map[string]any{"mnemonic": mnemonic, "passphrase": "", "derivations": derivations}
}

func smtVectors() map[string]any {
	sets := []map[string]string{
		{"a": "01"},
		{"a": "01", "b": "02"},
		{"a": "01", "b": "02", "c": "03", "d": "04"},
		{"account/alice/nonce": "0000000000000001", "balance/alice/arce:devnet": "0000000005f5e100", "asset/arce:devnet": "61726365"},
	}
	var cases []map[string]any
	for _, set := range sets {
		tr := smt.New()
		keys := make([]string, 0, len(set))
		for k := range set {
			keys = append(keys, k)
		}
		// deterministic insertion order
		for i := 0; i < len(keys); i++ {
			for j := i + 1; j < len(keys); j++ {
				if keys[j] < keys[i] {
					keys[i], keys[j] = keys[j], keys[i]
				}
			}
		}
		vals := make([]string, len(keys))
		for i, k := range keys {
			b, _ := hex.DecodeString(set[k])
			tr.Set(k, b)
			vals[i] = set[k]
		}
		root := tr.Root()
		var proofs []map[string]any
		for _, k := range keys {
			p := tr.Prove(k)
			siblings := make([]string, len(p.Siblings))
			for i, s := range p.Siblings {
				siblings[i] = hex.EncodeToString(s[:])
			}
			v := ""
			if p.Value != nil {
				v = hex.EncodeToString(p.Value)
			}
			proofs = append(proofs, map[string]any{
				"key": k, "value": v, "depth": p.Depth,
				"terminal": hex.EncodeToString(p.Terminal[:]), "siblings": siblings,
			})
		}
		cases = append(cases, map[string]any{
			"keys": keys, "values": vals, "root": hex.EncodeToString(root[:]), "proofs": proofs,
		})
	}
	return map[string]any{"cases": cases}
}

type vectorTx struct {
	Signer string `json:"signer"`
	CBOR   string `json:"cbor"`
}

type vectorReceipt struct {
	Success bool   `json:"success"`
	Code    string `json:"code,omitempty"`
	Fee     uint64 `json:"fee"`
}

type supplyGenesis struct {
	Time        uint64                       `json:"time"`
	Params      ledger.Params                `json:"params"`
	Assets      []protocol.Asset             `json:"assets,omitempty"`
	Allocations []ledger.Allocation          `json:"allocations,omitempty"`
	Pools       map[string]map[string]uint64 `json:"pools,omitempty"`
}

type supplyGenesisCase struct {
	Name          string        `json:"name"`
	Genesis       supplyGenesis `json:"genesis"`
	Accept        bool          `json:"accept"`
	ErrorContains string        `json:"error_contains,omitempty"`
	StateRoot     string        `json:"state_root,omitempty"`
}

type supplyReceipt struct {
	Success bool   `json:"success"`
	Code    string `json:"code,omitempty"`
	Fee     uint64 `json:"fee"`
}

type supplyBlock struct {
	Block     uint64          `json:"block"`
	Time      uint64          `json:"time"`
	Txs       []vectorTx      `json:"txs"`
	Receipts  []supplyReceipt `json:"receipts"`
	StateRoot string          `json:"state_root"`
}

type supplyMintCase struct {
	Name    string        `json:"name"`
	Genesis supplyGenesis `json:"genesis"`
	Blocks  []supplyBlock `json:"blocks"`
}

// supplyVectors pins genesis supply bounds and mint limits. Expected genesis
// outcomes and receipt codes are written by hand so a broken implementation
// cannot bless its own output.
func supplyVectors() map[string]any {
	const network = "arne:devnet"
	chain, _ := protocol.ChainID(network)
	keys := map[string]*protocol.KeyPair{}
	for i, name := range []string{"alice", "bob"} {
		kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, uint32(i), network)
		if err != nil {
			panic(err)
		}
		keys[name] = kp
	}
	params := ledger.DefaultParams()
	tokID := "tok:" + protocol.ShortNetwork(network)
	uncID := "unc:" + protocol.ShortNetwork(network)
	tok := protocol.Asset{
		ID: tokID, Class: "fiat", Symbol: "TOK", Name: "Supply Token",
		Decimals: 2, Policy: "capped", MaxSupply: 1000, Issuer: keys["alice"].Address,
	}
	unc := protocol.Asset{
		ID: uncID, Class: "fiat", Symbol: "UNC", Name: "Uncapped Token",
		Decimals: 2, Policy: "mintable", MaxSupply: 0, Issuer: keys["alice"].Address,
	}
	const now = uint64(1_700_000_000)
	mkGen := func(assets []protocol.Asset, allocations []ledger.Allocation, pools map[string]map[string]uint64) supplyGenesis {
		return supplyGenesis{Time: now, Params: params, Assets: assets, Allocations: allocations, Pools: pools}
	}
	build := func(sg supplyGenesis) ledger.Genesis {
		return ledger.Genesis{
			Network: network, Chain: chain, Time: sg.Time, Params: sg.Params,
			Assets: sg.Assets, Allocations: sg.Allocations, Pools: sg.Pools,
		}
	}
	genesisCases := []supplyGenesisCase{
		{
			Name: "allocations above cap", Accept: false, ErrorContains: tokID,
			Genesis: mkGen([]protocol.Asset{tok}, []ledger.Allocation{
				{Address: keys["alice"].Address, Asset: tokID, Amount: 600},
				{Address: keys["bob"].Address, Asset: tokID, Amount: 401},
			}, nil),
		},
		{
			Name: "pools count toward cap", Accept: false, ErrorContains: tokID,
			Genesis: mkGen([]protocol.Asset{tok}, []ledger.Allocation{
				{Address: keys["alice"].Address, Asset: tokID, Amount: 600},
			}, map[string]map[string]uint64{ledger.PoolFaucet: {tokID: 401}}),
		},
		{
			Name: "exactly at cap", Accept: true,
			Genesis: mkGen([]protocol.Asset{tok}, []ledger.Allocation{
				{Address: keys["alice"].Address, Asset: tokID, Amount: 600},
			}, map[string]map[string]uint64{ledger.PoolFaucet: {tokID: 400}}),
		},
		{
			Name: "uncapped sum overflows", Accept: false, ErrorContains: uncID,
			Genesis: mkGen([]protocol.Asset{unc}, []ledger.Allocation{
				{Address: keys["alice"].Address, Asset: uncID, Amount: ^uint64(0)},
				{Address: keys["bob"].Address, Asset: uncID, Amount: 1},
			}, nil),
		},
		{
			Name: "wrapping sum against a cap", Accept: false, ErrorContains: tokID,
			Genesis: mkGen([]protocol.Asset{tok}, []ledger.Allocation{
				{Address: keys["alice"].Address, Asset: tokID, Amount: ^uint64(0)},
				{Address: keys["bob"].Address, Asset: tokID, Amount: 11},
			}, nil),
		},
		{
			Name: "zero allocations accepted", Accept: true,
			Genesis: mkGen([]protocol.Asset{tok}, []ledger.Allocation{
				{Address: keys["alice"].Address, Asset: tokID, Amount: 0},
				{Address: keys["bob"].Address, Asset: "ghost:" + protocol.ShortNetwork(network), Amount: 0},
			}, nil),
		},
		{
			Name: "uncapped pool sum overflows", Accept: false, ErrorContains: uncID,
			Genesis: mkGen([]protocol.Asset{unc}, []ledger.Allocation{
				{Address: keys["alice"].Address, Asset: uncID, Amount: ^uint64(0)},
			}, map[string]map[string]uint64{ledger.PoolFaucet: {uncID: 1}}),
		},
	}
	for i := range genesisCases {
		c := &genesisCases[i]
		st, err := ledger.NewGenesis(build(c.Genesis))
		if c.Accept {
			if err != nil {
				panic("supply vector " + c.Name + ": unexpected error " + err.Error())
			}
			root := st.Root()
			c.StateRoot = hex.EncodeToString(root[:])
			continue
		}
		if err == nil {
			panic("supply vector " + c.Name + ": genesis was accepted")
		}
		if !strings.Contains(err.Error(), c.ErrorContains) {
			panic("supply vector " + c.Name + ": error " + err.Error() + " does not name " + c.ErrorContains)
		}
	}
	mk := func(signer, typ string, payload map[string]any, nonce uint64) protocol.Tx {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: chain,
			Type: typ, Signer: keys[signer].Address, Nonce: nonce,
			CreatedAt: now, ExpiresAt: 1_700_003_600,
			FeeAsset: protocol.NativeAsset(network), MaxFee: 10_000, Payload: payload,
		}
		if err := tx.Sign(keys[signer]); err != nil {
			panic(err)
		}
		return tx
	}
	type mintBlock struct {
		block uint64
		time  uint64
		txs   []protocol.Tx
		want  []supplyReceipt
	}
	runMint := func(name string, sg supplyGenesis, blocks []mintBlock) supplyMintCase {
		st, err := ledger.NewGenesis(build(sg))
		if err != nil {
			panic("supply vector " + name + ": " + err.Error())
		}
		out := supplyMintCase{Name: name, Genesis: sg}
		for _, block := range blocks {
			var signed []protocol.Tx
			var vtx []vectorTx
			for _, tx := range block.txs {
				unsigned := tx
				unsigned.Signatures = nil
				enc, err := protocol.Encode(unsigned.ToCBOR())
				if err != nil {
					panic(err)
				}
				signer := ""
				for label, kp := range keys {
					if kp.Address == tx.Signer {
						signer = label
					}
				}
				vtx = append(vtx, vectorTx{Signer: signer, CBOR: hex.EncodeToString(enc)})
				signed = append(signed, tx)
			}
			blk, receipts, err := st.ApplyBlock(signed, block.time, block.block, keys["alice"].Address)
			if err != nil {
				panic("supply vector " + name + ": " + err.Error())
			}
			if len(receipts) != len(block.want) {
				panic("supply vector " + name + ": receipt count mismatch")
			}
			vrs := make([]supplyReceipt, len(receipts))
			for i, r := range receipts {
				want := block.want[i]
				if r.Success != want.Success || string(r.Code) != want.Code {
					panic(fmt.Sprintf("supply vector %s: receipt %d = success %v code %q (%s), want success %v code %q",
						name, i, r.Success, r.Code, r.Error, want.Success, want.Code))
				}
				vrs[i] = supplyReceipt{Success: r.Success, Code: string(r.Code), Fee: r.Fee}
			}
			out.Blocks = append(out.Blocks, supplyBlock{
				Block: block.block, Time: block.time, Txs: vtx,
				Receipts: vrs, StateRoot: blk.StateRoot,
			})
		}
		return out
	}
	feeFund := uint64(100_000_000)
	native := protocol.NativeAsset(network)
	mintCases := []supplyMintCase{
		runMint("uncapped at max minting one fails", mkGen(
			[]protocol.Asset{unc},
			[]ledger.Allocation{
				{Address: keys["alice"].Address, Asset: native, Amount: feeFund},
				{Address: keys["alice"].Address, Asset: uncID, Amount: ^uint64(0)},
			}, nil,
		), []mintBlock{{
			block: 1, time: 1_700_000_100,
			txs:  []protocol.Tx{mk("alice", protocol.TxMint, map[string]any{"asset": uncID, "to": keys["alice"].Address, "amount": uint64(1)}, 0)},
			want: []supplyReceipt{{Success: false, Code: string(ledger.CodeSupplyLimit)}},
		}}),
		runMint("at max minus one minting one succeeds", mkGen(
			[]protocol.Asset{unc},
			[]ledger.Allocation{
				{Address: keys["alice"].Address, Asset: native, Amount: feeFund},
				{Address: keys["alice"].Address, Asset: uncID, Amount: ^uint64(0) - 1},
			}, nil,
		), []mintBlock{{
			block: 1, time: 1_700_000_100,
			txs:  []protocol.Tx{mk("alice", protocol.TxMint, map[string]any{"asset": uncID, "to": keys["alice"].Address, "amount": uint64(1)}, 0)},
			want: []supplyReceipt{{Success: true}},
		}}),
		runMint("failing mint followed by a transfer", mkGen(
			[]protocol.Asset{unc},
			[]ledger.Allocation{
				{Address: keys["alice"].Address, Asset: native, Amount: feeFund},
				{Address: keys["alice"].Address, Asset: uncID, Amount: ^uint64(0)},
			}, nil,
		), []mintBlock{{
			block: 1, time: 1_700_000_100,
			txs: []protocol.Tx{
				mk("alice", protocol.TxMint, map[string]any{"asset": uncID, "to": keys["alice"].Address, "amount": uint64(1)}, 0),
				mk("alice", protocol.TxTransfer, map[string]any{"asset": uncID, "to": keys["bob"].Address, "amount": uint64(10)}, 1),
			},
			want: []supplyReceipt{
				{Success: false, Code: string(ledger.CodeSupplyLimit)},
				{Success: true},
			},
		}}),
	}
	return map[string]any{
		"network": network, "chain": chain, "mnemonic": mnemonic,
		"genesis_cases": genesisCases, "mint_cases": mintCases,
	}
}

type vectorStep struct {
	Block     uint64            `json:"block"`
	Time      uint64            `json:"time"`
	SetRoute  map[string]uint64 `json:"set_route,omitempty"`
	Txs       []vectorTx        `json:"txs"`
	Receipts  []vectorReceipt   `json:"receipts"`
	StateRoot string            `json:"state_root"`
	TxRoot    string            `json:"tx_root"`
	BlockHash string            `json:"block_hash"`
}

func ledgerVectors() map[string]any {
	network := "arne:devnet"
	chain, _ := protocol.ChainID(network)
	keys := map[string]*protocol.KeyPair{}
	for i, name := range []string{"alice", "bob", "carol"} {
		kp, err := protocol.KeyPairFromMnemonic(mnemonic, "", 0, 0, uint32(i), network)
		if err != nil {
			panic(err)
		}
		keys[name] = kp
	}
	params := ledger.DefaultParams()
	params.UnbondingSeconds = 60
	usdID := "usd:" + protocol.ShortNetwork(network)
	native := protocol.NativeAsset(network)
	genesis := ledger.Genesis{
		Network: network, Chain: chain, Time: 1_700_000_000, Params: params,
		Assets: []protocol.Asset{{
			ID: usdID, Class: "fiat", Symbol: "USD", Name: "Vector Dollar",
			Decimals: 2, Policy: "capped", MaxSupply: 1_000_000_000, Issuer: keys["alice"].Address,
			Metadata: map[string]string{"iso4217": "USD"},
		}},
		Allocations: []ledger.Allocation{
			{Address: keys["alice"].Address, Asset: native, Amount: 100_000_000_000},
			{Address: keys["bob"].Address, Asset: native, Amount: 10_000_000_000},
			{Address: keys["carol"].Address, Asset: native, Amount: 10_000_000_000},
		},
		Pools: map[string]map[string]uint64{
			ledger.PoolFeeSwap: {native: 100_000_000_000},
		},
	}
	st, err := ledger.NewGenesis(genesis)
	if err != nil {
		panic(err)
	}
	nonces := map[string]uint64{}
	next := func(signer string) uint64 {
		n := nonces[signer]
		nonces[signer] = n + 1
		return n
	}
	mk := func(signer, typ string, payload map[string]any, feeAsset string) protocol.Tx {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: network, Chain: chain,
			Type: typ, Signer: keys[signer].Address, Nonce: next(signer),
			CreatedAt: 1_700_000_000, ExpiresAt: 1_700_100_000,
			FeeAsset: feeAsset, MaxFee: 1_000_000, Payload: payload,
		}
		if err := tx.Sign(keys[signer]); err != nil {
			panic(err)
		}
		return tx
	}
	steps := []vectorStep{}
	run := func(blockNo, at uint64, route map[string]uint64, txs ...protocol.Tx) {
		if route != nil {
			for asset, rate := range route {
				st.SetRoute(asset, rate)
			}
		}
		var signed []protocol.Tx
		var vtx []vectorTx
		for _, tx := range txs {
			unsigned := tx
			unsigned.Signatures = nil
			enc, err := protocol.Encode(unsigned.ToCBOR())
			if err != nil {
				panic(err)
			}
			signer := ""
			for name, kp := range keys {
				if kp.Address == tx.Signer {
					signer = name
				}
			}
			vtx = append(vtx, vectorTx{Signer: signer, CBOR: hex.EncodeToString(enc)})
			signed = append(signed, tx)
		}
		blk, receipts, err := st.ApplyBlock(signed, at, blockNo, keys["alice"].Address)
		if err != nil {
			panic(err)
		}
		var vrs []vectorReceipt
		for _, r := range receipts {
			vrs = append(vrs, vectorReceipt{Success: r.Success, Code: string(r.Code), Fee: r.Fee})
		}
		h, _ := blk.Hash()
		steps = append(steps, vectorStep{
			Block: blockNo, Time: at, SetRoute: route, Txs: vtx, Receipts: vrs,
			StateRoot: blk.StateRoot, TxRoot: blk.TxRoot, BlockHash: h,
		})
	}

	run(1, 1_700_000_100, nil,
		mk("alice", protocol.TxTransfer, map[string]any{"asset": native, "to": keys["bob"].Address, "amount": uint64(500_000_000)}, native),
		mk("bob", protocol.TxTransfer, map[string]any{"asset": native, "to": keys["alice"].Address, "amount": uint64(100_000_000), "memo": "thanks"}, native),
		mk("carol", protocol.TxBatch, map[string]any{"items": []any{
			map[string]any{"asset": native, "to": keys["alice"].Address, "amount": uint64(1_000_000)},
			map[string]any{"asset": native, "to": keys["bob"].Address, "amount": uint64(2_000_000)},
		}}, native),
	)
	run(2, 1_700_000_200, nil,
		mk("alice", protocol.TxRegisterAsset, map[string]any{"asset": map[string]any{
			"id": usdID, "class": "fiat", "symbol": "USD", "name": "Vector Dollar",
			"decimals": uint64(2), "policy": "capped", "max_supply": uint64(1_000_000_000),
			"issuer": keys["alice"].Address, "registered": uint64(0),
			"meta": map[string]any{"iso4217": "USD"},
		}}, native),
		mk("alice", protocol.TxMint, map[string]any{"asset": usdID, "to": keys["alice"].Address, "amount": uint64(1_000_000)}, native),
		mk("alice", protocol.TxMint, map[string]any{"asset": usdID, "to": keys["bob"].Address, "amount": uint64(100_000)}, native),
	)
	run(3, 1_700_000_300, nil,
		mk("alice", protocol.TxApprove, map[string]any{"spender": keys["bob"].Address, "asset": usdID, "amount": uint64(200_000), "expires_at": uint64(0)}, native),
		mk("bob", protocol.TxTransferFrom, map[string]any{"from": keys["alice"].Address, "to": keys["carol"].Address, "asset": usdID, "amount": uint64(50_000)}, native),
	)
	run(4, 1_700_000_400, nil,
		mk("alice", protocol.TxCreateEscrow, map[string]any{
			"asset": native, "amount": uint64(3_000_000), "beneficiary": keys["bob"].Address,
			"arbiter": keys["carol"].Address, "timeout": uint64(1_800_000_000),
		}, native),
		mk("carol", protocol.TxReleaseEscrow, map[string]any{"id": escrowIDFor(keys["alice"].Address, native, 3_000_000, 1_800_000_000, 5, keys["bob"].Address)}, native),
	)
	run(5, 1_700_000_500, map[string]uint64{usdID: 100_000_000},
		mk("bob", protocol.TxTransfer, map[string]any{"asset": native, "to": keys["carol"].Address, "amount": uint64(1_000)}, usdID),
	)
	// Read actual committed nonces: earlier steps deliberately contain failures.
	for name, kp := range keys {
		account, _ := st.Account(kp.Address)
		nonces[name] = account.Nonce
	}
	intentID := protocol.IntentID(network, keys["bob"].Address, "invoice_42")
	run(6, 1_700_000_600, nil,
		mk("bob", protocol.TxCreateIntent, map[string]any{
			"asset": native, "amount": uint64(5_000_000), "reference": "invoice_42",
			"expires_at": uint64(1_700_001_000), "memo": "invoice 42",
		}, native),
	)
	run(7, 1_700_000_700, nil,
		mk("alice", protocol.TxTransfer, map[string]any{
			"asset": native, "to": keys["bob"].Address, "amount": uint64(5_000_000), "intent": intentID,
		}, native),
	)
	run(8, 1_700_000_800, nil,
		mk("carol", protocol.TxTransfer, map[string]any{
			"asset": native, "to": keys["bob"].Address, "amount": uint64(5_000_000), "intent": intentID,
		}, native),
	)
	payment := mk("alice", protocol.TxTransfer, map[string]any{
		"asset": native, "to": keys["bob"].Address, "amount": uint64(4_000_000),
	}, native)
	paymentHash, err := payment.Hash()
	if err != nil {
		panic(err)
	}
	run(9, 1_700_000_900, nil, payment)
	run(10, 1_700_001_000, nil,
		mk("bob", protocol.TxTransfer, map[string]any{
			"asset": native, "to": keys["alice"].Address, "amount": uint64(1_000_000), "refund_of": paymentHash,
		}, native),
	)
	run(11, 1_700_001_100, nil,
		mk("bob", protocol.TxTransfer, map[string]any{
			"asset": native, "to": keys["alice"].Address, "amount": uint64(3_000_001), "refund_of": paymentHash,
		}, native),
		mk("carol", protocol.TxTransfer, map[string]any{
			"asset": native, "to": keys["alice"].Address, "amount": uint64(1_000), "refund_of": paymentHash,
		}, native),
	)
	// Failed refunds above left the nonce counter ahead; subscription IDs
	// depend on the payer's committed nonce.
	for name, kp := range keys {
		account, _ := st.Account(kp.Address)
		nonces[name] = account.Nonce
	}
	subID := protocol.SubscriptionID(network, keys["alice"].Address, keys["bob"].Address, native, nonces["alice"])
	run(12, 1_700_001_200, nil,
		mk("alice", protocol.TxCreateSub, map[string]any{
			"payee": keys["bob"].Address, "asset": native,
			"amount_per_period": uint64(2_000_000), "period": uint64(3600),
			"total_cap": uint64(5_000_000), "expires_at": uint64(1_700_010_000),
		}, native),
	)
	run(13, 1_700_001_300, nil,
		mk("bob", protocol.TxChargeSub, map[string]any{"id": subID, "amount": uint64(1_000_000)}, native),
		mk("bob", protocol.TxChargeSub, map[string]any{"id": subID, "amount": uint64(1_500_000)}, native),
	)
	for name, kp := range keys {
		account, _ := st.Account(kp.Address)
		nonces[name] = account.Nonce
	}
	run(14, 1_700_004_900, nil,
		mk("bob", protocol.TxChargeSub, map[string]any{"id": subID, "amount": uint64(2_000_000)}, native),
		mk("alice", protocol.TxCancelSub, map[string]any{"id": subID}, native),
		mk("bob", protocol.TxChargeSub, map[string]any{"id": subID, "amount": uint64(1)}, native),
	)
	for name, kp := range keys {
		account, _ := st.Account(kp.Address)
		nonces[name] = account.Nonce
	}
	run(15, 1_700_001_400, map[string]uint64{usdID: 100_000_000},
		mk("bob", protocol.TxTransfer, map[string]any{
			"asset": native, "to": keys["alice"].Address, "amount": uint64(1_000), "max_arce_fee": uint64(1_000),
		}, usdID),
		mk("bob", protocol.TxTransfer, map[string]any{
			"asset": native, "to": keys["alice"].Address, "amount": uint64(1_000), "max_arce_fee": uint64(999),
		}, usdID),
		mk("carol", protocol.TxTransfer, map[string]any{
			"asset": native, "to": keys["alice"].Address, "amount": uint64(1_000), "max_arce_fee": uint64(1_000),
		}, native),
	)
	// Bonding uses native ARCE only. Pin committed nonces before the staking
	// steps because the failed transfers above consumed none.
	for name, kp := range keys {
		account, _ := st.Account(kp.Address)
		nonces[name] = account.Nonce
	}
	run(16, 1_700_001_500, nil,
		mk("alice", protocol.TxBond, map[string]any{"amount": uint64(10_000_000)}, native),
		mk("bob", protocol.TxBond, map[string]any{"amount": uint64(5_000_000)}, native),
		mk("carol", protocol.TxBond, map[string]any{"amount": uint64(2_000_000)}, native),
		mk("carol", protocol.TxDelegate, map[string]any{"delegate": keys["alice"].Address}, native),
	)
	run(17, 1_700_001_600, nil,
		mk("alice", protocol.TxUnbond, map[string]any{"amount": uint64(4_000_000)}, native),
		mk("alice", protocol.TxUnbond, map[string]any{"amount": uint64(7_000_000)}, native),
		mk("bob", protocol.TxDelegate, map[string]any{"delegate": keys["carol"].Address}, native),
		mk("carol", protocol.TxDelegate, map[string]any{"delegate": keys["carol"].Address}, native),
	)
	run(18, 1_700_001_800, nil,
		mk("alice", protocol.TxWithdrawUnbonded, map[string]any{}, native),
		mk("bob", protocol.TxWithdrawUnbonded, map[string]any{}, native),
		mk("carol", protocol.TxDelegate, map[string]any{"delegate": ""}, native),
	)
	// Shielded transitions: shield a note, transfer it privately, then
	// unshield part of the pool. The expected state root covers the note
	// records, owner index, spent and nullifier sets, and the pool reserve, so
	// both implementations must encode the pool identically.
	for name, kp := range keys {
		account, _ := st.Account(kp.Address)
		nonces[name] = account.Nonce
	}
	aliceSeed := sha256.Sum256([]byte("ledger-shielded-alice"))
	aliceSpend, err := shielded.NewSpendKey(aliceSeed[:])
	if err != nil {
		panic(err)
	}
	bobSeed := sha256.Sum256([]byte("ledger-shielded-bob"))
	bobSpend, err := shielded.NewSpendKey(bobSeed[:])
	if err != nil {
		panic(err)
	}
	aliceNote := shielded.Note{
		Asset: native, Amount: 2_000_000,
		Owner: aliceSpend.Owner(), Rcm: [32]byte{1},
	}
	aliceOut, err := shielded.BuildOutput(
		aliceNote, aliceSpend.IncomingKey().Public(), nil, detStream("ledger-shield-output"),
	)
	if err != nil {
		panic(err)
	}
	run(19, 1_700_001_900, nil,
		mk("alice", protocol.TxShield, map[string]any{
			"asset": native, "amount": uint64(2_000_000),
			"outputs": []any{shieldOutputPayload(aliceOut)},
			"net_r":   shielded.NetBlinding(nil, []shielded.Note{aliceNote}),
		}, native),
	)

	bobNote := shielded.Note{
		Asset: native, Amount: 1_200_000,
		Owner: bobSpend.Owner(), Rcm: [32]byte{2},
	}
	bobOut, err := shielded.BuildOutput(
		bobNote, bobSpend.IncomingKey().Public(), nil, detStream("ledger-transfer-bob"),
	)
	if err != nil {
		panic(err)
	}
	changeNote := shielded.Note{
		Asset: native, Amount: 800_000,
		Owner: aliceSpend.Owner(), Rcm: [32]byte{3},
	}
	changeOut, err := shielded.BuildOutput(
		changeNote, aliceSpend.IncomingKey().Public(), nil, detStream("ledger-transfer-change"),
	)
	if err != nil {
		panic(err)
	}
	aliceCM, err := aliceNote.Commitment()
	if err != nil {
		panic(err)
	}
	run(20, 1_700_002_000, nil,
		mk("alice", protocol.TxShieldedTransfer, map[string]any{
			"asset":   native,
			"inputs":  []any{spendInputPayload(aliceSpend, aliceCM, "ledger-transfer-spend")},
			"outputs": []any{shieldOutputPayload(bobOut), shieldOutputPayload(changeOut)},
			"net_r":   shielded.NetBlinding([]shielded.Note{aliceNote}, []shielded.Note{bobNote, changeNote}),
		}, native),
	)

	bobCM, err := bobNote.Commitment()
	if err != nil {
		panic(err)
	}
	run(21, 1_700_002_100, nil,
		mk("bob", protocol.TxUnshield, map[string]any{
			"asset": native, "amount": uint64(1_200_000), "to": keys["carol"].Address,
			"inputs": []any{spendInputPayload(bobSpend, bobCM, "ledger-unshield-spend")},
			"net_r":  shielded.NetBlinding([]shielded.Note{bobNote}, nil),
		}, native),
	)
	// A consensus key rotation. The vector genesis has no validator set, so
	// the ledger refuses it (UNAUTHORIZED) after admission: it still pays its
	// fee, and the payload exercises the wire format in both ledgers.
	oldSeed, newSeed := sha256.Sum256([]byte("ledger-consensus-old")), sha256.Sum256([]byte("ledger-consensus-new"))
	oldKey, newKey := ed25519.NewKeyFromSeed(oldSeed[:]), ed25519.NewKeyFromSeed(newSeed[:])
	oldPub, newPub := []byte(oldKey.Public().(ed25519.PublicKey)), []byte(newKey.Public().(ed25519.PublicKey))
	rotationMsg, err := ledger.RotationMessage(chain, oldPub, newPub)
	if err != nil {
		panic(err)
	}
	run(22, 1_700_002_200, nil,
		mk("carol", protocol.TxRotateConsensusKey, map[string]any{
			"old": oldPub, "new": newPub,
			"old_sig": ed25519.Sign(oldKey, rotationMsg), "new_sig": ed25519.Sign(newKey, rotationMsg),
		}, native),
	)
	return map[string]any{
		"network": network, "chain": chain, "mnemonic": mnemonic,
		"genesis": map[string]any{
			"time": genesis.Time, "params": params, "assets": genesis.Assets,
			"allocations": genesis.Allocations, "pools": genesis.Pools,
		},
		"steps": steps,
	}
}

// shieldOutputPayload is the wire form of one shielded output.
func shieldOutputPayload(o shielded.Output) map[string]any {
	return map[string]any{
		"cm": o.CM[:], "cv": o.CV[:], "owner": o.Owner[:],
		"d": o.D, "proof": o.Proof, "enc": o.Enc,
	}
}

// spendInputPayload is the wire form of one spent note.
func spendInputPayload(k *shielded.SpendKey, cm shielded.Point, prefix string) map[string]any {
	nf := k.Nullifier(cm)
	proof, err := k.SignSpend(cm, detStream(prefix))
	if err != nil {
		panic(err)
	}
	return map[string]any{"cm": cm[:], "nf": nf[:], "proof": proof}
}

// escrowIDFor mirrors the ledger derivation for the vector.
func escrowIDFor(signer, asset string, amount, timeout, nonce uint64, beneficiary string) string {
	body, _ := protocol.Encode(map[string]any{
		"dom": "arne-escrow-v1", "signer": signer, "nonce": nonce,
		"asset": asset, "amount": amount, "timeout": timeout, "beneficiary": beneficiary,
	})
	sum := protocol.HashHex(body)
	return "esc_" + sum[:32]
}

// detStream returns SHA-256(prefix || counter) so Go and Python draw the same
// randomness for range proofs and sealed notes.
func detStream(prefix string) io.Reader {
	var buf bytes.Buffer
	var ctr [8]byte
	for i := uint64(0); buf.Len() < 128*1024; i++ {
		binary.BigEndian.PutUint64(ctr[:], i)
		h := sha256.New()
		h.Write([]byte(prefix))
		h.Write(ctr[:])
		buf.Write(h.Sum(nil))
	}
	return &buf
}

func shieldedVectors() map[string]any {
	ownerSeed := sha256.Sum256([]byte("shielded-owner-1"))
	spend, err := shielded.NewSpendKey(ownerSeed[:])
	if err != nil {
		panic(err)
	}
	otherSeed := sha256.Sum256([]byte("shielded-owner-2"))
	other, err := shielded.NewSpendKey(otherSeed[:])
	if err != nil {
		panic(err)
	}
	auditorSeed := sha256.Sum256([]byte("shielded-auditor-1"))
	auditor, err := shielded.NewAuditorKey(auditorSeed[:])
	if err != nil {
		panic(err)
	}
	notes := []shielded.Note{
		{Asset: "arce:mainnet", Amount: 0, Owner: spend.Owner(), Rcm: [32]byte{1}},
		{Asset: "arce:mainnet", Amount: 1_000_000, Owner: spend.Owner(), Rcm: [32]byte{2}},
		{Asset: "usdc:mainnet", Amount: 2_500_000, Owner: spend.Owner(), Rcm: [32]byte{3}},
	}
	commitments := make([]shielded.Point, len(notes))
	noteOut := make([]any, len(notes))
	for i, n := range notes {
		cm, err := n.Commitment()
		if err != nil {
			panic(err)
		}
		commitments[i] = cm
		noteOut[i] = map[string]any{
			"asset": n.Asset, "amount": n.Amount,
			"owner": n.Owner.String(), "rcm": hex.EncodeToString(n.Rcm[:]),
			"commitment": cm.String(),
		}
	}

	values := make([]any, 0, 3)
	for _, amount := range []uint64{0, 1_000_000, math.MaxUint64} {
		prefix := fmt.Sprintf("arne-shielded-range-%d", amount)
		v, err := shielded.CommitValue(amount, detStream(prefix))
		if err != nil {
			panic(err)
		}
		if err := shielded.VerifyValue(v); err != nil {
			panic(err)
		}
		values = append(values, map[string]any{
			"amount": amount, "rng": prefix,
			"commitment": hex.EncodeToString(v.Commitment),
			"proof":      hex.EncodeToString(v.Proof),
			"blinding":   hex.EncodeToString(v.Blinding),
		})
	}

	bindings := make([]any, 0, 2)
	for i := 0; i < 2; i++ {
		prefix := fmt.Sprintf("arne-shielded-bind-%d", i)
		v, err := notes[i].ValueCommitment(detStream(prefix))
		if err != nil {
			panic(err)
		}
		cv, err := shielded.ParsePoint(v.Commitment)
		if err != nil {
			panic(err)
		}
		d, err := notes[i].BlindingDifference(v)
		if err != nil {
			panic(err)
		}
		if err := shielded.VerifyBinding(commitments[i], cv, notes[i].Asset, notes[i].Owner, d); err != nil {
			panic(err)
		}
		bindings = append(bindings, map[string]any{
			"index": i, "rng": prefix, "cv": cv.String(),
			"proof": hex.EncodeToString(v.Proof), "d": hex.EncodeToString(d),
			"blinding": hex.EncodeToString(v.Blinding),
		})
	}

	nullifiers := make([]any, 0, 2)
	proofs := make([]any, 0, 2)
	for i := 0; i < 2; i++ {
		nf := spend.Nullifier(commitments[i])
		nullifiers = append(nullifiers, map[string]any{
			"commitment": commitments[i].String(), "nullifier": nf.String(),
			"base": shielded.NullifierBase(commitments[i]).String(),
		})
		prefix := fmt.Sprintf("arne-shielded-spend-%d", i)
		proof, err := spend.SignSpend(commitments[i], detStream(prefix))
		if err != nil {
			panic(err)
		}
		if err := shielded.VerifyNullifierProof(spend.Owner(), commitments[i], nf, proof); err != nil {
			panic(err)
		}
		proofs = append(proofs, map[string]any{
			"commitment": commitments[i].String(), "rng": prefix,
			"proof": hex.EncodeToString(proof),
		})
	}

	const sealPrefix = "arne-shielded-seal-1"
	envelope, err := shielded.SealNote(notes[1], spend.IncomingKey().Public(), auditor.Public(), detStream(sealPrefix))
	if err != nil {
		panic(err)
	}

	outputs := make([]shielded.Output, 2)
	outputOut := make([]any, 2)
	for i := 0; i < 2; i++ {
		prefix := fmt.Sprintf("arne-shielded-output-%d", i)
		outputs[i], err = shielded.BuildOutput(notes[i], spend.IncomingKey().Public(), auditor.Public(), detStream(prefix))
		if err != nil {
			panic(err)
		}
		outputOut[i] = map[string]any{
			"index": i, "rng": prefix,
			"cm": outputs[i].CM.String(), "cv": outputs[i].CV.String(),
			"owner": outputs[i].Owner.String(), "d": hex.EncodeToString(outputs[i].D),
			"proof": hex.EncodeToString(outputs[i].Proof),
			"enc":   hex.EncodeToString(outputs[i].Enc),
		}
	}

	pool := shielded.NewPool(smt.New())
	for _, c := range shielded.GenesisCircuits() {
		if err := pool.InstallCircuit(c); err != nil {
			panic(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := pool.Insert(notes[i].Asset, outputs[i]); err != nil {
			panic(err)
		}
	}
	nf0 := spend.Nullifier(commitments[0])
	proof0, err := spend.SignSpend(commitments[0], detStream("arne-shielded-spend-0"))
	if err != nil {
		panic(err)
	}
	spendCases := []any{}
	if _, err := pool.Spend(notes[0].Asset, commitments[0], nf0, proof0); err != nil {
		panic(err)
	}
	spendCases = append(spendCases, map[string]any{"case": "first", "result": "ok"})
	if _, err := pool.Spend(notes[0].Asset, commitments[0], nf0, proof0); err != nil {
		spendCases = append(spendCases, map[string]any{"case": "replay", "error": "DOUBLE_USE"})
	} else {
		panic("replay accepted")
	}
	nf1 := spend.Nullifier(commitments[1])
	if _, err := pool.Spend("usdc:mainnet", commitments[1], nf1, proof0); err != nil {
		spendCases = append(spendCases, map[string]any{"case": "cross_asset", "error": "FORGED"})
	} else {
		panic("cross-asset spend accepted")
	}
	forged, err := other.SignSpend(commitments[1], detStream("arne-shielded-spend-1"))
	if err != nil {
		panic(err)
	}
	if _, err := pool.Spend(notes[1].Asset, commitments[1], nf1, forged); err != nil {
		spendCases = append(spendCases, map[string]any{"case": "forged", "error": "FORGED"})
	} else {
		panic("forged spend accepted")
	}

	// Threshold proofs over notes 0 and 1 (0 + 1,000,000 units of one asset,
	// one owner). The prover is deterministic for a given stream, so Python
	// must reproduce the bytes.
	thresholdCVs := make([]any, 2)
	cvPoints := make([]shielded.Point, 2)
	for i := range cvPoints {
		v, err := notes[i].ValueCommitment(detStream("arne-threshold-cv"))
		if err != nil {
			panic(err)
		}
		if cvPoints[i], err = shielded.ParsePoint(v.Commitment); err != nil {
			panic(err)
		}
		thresholdCVs[i] = cvPoints[i].String()
	}
	thresholds := make([]any, 0, 4)
	for i, claim := range []shielded.ThresholdClaim{
		{Network: "arne:mainnet", Direction: shielded.AtLeast, Bound: 1_000_000, Context: []byte("audit:vector:equal")},
		{Network: "arne:mainnet", Direction: shielded.AtLeast, Bound: 250_000, Context: []byte("audit:vector:above")},
		{Network: "arne:mainnet", Direction: shielded.AtMost, Bound: 1_000_000, Context: []byte("audit:vector:equal")},
		{Network: "arne:mainnet", Direction: shielded.AtMost, Bound: 5_000_000, Context: []byte("audit:vector:below")},
	} {
		prefix := fmt.Sprintf("arne-threshold-%d", i)
		proof, err := shielded.ProveThreshold(spend, notes[:2], claim, detStream(prefix))
		if err != nil {
			panic(err)
		}
		if err := shielded.VerifyThreshold(cvPoints, spend.Owner(), claim, proof); err != nil {
			panic(err)
		}
		thresholds = append(thresholds, map[string]any{
			"notes": []any{0, 1}, "cvs": thresholdCVs, "network": claim.Network,
			"direction": claim.Direction, "bound": claim.Bound,
			"context": string(claim.Context), "rng": prefix, "proof": hex.EncodeToString(proof),
		})
	}

	h, asset, owner := shielded.Generators()
	return map[string]any{
		"thresholds":   thresholds,
		"owner_seed":   hex.EncodeToString(ownerSeed[:]),
		"other_seed":   hex.EncodeToString(otherSeed[:]),
		"auditor_seed": hex.EncodeToString(auditorSeed[:]),
		"version":      shielded.Version,
		"range_bits":   shielded.RangeBits,
		"generators": map[string]any{
			"h": hex.EncodeToString(h), "asset": hex.EncodeToString(asset), "owner": hex.EncodeToString(owner),
		},
		"notes":        noteOut,
		"values":       values,
		"bindings":     bindings,
		"nullifiers":   nullifiers,
		"spend_proofs": proofs,
		"recipient":    hex.EncodeToString(spend.IncomingKey().Public()),
		"auditor":      hex.EncodeToString(auditor.Public()),
		"sealed":       map[string]any{"rng": sealPrefix, "envelope": hex.EncodeToString(envelope)},
		"outputs":      outputOut,
		"balance": map[string]any{
			"shield": map[string]any{
				"public_in": notes[0].Amount + notes[1].Amount, "inputs": []any{},
				"outputs": []any{0, 1}, "net_r": hex.EncodeToString(shielded.NetBlinding(nil, notes[:2])),
			},
			"unshield": map[string]any{
				"public_out": notes[1].Amount, "inputs": []any{1},
				"outputs": []any{}, "net_r": hex.EncodeToString(shielded.NetBlinding(notes[1:2], nil)),
			},
		},
		"pool": map[string]any{
			"inserts": []any{
				map[string]any{"asset": notes[0].Asset, "index": 0},
				map[string]any{"asset": notes[1].Asset, "index": 1},
			},
			"spends": spendCases,
		},
	}
}
