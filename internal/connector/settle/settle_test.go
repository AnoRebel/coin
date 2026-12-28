package settle

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/connector/assetmap"
	"github.com/anorebel/coin/internal/connector/limits"
	"github.com/anorebel/coin/sdk/go/arne"
)

const mnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"

// fakeNode records submissions instead of talking to a node.
type fakeNode struct {
	nonce     uint64
	time      uint64 // of the latest block
	submitted []arne.Tx
	err       error
	receipts  map[string]arne.Receipt
}

func (f *fakeNode) Account(context.Context, string) (arne.Account, error) {
	return arne.Account{Address: "connector", Exists: true, Nonce: f.nonce}, nil
}

func (f *fakeNode) SubmitTx(_ context.Context, tx arne.Tx) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.submitted = append(f.submitted, tx)
	return "hash-1", nil
}

func (f *fakeNode) Receipt(_ context.Context, hash string) (arne.Receipt, error) {
	if r, ok := f.receipts[hash]; ok {
		return r, nil
	}
	return arne.Receipt{}, &arne.Error{Status: 404, Code: "NOT_FOUND"}
}

func (f *fakeNode) Transfer(_ context.Context, hash string) (arne.TransferDetail, error) {
	if r, ok := f.receipts[hash]; ok && r.Success {
		for _, tx := range f.submitted {
			if h, err := tx.Hash(); err == nil && h == hash {
				to, _ := tx.Payload["to"].(string)
				asset, _ := tx.Payload["asset"].(string)
				amount, _ := tx.Payload["amount"].(uint64)
				return arne.TransferDetail{Hash: hash, Transfer: arne.Transfer{To: to, Asset: asset, Amount: amount}}, nil
			}
		}
	}
	return arne.TransferDetail{}, &arne.Error{Status: 404, Code: "TRANSFER_NOT_FOUND", Chain: "arne-devnet-1", BlockTime: f.time}
}

