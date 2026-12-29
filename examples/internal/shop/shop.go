// Package shop is an online shop: a checkout, a refund, and a subscription.
package shop

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anorebel/coin/examples/internal/stage"
	"github.com/anorebel/coin/sdk/go/arne"
)

//go:embed scene.html
var page string

// Scene is the shop story.
var Scene = stage.Scene{
	ID: "shop", Title: "An online shop",
	Summary: "Order coffee, pay by link or QR code, return a broken grinder, and subscribe to a monthly box. You play the shopper and the shop, and see what stops a second payment or an extra charge.",
	Page:    page, New: func(s *stage.Stage) stage.Play { return &app{Stage: s} },
}

const (
	reference = "order-1001"
	basket    = 42_50 // beans 24.50 and a grinder 18.00
	savings   = 200_00
	box       = 15_00
	boxCap    = 45_00
	month     = 20 // seconds: a month passes quickly here
)

// order is the shop's record of a sale.
type order struct {
	Reference string `json:"reference"`
	Cents     uint64 `json:"cents"`
	Intent    string `json:"intent"`
	Link      string `json:"link"`
	QR        string `json:"qr"` // a data: address
	Payment   string `json:"payment,omitempty"`
	Returned  uint64 `json:"returned"`
}

// app is the shop's system and the shopper's phone. They share a program here,
// but each uses only its own wallet and what the network says.
type app struct {
	*stage.Stage
	shop, shopper *arne.Wallet

	mu      sync.Mutex // guards everything below
	order   *order
	plan    string // the subscription's ID
	charged uint64 // subscription money, by the shop's own books
}

func (a *app) Routes(mux *http.ServeMux) {
	for name, do := range map[string]func(context.Context) error{
		"order": a.checkout, "pay": a.pay, "subscribe": a.subscribe, "charge": a.charge, "cancel": a.cancel,
	} {
		stage.Action(mux, "api/"+name, func(ctx context.Context, _ struct{}) (any, error) { return nil, do(ctx) })
	}
	stage.Action(mux, "api/refund", func(ctx context.Context, in struct{ Amount string }) (any, error) {
		return nil, a.refund(ctx, in.Amount)
	})
}

func (a *app) SetUp(ctx context.Context) error {
	wallets, err := a.Wallets(ctx, 2)
	if err != nil {
		return err
	}
	a.shop, a.shopper = wallets[0], wallets[1]
	if _, err := a.Issue(ctx, a.shopper, savings); err != nil {
		return err
	}
	a.Note(stage.Entry{
		Who: "Setup", Title: "The shopper has " + stage.Money(savings),
		Text: "Baraka and the shop each made a wallet. The bank issued digital dollars to Baraka against a deposit.",
		CLI:  "arned wallet new",
	})
	return nil
}

// checkout is the shop turning a basket into a payment request.
func (a *app) checkout(ctx context.Context) error {
	defer a.Act()()
	if a.sale() != nil {
		return errors.New("the order has been placed already")
	}
	receipt, err := a.Do(ctx, a.shop, arne.TxCreateIntent, arne.IntentCreate{
		Reference: reference, Asset: stage.Dollars, Amount: basket, Memo: "Coffee beans and a hand grinder",
		ExpiresAt: uint64(time.Now().Add(time.Hour).Unix()),
	}.Payload())
	if err != nil {
		return err
	}
	o := &order{Reference: reference, Cents: basket}
	for _, e := range receipt.Events {
		if e.Type == "intent_created" {
			o.Intent = e.Attrs["id"]
		}
	}
	picture := filepath.Join(a.Dir, "order.png")
	if o.Link, err = a.CLI(ctx, "intent", "link", "--id", o.Intent, "--qr", picture); err != nil {
		return err
	}
	o.Link, _, _ = strings.Cut(strings.TrimSpace(o.Link), "\n")
	png, err := os.ReadFile(picture)
	if err != nil {
		return err
	}
	o.QR = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	a.mu.Lock()
	a.order = o
	a.mu.Unlock()
	a.Note(stage.Entry{
		Who: "Kahawa House, the shop", Title: "Asked for " + stage.Money(basket) + " for " + reference,
		Text: "The shop signed a payment request. It fixes who is paid, how much, and for which order, and it runs out in an hour. The link and the QR code carry the same request.",
		CLI:  "arned intent create --mnemonic \"$SHOP_MNEMONIC\" --asset usd:devnet --amount " + stage.Plain(basket) + " --reference " + reference + " --wait\narned intent link --id " + o.Intent + " --qr order.png",
		Wire: receipt,
	})
	return nil
}

