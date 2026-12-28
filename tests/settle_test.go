package tests

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/connector/assetmap"
	"github.com/anorebel/coin/internal/connector/limits"
	"github.com/anorebel/coin/internal/connector/settle"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/sdk/go/arne"
)

// ledgerNode is a Node that settles straight into a ledger state, so the test
// proves the connector's signed transaction is accepted by the real rules.
type ledgerNode struct {
	state *ledger.State
	now   uint64
}

func (n *ledgerNode) Account(_ context.Context, address string) (arne.Account, error) {
	info, exists := n.state.Account(address)
	return arne.Account{Address: address, Exists: exists, Nonce: info.Nonce}, nil
}

func (n *ledgerNode) SubmitTx(_ context.Context, tx arne.Tx) (string, error) {
	receipt := n.state.ApplyTx(tx, n.now, 1)
	if !receipt.Success {
		return "", &settleError{code: string(receipt.Code), message: receipt.Error}
	}
	return receipt.Hash, nil
}

func (n *ledgerNode) Receipt(context.Context, string) (arne.Receipt, error) {
	return arne.Receipt{Success: true}, nil
}

func (n *ledgerNode) Transfer(_ context.Context, hash string) (arne.TransferDetail, error) {
	if _, ok, err := n.state.Transfer(hash); err != nil || !ok {
		return arne.TransferDetail{}, &arne.Error{Status: 404, Code: "TRANSFER_NOT_FOUND"}
	}
	return arne.TransferDetail{Hash: hash}, nil
}

type settleError struct{ code, message string }

func (e *settleError) Error() string { return e.code + ": " + e.message }

// TestConnectorSettlesISO20022Payment proves the connector path end to end:
// a pacs.008 document becomes a signed transfer that the ledger accepts, and
// the creditor's balance moves by the converted amount.
func TestConnectorSettlesISO20022Payment(t *testing.T) {
	const network = "arne:devnet"
	now := uint64(1_700_000_100)
	connector, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	faucet, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	creditor, _, err := protocol.NewKeyPair(network)
	if err != nil {
		t.Fatal(err)
	}
	native := protocol.NativeAsset(network)
	genesis := node.DevnetGenesis(network, 1_700_000_000, connector, faucet)
	// The connector needs more float than the devnet funder's 1000 ARCE.
	genesis.Allocations = append(genesis.Allocations,
		ledger.Allocation{Address: connector.Address, Asset: native, Amount: 10_000 * 100_000_000})
	state, err := ledger.NewGenesis(genesis)
	if err != nil {
		t.Fatal(err)
	}
	assets, err := assetmap.New(1, []assetmap.Mapping{{
		External:  assetmap.External{Rail: assetmap.Fiat, Scheme: "iso4217", Code: "TZS"},
		Canonical: native, Decimals: 8, Since: 1_700_000_000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	book := limits.New()
	if _, err := book.Govern(limits.Policy{
		Asset: protocol.NativeAsset(network), MaxExposure: 1_000_000_000_000,
		MaxCounterpartyExposure: 1_000_000_000_000, MaxTransfer: 1_000_000_000_000,
		RateCount: 10, RateWindow: 60,
	}, "ops", "initial", 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../spec/vectors/iso20022/pacs008.xml")
	if err != nil {
		t.Fatal(err)
	}
	pipeline := &settle.Pipeline{
		Assets: assets, Limits: book,
		Wallet: &arne.Wallet{KeyPair: connector},
		Node:   &ledgerNode{state: state, now: now},
		Accounts: settle.Static{
			"DE89370400440532013001": creditor.Address,
		},
		Now: func() time.Time { return time.Unix(int64(now), 0) },
	}
	result, err := pipeline.Settle(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	// TZS 1500.50 at 8 decimals is 150050000000 base units.
	if result.Amount != 150_050_000_000 {
		t.Fatalf("amount = %d", result.Amount)
	}
	if got := state.Balance(creditor.Address, protocol.NativeAsset(network)); got != 150_050_000_000 {
		t.Fatalf("creditor balance = %d", got)
	}
	if err := state.CheckAll(); err != nil {
		t.Fatal(err)
	}
}
