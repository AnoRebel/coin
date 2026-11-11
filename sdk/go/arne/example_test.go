package arne_test

import (
	"context"
	"fmt"

	arne "github.com/anorebel/coin/sdk/go/arne"
)

// ExampleClient shows the documented Go quickstart. The integration test
// TestQuickstart runs the same flow against a devnet, so this stays compilable
// and honest.
func ExampleClient() {
	ctx := context.Background()
	client := arne.New("http://127.0.0.1:8080")

	payer, mnemonic, err := arne.NewWallet("arne:devnet")
	if err != nil {
		panic(err)
	}
	fmt.Println("back up this mnemonic:", mnemonic)

	payee, _, err := arne.NewWallet("arne:devnet")
	if err != nil {
		panic(err)
	}

	native := arne.NativeAsset("arne:devnet")
	hash, err := payer.Send(ctx, client, arne.TxTransfer, arne.Payment{
		To: payee.Address, Asset: native, Amount: 1_250_000_000,
	}.Payload())
	if err != nil {
		panic(err)
	}
	receipt, err := client.WaitReceipt(ctx, hash)
	if err != nil {
		panic(err)
	}
	fmt.Println("payment succeeded:", receipt.Success)
}
