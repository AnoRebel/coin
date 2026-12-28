package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anorebel/coin/sdk/go/arne"
)

const dollars = "usd:devnet" // two decimals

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

// entry is one line of "what just happened".
type entry struct {
	Who   string `json:"who"`
	Title string `json:"title"`
	Text  string `json:"text"`
	CLI   string `json:"cli,omitempty"`  // the same step from a terminal
	Wire  any    `json:"wire,omitempty"` // what went over the network
}

// app is the payroll system. A real one would keep payments, sent transactions,
// and seen receipts in a database; here the network is thrown away with the app.
type app struct {
	node    *arne.Client
	hookKey string
	bank    *arne.Wallet
	company *arne.Wallet
	people  []*person

	acting sync.Mutex // one action at a time, so no two use the same nonce

	mu       sync.Mutex // guards everything below
	payments []*payment
	funded   uint64
	sent     map[string][]*payment // by transaction hash, in item order
	seen     map[string]bool       // receipts already booked
	log      []entry
}

func newApp(node *arne.Client, bank *arne.Wallet, hookKey ed25519.PublicKey) *app {
	return &app{
		node: node, bank: bank, hookKey: hex.EncodeToString(hookKey),
		sent: map[string][]*payment{}, seen: map[string]bool{},
	}
}

func (a *app) note(e entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.log = append(a.log, e)
}

