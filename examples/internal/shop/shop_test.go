package shop

import (
	"fmt"
	"testing"

	"github.com/anorebel/coin/examples/internal/stage"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/sdk/go/arne"
)

// Anyone can create a subscription that names the shop as payee.
func TestOnlyTheShoppersDollarPlanIsBooked(t *testing.T) {
	wallet := func() *arne.Wallet {
		w, _, err := arne.NewWallet(stage.Network)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	a := &app{Stage: &stage.Stage{}, shop: wallet(), shopper: wallet()}
	book := func(kind string, change map[string]string) {
		attrs := map[string]string{
			"id": "real", "payer": a.shopper.Address, "payee": a.shop.Address, "asset": stage.Dollars,
			"amount_per_period": fmt.Sprint(box), "period": fmt.Sprint(month), "amount": fmt.Sprint(box),
		}
		for k, v := range change {
			attrs[k] = v
		}
		a.Book(arne.Receipt{Success: true, Events: []ledger.Event{{Type: kind, Attrs: attrs}}}, "")
	}
	for field, value := range map[string]string{
		"payer": a.shop.Address, "asset": arne.NativeAsset(stage.Network), "amount_per_period": "1", "period": "1",
	} {
		if book("subscription_created", map[string]string{field: value}); a.plan != "" {
			t.Fatalf("accepted a plan with another %s", field)
		}
	}
	if book("subscription_created", nil); a.plan != "real" {
		t.Fatal("refused the shopper's plan")
	}
	book("subscription_charged", map[string]string{"asset": arne.NativeAsset(stage.Network)})
	if a.charged != 0 {
		t.Fatal("booked another asset as dollars")
	}
	if book("subscription_charged", nil); a.charged != box {
		t.Fatalf("booked %d", a.charged)
	}
}