func pacs008(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../../spec/vectors/iso20022/pacs008.xml")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func pipeline(t *testing.T, node Node) (*Pipeline, *limits.Book) {
	t.Helper()
	assets, err := assetmap.New(1, []assetmap.Mapping{{
		External:  assetmap.External{Rail: assetmap.Fiat, Scheme: "iso4217", Code: "TZS"},
		Canonical: "tzs:devnet", Decimals: 2, Since: 1_700_000_000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	book := limits.New()
	if _, err := book.Govern(limits.Policy{
		Asset: "tzs:devnet", MaxExposure: 1_000_000, MaxCounterpartyExposure: 1_000_000,
		MaxTransfer: 1_000_000, RateCount: 10, RateWindow: 60,
	}, "ops", "initial limits", 1_700_000_000); err != nil {
		t.Fatal(err)
	}
	wallet, err := arne.WalletFromMnemonic(mnemonic, "", "arne:devnet", 0)
	if err != nil {
		t.Fatal(err)
	}
	return &Pipeline{
		Assets: assets, Limits: book, Wallet: wallet, Node: node,
		Accounts: Static{"DE89370400440532013001": "arce-devnet1q8t23v9987ns9qmtrxqxs4cqqsqjll0pz5n0e0dx"},
		Now:      func() time.Time { return time.Unix(1_700_000_100, 0) },
	}, book
}

func TestBaseUnits(t *testing.T) {
	for _, c := range []struct {
		value    string
		decimals uint8
		want     uint64
		ok       bool
	}{
		{"1", 0, 1, true},
		{"1.00", 2, 100, true},
		{"1500.50", 2, 150050, true},
		{"0.5", 2, 50, true},
		{"12.340", 2, 1234, true},
		{"1", 8, 100_000_000, true},
		{"12.345", 2, 0, false},
		{"", 2, 0, false},
		{"-1", 2, 0, false},
		{"1.2.3", 2, 0, false},
		{"18446744073709551616", 0, 0, false},
		{"1", 19, 0, false},
	} {
		got, err := BaseUnits(c.value, c.decimals)
		if (err == nil) != c.ok {
			t.Fatalf("BaseUnits(%q, %d) error = %v", c.value, c.decimals, err)
		}
		if c.ok && got != c.want {
			t.Fatalf("BaseUnits(%q, %d) = %d, want %d", c.value, c.decimals, got, c.want)
		}
	}
}

func TestSettlePaysCreditor(t *testing.T) {
	node := &fakeNode{nonce: 7}
	p, book := pipeline(t, node)
	result, err := p.Settle(context.Background(), pacs008(t))
	if err != nil {
		t.Fatal(err)
	}
	if result.Asset != "tzs:devnet" || result.Amount != 150_050 {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Hash) != 64 || result.EndToEndID != "ARNE-E2E-0001" {
		t.Fatalf("result = %+v", result)
	}
	if len(node.submitted) != 1 {
		t.Fatalf("submitted %d transactions", len(node.submitted))
	}
	tx := node.submitted[0]
	if tx.Type != arne.TxTransfer || tx.Nonce != 7 || tx.Signer != p.Wallet.Address {
		t.Fatalf("tx = %+v", tx)
	}
	if tx.Payload["to"] != result.To || tx.Payload["amount"] != uint64(150_050) {
		t.Fatalf("payload = %+v", tx.Payload)
	}
	if tx.Payload["memo"] != "ARNE-E2E-0001" {
		t.Fatalf("memo = %v", tx.Payload["memo"])
	}
	if book.Exposure("tzs:devnet") != 150_050 {
		t.Fatalf("exposure = %d", book.Exposure("tzs:devnet"))
	}
	if _, ok := book.Reservation(result.Reservation); !ok {
		t.Fatal("reservation missing")
	}
}

func TestSettleRejectsUnknownCurrency(t *testing.T) {
	node := &fakeNode{}
	p, _ := pipeline(t, node)
	p.Assets, _ = assetmap.New(1, []assetmap.Mapping{{
		External:  assetmap.External{Rail: assetmap.Fiat, Scheme: "iso4217", Code: "EUR"},
		Canonical: "eur:devnet", Decimals: 2, Since: 1,
	}})
	if _, err := p.Settle(context.Background(), pacs008(t)); err == nil {
		t.Fatal("unknown currency accepted")
	}
	if len(node.submitted) != 0 {
		t.Fatal("submitted a transaction")
	}
}

func TestSettleRejectsOverLimit(t *testing.T) {
	node := &fakeNode{}
	p, book := pipeline(t, node)
	if _, err := book.Govern(limits.Policy{
		Asset: "tzs:devnet", MaxExposure: 100, MaxCounterpartyExposure: 100,
		MaxTransfer: 100, RateCount: 10, RateWindow: 60,
	}, "ops", "tighten", 1_700_000_050); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, limits.ErrTransfer) {
		t.Fatalf("err = %v", err)
	}
	if len(node.submitted) != 0 {
		t.Fatal("submitted a transaction")
	}
}

func TestSettleRejectsUnresolvedAccount(t *testing.T) {
	node := &fakeNode{}
	p, book := pipeline(t, node)
	p.Accounts = Static{}
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("err = %v", err)
	}
	if book.Exposure("tzs:devnet") != 0 {
		t.Fatal("exposure held for an unresolved account")
	}
}

func TestSettleReleasesOnlyWhenRefused(t *testing.T) {
	down, held := pipeline(t, &fakeNode{err: errors.New("node down")})
	if _, err := down.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatalf("lost submit: %v", err)
	}
	if held.Exposure("tzs:devnet") == 0 {
		t.Fatal("exposure released for a payment that may have moved")
	}
	node := &fakeNode{err: &arne.Error{Status: 400, Code: "FEE_TOO_LOW"}}
	p, book := pipeline(t, node)
	if _, err := p.Settle(context.Background(), pacs008(t)); err == nil {
		t.Fatal("submit failure reported as success")
	}
	if book.Exposure("tzs:devnet") != 0 {
		t.Fatalf("exposure = %d after failed submit", book.Exposure("tzs:devnet"))
	}
}

func TestSettleSavesBeforeSubmitting(t *testing.T) {
	node := &fakeNode{}
	p, book := pipeline(t, node)
	var saved []uint64
	p.Save = func(b *limits.Book) error {
		saved = append(saved, b.Exposure("tzs:devnet"))
		if len(node.submitted) != 0 {
			t.Fatal("saved after the transaction went out")
		}
		return nil
	}
	if _, err := p.Settle(context.Background(), pacs008(t)); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0] != book.Exposure("tzs:devnet") || saved[0] == 0 {
		t.Fatalf("saved = %v", saved)
	}
}

func TestSettleRefusesWhenSaveFails(t *testing.T) {
	node := &fakeNode{}
	p, book := pipeline(t, node)
	p.Save = func(*limits.Book) error { return errors.New("disk full") }
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatalf("paid without a durable reservation, or gave the message up: %v", err)
	}
	if len(node.submitted) != 0 || book.Exposure("tzs:devnet") != 0 {
		t.Fatalf("submitted %d, exposure %d", len(node.submitted), book.Exposure("tzs:devnet"))
	}
}