// pay is the shopper's phone. It reads the request from the network, so a changed
// link cannot change what is paid.
func (a *app) pay(ctx context.Context) error {
	defer a.Act()()
	o := a.sale()
	if o == nil {
		return errors.New("there is no order to pay")
	}
	request, err := a.Node.Intent(ctx, o.Intent)
	if err != nil {
		return err
	}
	return a.Attempt(ctx, a.shopper, arne.TxTransfer, arne.Payment{
		To: request.Payee, Asset: request.Asset, Amount: request.Amount, Intent: request.ID,
	}.Payload(), "pay", stage.Entry{
		Who: "Baraka, shopper", Title: "Paid " + stage.Money(request.Amount) + " for " + request.Reference,
		Text: "The phone read the request from the network and signed exactly that payment.",
		CLI:  "arned pay --mnemonic \"$SHOPPER_MNEMONIC\" --intent " + o.Intent + " --yes --wait",
	}, "The request is already paid, so the network will not take a second payment for it. Pressing the button twice, or opening the link on another phone, cannot charge Baraka again.")
}

// refund is the shop returning part of the payment.
func (a *app) refund(ctx context.Context, amount string) error {
	defer a.Act()()
	o := a.sale()
	if o == nil || o.Payment == "" {
		return errors.New("the order has not been paid")
	}
	cents, err := stage.Cents(amount)
	if err != nil {
		return err
	}
	return a.Attempt(ctx, a.shop, arne.TxTransfer, arne.Payment{
		To: a.shopper.Address, Asset: stage.Dollars, Amount: cents, RefundOf: o.Payment,
	}.Payload(), "refund", stage.Entry{
		Who: "Kahawa House, the shop", Title: "Refunded " + stage.Money(cents),
		Text: "The grinder arrived broken. The refund names the payment it belongs to, so both sides can match it to the order.",
		CLI:  "arned pay --mnemonic \"$SHOP_MNEMONIC\" --refund-of " + o.Payment + " --amount " + stage.Plain(cents) + " --wait",
	}, "Refunds for one payment can never add up to more than was paid. A typing mistake cannot empty the till.")
}

// subscribe is the shopper allowing the shop to charge every month, up to a limit.
func (a *app) subscribe(ctx context.Context) error {
	defer a.Act()()
	if a.subscription() != "" {
		return errors.New("there is a subscription already")
	}
	return a.Attempt(ctx, a.shopper, arne.TxCreateSub, arne.SubscriptionCreate{
		Payee: a.shop.Address, Asset: stage.Dollars, AmountPerPeriod: box, Period: month, TotalCap: boxCap,
	}.Payload(), "subscribe", stage.Entry{
		Who: "Baraka, shopper", Title: "Subscribed to the coffee box",
		Text: fmt.Sprintf("Baraka signed a permission: this shop may take up to %s a month, and %s in all. No money has moved yet. A month lasts %d seconds here.", stage.Money(box), stage.Money(boxCap), month),
		CLI:  "arned subscription create --mnemonic \"$SHOPPER_MNEMONIC\" --payee " + a.shop.Address + " --asset usd:devnet --amount-per-period " + stage.Plain(box) + " --period 2592000 --total-cap " + stage.Plain(boxCap) + " --wait",
	}, "")
}

// charge is the shop taking this month's money. Nothing charges by itself.
func (a *app) charge(ctx context.Context) error {
	defer a.Act()()
	id := a.subscription()
	if id == "" {
		return errors.New("there is no subscription")
	}
	return a.Attempt(ctx, a.shop, arne.TxChargeSub, arne.SubscriptionCharge{ID: id, Amount: box}.Payload(), "charge", stage.Entry{
		Who: "Kahawa House, the shop", Title: "Charged " + stage.Money(box) + " for this month's box",
		Text: "The shop signs each charge. Baraka's phone can be switched off.",
		CLI:  "arned subscription charge --mnemonic \"$SHOP_MNEMONIC\" --id " + id + " --wait",
	}, "The network checks every charge against what Baraka signed. The shop cannot take more, whatever its own system says.")
}

func (a *app) cancel(ctx context.Context) error {
	defer a.Act()()
	id := a.subscription()
	if id == "" {
		return errors.New("there is no subscription")
	}
	return a.Attempt(ctx, a.shopper, arne.TxCancelSub, arne.SubscriptionCancel{ID: id}.Payload(), "cancel", stage.Entry{
		Who: "Baraka, shopper", Title: "Cancelled the subscription",
		Text: "Baraka does not have to ask the shop. The network stops accepting charges at once.",
		CLI:  "arned subscription cancel --mnemonic \"$SHOPPER_MNEMONIC\" --id " + id + " --wait",
	}, "")
}