// setUp makes everyone's wallet and gives each a little ARCE for network fees.
func (a *app) setUp(ctx context.Context) error {
	var err error
	if a.company, _, err = arne.NewWallet(network); err != nil {
		return err
	}
	for _, p := range []struct {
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
		wallet, _, err := arne.NewWallet(network)
		if err != nil {
			return err
		}
		key, err := wallet.MemoKey()
		if err != nil {
			return err
		}
		a.people = append(a.people, &person{id: p.id, name: p.name, role: p.role, wallet: wallet, memoKey: key})
		a.payments = append(a.payments, &payment{ID: p.id, Name: p.name, Role: p.role, Note: p.note, Cents: p.cents, Status: "draft"})
	}
	fees := arne.Batch{Items: []arne.BatchItem{{To: a.company.Address, Asset: arne.NativeAsset(network), Amount: 100_000_000}}}
	for _, p := range a.people {
		fees.Items = append(fees.Items, arne.BatchItem{To: p.wallet.Address, Asset: arne.NativeAsset(network), Amount: 100_000_000})
	}
	receipt, err := a.bank.SendAndWait(ctx, a.node, arne.TxBatch, fees.Payload())
	if err == nil && !receipt.Success {
		err = errors.New(receipt.Error)
	}
	if err != nil {
		return fmt.Errorf("fee money: %w", err)
	}
	a.note(entry{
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
	cents, err := parseCents(amount)
	if err != nil {
		return err
	}
	payload := map[string]any{"asset": dollars, "to": a.company.Address, "amount": cents}
	receipt, err := a.bank.SendAndWait(ctx, a.node, arne.TxMint, payload)
	if err == nil && !receipt.Success {
		err = fmt.Errorf("the bank could not issue the money: %s", receipt.Error)
	}
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.funded += cents
	a.mu.Unlock()
	a.note(entry{
		Who: "Savanna Bank", Title: "The bank issued " + money(cents) + " to the company",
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
		value, err := parseCents(amount)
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
	a.log = append(a.log, entry{
		Who: "Neema, accountant", Title: fmt.Sprintf("%s, %s, sent for approval", plural(count, "payment"), money(total)),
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
		batch.Items = append(batch.Items, arne.BatchItem{To: who.wallet.Address, Asset: dollars, Amount: p.Cents, MemoEnc: sealed})
	}
	a.mu.Unlock()
	if len(due) == 0 {
		return errors.New("there is nothing to approve")
	}
	tx, err := a.company.Build(ctx, a.node, arne.TxBatch, batch.Payload())
	if err != nil {
		return err
	}
	hash, err := tx.Hash()
	if err != nil {
		return err
	}
	// Booked as sent before it is sent. If the reply is lost, the run stays "sent"
	// and is looked up by its hash, never signed again: that would pay twice.
	a.mark(due, "sent", hash)
	if _, err := a.node.SubmitTx(ctx, tx); err != nil {
		if arne.Refused(err) {
			a.mark(due, "waiting", "")
			return err
		}
	}
	a.note(entry{
		Who: "Rehema, director", Title: "Approved: one transaction makes " + plural(len(due), "payment"),
		Text: "The director's key signed the whole run at once. Each payslip was sealed first, so the network carries it without being able to read it.",
		CLI:  "arned batch --file october.csv --asset usd:devnet --best-effort --wait",
		Wire: map[string]any{"type": "batch", "hash": hash, "mode": "best_effort", "items": publicItems(batch)},
	})
	go a.lookUp(hash)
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

// lookUp asks for a receipt if the webhook does not bring it in time.
func (a *app) lookUp(hash string) {
	time.Sleep(8 * time.Second)
	a.mu.Lock()
	seen := a.seen[hash]
	a.mu.Unlock()
	if seen {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	if receipt, err := a.node.WaitReceipt(ctx, hash); err == nil {
		a.book(receipt, "The payroll system asked the node for the result, because no webhook had arrived.")
	}
}

// webhook takes a delivery from the node. Anyone can post here, so it counts only
// with the node's signature. Deliveries can repeat, and book ignores repeats.
func (a *app) webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err == nil {
		_, err = arne.VerifyWebhookRequest(r.Header, body, a.hookKey, time.Now(), 0)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	var event struct {
		Type string
		Data struct{ Receipt arne.Receipt }
	}
	if err := json.Unmarshal(body, &event); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if event.Type == "transaction" {
		a.book(event.Data.Receipt, "The node called the payroll system's webhook. The signature was checked before anything was booked.")
	}
}

// book records the outcome of a payroll run, or money that came back.
func (a *app) book(receipt arne.Receipt, how string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// A failure that cost no fee is not final: the transaction can still be included.
	if a.seen[receipt.Hash] || !receipt.Success && receipt.Fee == 0 {
		return
	}
	a.seen[receipt.Hash] = true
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
		a.log = append(a.log, entry{
			Who: "Network", Title: fmt.Sprintf("Block %d: %d of %s made", receipt.Height, paid, plural(len(due), "payment")),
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
				a.log = append(a.log, entry{
					Who: "Network", Title: money(cents) + " came back from " + p.Name,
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
	a.log = append(a.log, entry{
		Who: "Neema, accountant", Title: plural(count, "failed payment") + " back in draft",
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
	detail, err := a.node.Transfer(ctx, p.Ref)
	if err != nil {
		return nil, err
	}
	text, err := who.wallet.OpenMemo(detail.MemoEnc)
	if err != nil {
		return nil, err
	}
	a.note(entry{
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
	cents, err := parseCents(amount)
	if err != nil {
		return err
	}
	payload := arne.Payment{To: a.company.Address, Asset: dollars, Amount: cents, RefundOf: p.Ref}.Payload()
	// A dry run first: the payee learns at once if the network would refuse it.
	trial, err := who.wallet.Simulate(ctx, a.node, arne.TxTransfer, payload)
	if err != nil {
		return err
	}
	if !trial.Success {
		return fmt.Errorf("the network would refuse this: %s", trial.Error)
	}
	hash, err := who.wallet.Send(ctx, a.node, arne.TxTransfer, payload)
	if err != nil {
		return err
	}
	a.note(entry{
		Who: who.name, Title: "Sent back " + money(cents),
		Text: "The payment is linked to the payslip it corrects. The network refuses to return more than was paid, or to anyone but the payer.",
		CLI:  fmt.Sprintf("arned pay --mnemonic \"$STAFF_MNEMONIC\" --refund-of %s --amount %s", p.Ref, plain(cents)),
	})
	go a.lookUp(hash)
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
	Node     string            `json:"node"`
	Height   uint64            `json:"height"`
	Company  string            `json:"company"`
	Payments []payment         `json:"payments"`
	Balances map[string]uint64 `json:"balances"` // from the ledger
	Funded   uint64            `json:"funded"`
	// Expected is what the payroll system's own books say the company has.
	Expected uint64  `json:"expected"`
	Log      []entry `json:"log"`
}

func (a *app) view(ctx context.Context) (state, error) {
	status, err := a.node.Status(ctx)
	if err != nil {
		return state{}, err
	}
	s := state{Node: a.node.BaseURL, Height: status.Height, Company: a.company.Address, Balances: map[string]uint64{}}
	a.mu.Lock()
	s.Funded, s.Expected = a.funded, a.funded
	for _, p := range a.payments {
		s.Payments = append(s.Payments, *p)
		if p.Status == "paid" {
			s.Expected -= p.Cents - p.Returned
		}
	}
	s.Log = append(s.Log, a.log...)
	a.mu.Unlock()
	if s.Balances["company"], err = a.balance(ctx, a.company); err != nil {
		return s, err
	}
	for _, p := range a.people {
		if s.Balances[p.id], err = a.balance(ctx, p.wallet); err != nil {
			return s, err
		}
	}
	return s, nil
}

func (a *app) balance(ctx context.Context, w *arne.Wallet) (uint64, error) {
	account, err := a.node.Account(ctx, w.Address)
	return account.Balances[dollars], err
}

// publicItems is a batch as the network sees it.
func publicItems(batch arne.Batch) []any {
	out := make([]any, len(batch.Items))
	for i, item := range batch.Items {
		out[i] = map[string]any{"to": item.To, "asset": item.Asset, "amount": item.Amount, "memo_enc": hex.EncodeToString(item.MemoEnc)[:24] + "…"}
	}
	return out
}

// parseCents reads a dollar amount without going through a float.
func parseCents(text string) (uint64, error) {
	text = strings.ReplaceAll(strings.TrimSpace(text), ",", "")
	whole, cents, _ := strings.Cut(text, ".")
	if len(cents) > 2 || strings.Trim(whole+cents, "0123456789") != "" || whole == "" {
		return 0, fmt.Errorf("%q is not a dollar amount", text)
	}
	value, err := strconv.ParseUint(whole+(cents + "00")[:2], 10, 64)
	if err != nil || value == 0 || value > 1_000_000_00 {
		return 0, fmt.Errorf("%q must be between 0.01 and 1,000,000", text)
	}
	return value, nil
}

func plain(cents uint64) string { return fmt.Sprintf("%d.%02d", cents/100, cents%100) }

func money(cents uint64) string {
	whole := strconv.FormatUint(cents/100, 10)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("$%s.%02d", whole, cents%100)
}

func plural(n int, thing string) string {
	if n != 1 {
		thing += "s"
	}
	return fmt.Sprintf("%d %s", n, thing)
}
