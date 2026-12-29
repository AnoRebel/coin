// Package payday runs a small company's payroll, from deposit to payslip.
package payday

import (
	"context"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"

	"github.com/anorebel/coin/examples/internal/stage"
	"github.com/anorebel/coin/sdk/go/arne"
)

//go:embed scene.html
var page string

// Scene is the payroll story.
var Scene = stage.Scene{
	ID: "payday", Title: "Payday at a small company",
	Summary: "Run a month's payroll: the bank, the accountant, the director, and the staff with their sealed payslips. The money runs short, and somebody is paid twice for overtime.",
	Page:    page, New: func(s *stage.Stage) stage.Play { return newApp(s) },
}

// person is someone the company pays. Each has their own keys, which the company
// never sees: it knows only the address and the public memo key.
type person struct {
	id, name, role string
	wallet         *arne.Wallet
	memoKey        []byte
}

// payment is one line of payroll.
type payment struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Role     string `json:"role"`
	Note     string `json:"note"` // the payslip text, sealed to the payee
	Cents    uint64 `json:"cents"`
	Status   string `json:"status"` // draft, waiting, sent, paid, failed
	Code     string `json:"code,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Returned uint64 `json:"returned"`
}

// app is the payroll system. A real one would keep payments, sent transactions,
// and seen receipts in a database; here the network is thrown away with the app.
type app struct {
	*stage.Stage
	company *arne.Wallet
	people  []*person

	acting sync.Mutex // one action at a time, so no two use the same nonce

	mu       sync.Mutex // guards everything below
	payments []*payment
	funded   uint64
	sent     map[string][]*payment // by transaction hash, in item order
}

func newApp(s *stage.Stage) *app { return &app{Stage: s, sent: map[string][]*payment{}} }

func (a *app) Routes(mux *http.ServeMux) {
	stage.Action(mux, "api/fund", func(ctx context.Context, in struct{ Amount string }) (any, error) { return nil, a.fund(ctx, in.Amount) })
	stage.Action(mux, "api/submit", func(_ context.Context, in struct{ Amounts map[string]string }) (any, error) {
		return nil, a.submit(in.Amounts)
	})
	stage.Action(mux, "api/approve", func(ctx context.Context, _ struct{}) (any, error) { return nil, a.approve(ctx) })
	stage.Action(mux, "api/retry", func(context.Context, struct{}) (any, error) { return nil, a.retry() })
	stage.Action(mux, "api/open", func(ctx context.Context, in struct{ ID string }) (any, error) { return a.openPayslip(ctx, in.ID) })
	stage.Action(mux, "api/refund", func(ctx context.Context, in struct{ ID, Amount string }) (any, error) {
		return nil, a.sendBack(ctx, in.ID, in.Amount)
	})
}

// SetUp makes everyone's wallet and gives each a little ARCE for network fees.
func (a *app) SetUp(ctx context.Context) error {
	wallets, err := a.Wallets(ctx, 7)
	if err != nil {
		return err
	}
	a.company = wallets[0]
	for i, p := range []struct {
		id, name, role, note string
		cents                uint64
	}{
		{"amina", "Amina Hassan", "Designer", "October salary", 2_400_00},
		{"juma", "Juma Mwakyusa", "Engineer", "October salary", 3_100_00},
		{"neema", "Neema Joseph", "Accountant", "October salary 1,950 + overtime 150 + overtime 150", 2_250_00},
		{"tobias", "Tobias Mrema", "Driver", "October salary", 1_180_00},
		{"zawadi", "Zawadi Ally", "Support", "October salary", 1_350_00},
		{"kilimo", "Kilimo Print", "Supplier", "Invoice KP-118, brochures", 1_900_00},
	} {
		wallet := wallets[i+1]
		key, err := wallet.MemoKey()
		if err != nil {
			return err
		}
		a.people = append(a.people, &person{id: p.id, name: p.name, role: p.role, wallet: wallet, memoKey: key})
		a.payments = append(a.payments, &payment{ID: p.id, Name: p.name, Role: p.role, Note: p.note, Cents: p.cents, Status: "draft"})
	}
	a.Note(stage.Entry{
		Who: "Setup", Title: "Seven wallets were created",
		Text: "The company, its staff, and a supplier each hold their own keys. Staff gave the company two public things: an address to pay, and a memo key that lets only them read their payslip.",
		CLI:  "arned wallet new\narned memo pub --mnemonic \"$STAFF_MNEMONIC\"",
	})
	return nil
}

// fund is the bank issuing dollars to the company against a deposit.
func (a *app) fund(ctx context.Context, amount string) error {
	a.acting.Lock()
	defer a.acting.Unlock()
	cents, err := stage.Cents(amount)
	if err != nil {
		return err
	}
	receipt, err := a.Issue(ctx, a.company, cents)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.funded += cents
	a.mu.Unlock()
	a.Note(stage.Entry{
		Who: "Savanna Bank", Title: "The bank issued " + stage.Money(cents) + " to the company",
		Text: "The company paid the bank in the usual way, and the bank issued the same amount as digital dollars. Only the bank can issue this currency, and everyone can see how much exists.",
		Wire: receipt,
	})
	return nil
}

// submit sets the amounts and sends the run to the approver.
func (a *app) submit(amounts map[string]string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	cents := map[string]uint64{}
	for id, amount := range amounts {
		value, err := stage.Cents(amount)
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		cents[id] = value
	}
	count, total := 0, uint64(0)
	for _, p := range a.payments {
		if p.Status != "draft" {
			continue
		}
		if value, ok := cents[p.ID]; ok {
			p.Cents = value
		}
		p.Status = "waiting"
		count++
		total += p.Cents
	}
	if count == 0 {
		return errors.New("there is nothing to submit")
	}
	a.Note(stage.Entry{
		Who: "Neema, accountant", Title: fmt.Sprintf("%s, %s, sent for approval", stage.Plural(count, "payment"), stage.Money(total)),
		Text: "This step is inside the payroll system. Nothing has been signed or sent: the person who prepares a run does not hold the company's key.",
	})
	return nil
}

// approve signs one transaction that pays every waiting line, and sends it.
func (a *app) approve(ctx context.Context) error {
	a.acting.Lock()
	defer a.acting.Unlock()
	a.mu.Lock()
	var due []*payment
	for _, p := range a.payments {
		if p.Status == "waiting" {
			due = append(due, p)
		}
	}
	batch := arne.Batch{BestEffort: true}
	for _, p := range due {
		who := a.person(p.ID)
		sealed, err := arne.SealMemo(who.memoKey, p.Note)
		if err != nil {
			a.mu.Unlock()
			return err
		}
		batch.Items = append(batch.Items, arne.BatchItem{To: who.wallet.Address, Asset: stage.Dollars, Amount: p.Cents, MemoEnc: sealed})
	}
	a.mu.Unlock()
	if len(due) == 0 {
		return errors.New("there is nothing to approve")
	}
	var hash string
	if err := a.Send(ctx, a.company, arne.TxBatch, batch.Payload(),
		func(h string) { hash = h; a.mark(due, "sent", h) },
		func() { a.mark(due, "waiting", "") }); err != nil {
		return err
	}
	a.Note(stage.Entry{
		Who: "Rehema, director", Title: "Approved: one transaction makes " + stage.Plural(len(due), "payment"),
		Text: "The director's key signed the whole run at once. Each payslip was sealed first, so the network carries it without being able to read it.",
		CLI:  "arned batch --file october.csv --asset usd:devnet --best-effort --wait",
		Wire: map[string]any{"type": "batch", "hash": hash, "mode": "best_effort", "items": publicItems(batch)},
	})
	return nil
}

func (a *app) mark(due []*payment, status, hash string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range due {
		p.Status, p.Code = status, ""
	}
	if hash != "" {
		a.sent[hash] = due
	}
}

// Book records the outcome of a payroll run, or money that came back.
func (a *app) Book(receipt arne.Receipt, how string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if due := a.sent[receipt.Hash]; due != nil {
		paid := 0
		for _, p := range due {
			p.Status, p.Code = "failed", string(receipt.Code)
		}
		for _, e := range receipt.Events {
			i, err := strconv.Atoi(e.Attrs["index"])
			if e.Type != "batch_item" || err != nil || i < 0 || i >= len(due) || !receipt.Success {
				continue
			}
			if e.Attrs["success"] == "true" {
				due[i].Status, due[i].Ref = "paid", e.Attrs["transfer"]
				paid++
			} else {
				due[i].Code = e.Attrs["code"]
			}
		}
		text := how + " Every line has its own result and its own payment reference."
		if paid < len(due) {
			text += " A line that could not be paid does not hold up the others."
		}
		a.Note(stage.Entry{
			Who: "Network", Title: fmt.Sprintf("Block %d: %d of %s made", receipt.Height, paid, stage.Plural(len(due), "payment")),
			Text: text, CLI: "arned history --address " + a.company.Address, Wire: receipt,
		})
		return
	}
	for _, e := range receipt.Events {
		if e.Type != "refund" || e.Attrs["to"] != a.company.Address || !receipt.Success {
			continue
		}
		for _, p := range a.payments {
			if p.Ref != "" && p.Ref == e.Attrs["refund_of"] {
				cents, _ := strconv.ParseUint(e.Attrs["amount"], 10, 64)
				p.Returned += cents
				a.Note(stage.Entry{
					Who: "Network", Title: stage.Money(cents) + " came back from " + p.Name,
					Text: how + " The refund names the payment it belongs to, so it was matched without anyone looking for it.",
					Wire: receipt,
				})
			}
		}
	}
}

// retry puts the failed lines, and only those, back in draft.
func (a *app) retry() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	count := 0
	for _, p := range a.payments {
		if p.Status == "failed" {
			p.Status, p.Code = "draft", ""
			count++
		}
	}
	if count == 0 {
		return errors.New("no payment failed")
	}
	a.Note(stage.Entry{
		Who: "Neema, accountant", Title: stage.Plural(count, "failed payment") + " back in draft",
		Text: "Only the lines the network reported as failed go into the next run. Nobody who was paid can be paid again by it.",
	})
	return nil
}

// openPayslip is the payee's phone: it reads the payment from the network and
// decrypts the memo with a key that is only on that phone.
func (a *app) openPayslip(ctx context.Context, id string) (any, error) {
	who, p, err := a.paid(id)
	if err != nil {
		return nil, err
	}
	detail, err := a.Node.Transfer(ctx, p.Ref)
	if err != nil {
		return nil, err
	}
	text, err := who.wallet.OpenMemo(detail.MemoEnc)
	if err != nil {
		return nil, err
	}
	a.Note(stage.Entry{
		Who: who.name, Title: "Opened the payslip",
		Text: "The phone fetched the payment and decrypted the note with its own key. Everyone else sees the sealed text below.",
		CLI:  "arned memo open --mnemonic \"$STAFF_MNEMONIC\" --transfer " + p.Ref,
		Wire: detail,
	})
	return map[string]string{"text": text}, nil
}

// sendBack is the payee returning part of a payment.
func (a *app) sendBack(ctx context.Context, id, amount string) error {
	a.acting.Lock()
	defer a.acting.Unlock()
	who, p, err := a.paid(id)
	if err != nil {
		return err
	}
	cents, err := stage.Cents(amount)
	if err != nil {
		return err
	}
	payload := arne.Payment{To: a.company.Address, Asset: stage.Dollars, Amount: cents, RefundOf: p.Ref}.Payload()
	// A dry run first: the payee learns at once if the network would refuse it.
	code, trial, err := a.Try(ctx, who.wallet, arne.TxTransfer, payload)
	if err != nil {
		return err
	}
	if code != "" {
		return fmt.Errorf("the network would refuse this: %s", trial.Error)
	}
	if err := a.Send(ctx, who.wallet, arne.TxTransfer, payload, func(string) {}, func() {}); err != nil {
		return err
	}
	a.Note(stage.Entry{
		Who: who.name, Title: "Sent back " + stage.Money(cents),
		Text: "The payment is linked to the payslip it corrects. The network refuses to return more than was paid, or to anyone but the payer.",
		CLI:  fmt.Sprintf("arned pay --mnemonic \"$STAFF_MNEMONIC\" --refund-of %s --amount %s", p.Ref, stage.Plain(cents)),
	})
	return nil
}

func (a *app) person(id string) *person {
	for _, p := range a.people {
		if p.id == id {
			return p
		}
	}
	return nil
}

func (a *app) paid(id string) (*person, payment, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.payments {
		if p.ID == id && p.Status == "paid" {
			return a.person(id), *p, nil
		}
	}
	return nil, payment{}, errors.New("this payment has not been made")
}

// state is everything the page shows.
type state struct {
	Company  string            `json:"account"`
	Payments []payment         `json:"payments"`
	Balances map[string]uint64 `json:"balances"` // from the ledger
	Funded   uint64            `json:"funded"`
	// Expected is what the payroll system's own books say the company has.
	Expected uint64 `json:"expected"`
}

func (a *app) View(ctx context.Context) (any, error) { return a.view(ctx) }

func (a *app) view(ctx context.Context) (s state, err error) {
	s = state{Company: a.company.Address, Balances: map[string]uint64{}}
	a.mu.Lock()
	s.Funded, s.Expected = a.funded, a.funded
	for _, p := range a.payments {
		s.Payments = append(s.Payments, *p)
		if p.Status == "paid" {
			s.Expected -= p.Cents - p.Returned
		}
	}
	a.mu.Unlock()
	if s.Balances["company"], err = a.Balance(ctx, a.company); err != nil {
		return s, err
	}
	for _, p := range a.people {
		if s.Balances[p.id], err = a.Balance(ctx, p.wallet); err != nil {
			return s, err
		}
	}
	return s, nil
}

// publicItems is a batch as the network sees it.
func publicItems(batch arne.Batch) []any {
	out := make([]any, len(batch.Items))
	for i, item := range batch.Items {
		out[i] = map[string]any{"to": item.To, "asset": item.Asset, "amount": item.Amount, "memo_enc": hex.EncodeToString(item.MemoEnc)[:24] + "…"}
	}
	return out
}