// Book is the shop's back office. It reads what happened from the result itself,
// so it does not matter which wallet or program made the payment.
func (a *app) Book(receipt arne.Receipt, how string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !receipt.Success {
		return
	}
	for _, e := range receipt.Events {
		cents, _ := strconv.ParseUint(e.Attrs["amount"], 10, 64)
		title, text := "", ""
		switch {
		case e.Type == "intent_paid" && a.order != nil && e.Attrs["id"] == a.order.Intent:
			a.order.Payment = receipt.Hash
			title, text = reference+" is paid", "The result names the order, so the shop can send the coffee. Nobody has to read bank statements."
		case e.Type == "refund" && a.order != nil && e.Attrs["refund_of"] == a.order.Payment:
			a.order.Returned += cents
			title, text = stage.Money(cents)+" went back to Baraka", "The shop's books and the network agree on what was kept."
		// Anyone can name the shop as payee, in any asset: check who pays, and the terms.
		case e.Type == "subscription_created" && e.Attrs["payee"] == a.shop.Address &&
			e.Attrs["payer"] == a.shopper.Address && e.Attrs["asset"] == stage.Dollars &&
			e.Attrs["amount_per_period"] == fmt.Sprint(box) && e.Attrs["period"] == fmt.Sprint(month):
			a.plan = e.Attrs["id"]
			title, text = "The subscription is active", "The limits are part of the network's record, so the shop cannot change them."
		case e.Type == "subscription_charged" && e.Attrs["id"] == a.plan && e.Attrs["asset"] == stage.Dollars:
			a.charged += cents
			title, text = stage.Money(cents)+" was taken for the coffee box", "The result shows what is left of the total limit."
		case e.Type == "subscription_cancelled" && e.Attrs["id"] == a.plan:
			title, text = "The subscription has ended", "The shop learns this as soon as it happens."
		default:
			continue
		}
		a.Note(stage.Entry{Who: "Network", Title: fmt.Sprintf("Block %d: %s", receipt.Height, title), Text: how + " " + text, Wire: receipt})
	}
}

func (a *app) sale() *order {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.order == nil {
		return nil
	}
	o := *a.order
	return &o
}

func (a *app) subscription() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.plan
}

// state is everything the page shows.
type state struct {
	Shop     string             `json:"account"`
	Order    *order             `json:"order"`
	Plan     *arne.Subscription `json:"plan"` // as the network records it
	Now      uint64             `json:"now"`
	Till     uint64             `json:"till"`  // the shop's money on the network
	Books    uint64             `json:"books"` // the same, by the shop's own books
	Shoppers uint64             `json:"shopper"`
}

func (a *app) View(ctx context.Context) (any, error) { return a.view(ctx) }

func (a *app) view(ctx context.Context) (state, error) {
	s := state{Shop: a.shop.Address, Order: a.sale(), Now: uint64(time.Now().Unix())}
	a.mu.Lock()
	s.Books = a.charged
	plan := a.plan
	a.mu.Unlock()
	if s.Order != nil && s.Order.Payment != "" {
		s.Books += s.Order.Cents - s.Order.Returned
	}
	if plan != "" {
		sub, err := a.Node.Subscription(ctx, plan)
		if err != nil {
			return s, err
		}
		s.Plan = &sub
	}
	var err error
	if s.Till, err = a.Balance(ctx, a.shop); err != nil {
		return s, err
	}
	s.Shoppers, err = a.Balance(ctx, a.shopper)
	return s, err
}

// Story plays every step, with the refusals, and checks the money after each.
func (a *app) Story(ctx context.Context) error {
	till := func(want uint64) func(context.Context) error {
		return func(ctx context.Context) error {
			s, err := a.view(ctx)
			if err == nil && (s.Till != want || s.Books != want || s.Shoppers != savings-want) {
				err = fmt.Errorf("the shop holds %s, its books say %s, and the shopper has %s", stage.Money(s.Till), stage.Money(s.Books), stage.Money(s.Shoppers))
			}
			return err
		}
	}
	refund := func(amount string) func(context.Context) error {
		return func(ctx context.Context) error { return a.refund(ctx, amount) }
	}
	nextMonth := func(ctx context.Context) error {
		s, err := a.view(ctx)
		if err != nil {
			return err
		}
		return stage.Until(ctx, func() bool { return uint64(time.Now().Unix()) > s.Plan.PeriodStart+month })
	}
	return a.Steps(ctx,
		stage.Step{Name: "order", Do: a.checkout, Check: till(0)},
		stage.Step{Name: "pay", Do: a.pay, Check: till(42_50)},
		stage.Step{Name: "pay twice", Do: a.pay, Refused: "pay INTENT_PAID", Check: till(42_50)},
		stage.Step{Name: "refund too much", Do: refund("100"), Refused: "refund REFUND_EXCEEDED", Check: till(42_50)},
		stage.Step{Name: "refund", Do: refund("18"), Check: till(24_50)},
		stage.Step{Name: "subscribe", Do: a.subscribe, Check: till(24_50)},
		stage.Step{Name: "charge", Do: a.charge, Check: till(39_50)},
		stage.Step{Name: "charge twice", Do: a.charge, Refused: "charge SUBSCRIPTION_LIMIT", Check: till(39_50)},
		stage.Step{Name: "next month", Do: nextMonth},
		stage.Step{Name: "charge again", Do: a.charge, Check: till(54_50)},
		stage.Step{Name: "cancel", Do: a.cancel, Check: till(54_50)},
		stage.Step{Name: "charge after the end", Do: a.charge, Refused: "charge SUBSCRIPTION_CLOSED", Check: till(54_50)},
	)
}
