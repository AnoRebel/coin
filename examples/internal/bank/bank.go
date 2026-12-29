// Package bank is a payment processor that settles a bank's ISO 20022 messages.
// The connector is the real `arned connector run`, started as its own process.
package bank

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

var (
	//go:embed scene.html
	page string
	//go:embed message.xml
	message string
)

// Scene is the bank story.
var Scene = stage.Scene{
	ID: "bank", Title: "A bank's payment files",
	Summary: "A bank sends standard payment files, and a processor pays them out on the network. Then the bank sends a file twice, the line breaks at the worst moment, and one payment is far too large.",
	Page:    page, New: func(s *stage.Stage) stage.Play { return newApp(s) },
}

const (
	float = 100_000_00 // what the processor has to pay out from
	most  = 50_000_00  // the most one payment may be
)

// payment is one instruction from the bank.
type payment struct {
	ID      string `json:"id"`
	Payer   string `json:"payer"`
	Payee   string `json:"payee"`
	Cents   uint64 `json:"cents"`
	Why     string `json:"why"`
	iban    string
	wallet  *arne.Wallet
	File    string `json:"file,omitempty"`
	Status  string `json:"status"`  // the processor's books: "", queued, stuck, paid, failed
	Arrived uint64 `json:"arrived"` // what the payee has, from the ledger
}

type app struct {
	*stage.Stage
	processor *arne.Wallet
	line      *relay
	inbox     string

	mu       sync.Mutex // guards the payments and copied
	payments []*payment
	copied   bool // the second copy was sent
	known    bool // and the connector refused it
}

func newApp(s *stage.Stage) *app {
	return &app{Stage: s, payments: []*payment{
		{ID: "PAY-0001", Payer: "Amina Hassan", Payee: "John Mwangi", Cents: 1_500_50, Why: "Invoice 42", iban: "DE89370400440532013000"},
		{ID: "PAY-0002", Payer: "Kilimo Print", Payee: "Neema Joseph", Cents: 820_00, Why: "Translation work", iban: "GB82WEST12345698765432"},
		{ID: "PAY-0003", Payer: "Tobias Mrema", Payee: "Zawadi Ally", Cents: 60_000_00, Why: "Delivery van", iban: "FR1420041010050500013M02606"},
	}}
}

func (a *app) Routes(mux *http.ServeMux) {
	for name, do := range map[string]func(context.Context) error{
		"first": a.first, "same": a.same, "copy": a.copy, "break": a.breakLine, "repair": a.repair, "large": a.large,
	} {
		stage.Action(mux, "api/"+name, func(ctx context.Context, _ struct{}) (any, error) { return nil, do(ctx) })
	}
}

func (a *app) SetUp(ctx context.Context) error {
	processor, mnemonic, err := arne.NewWallet(stage.Network)
	if err != nil {
		return err
	}
	a.processor = processor
	if err := a.Fees(ctx, processor); err != nil {
		return err
	}
	if _, err := a.Issue(ctx, processor, float); err != nil {
		return err
	}
	accounts := map[string]string{}
	for _, p := range a.payments {
		if p.wallet, _, err = arne.NewWallet(stage.Network); err != nil {
			return err
		}
		accounts[p.iban] = p.wallet.Address
	}
	config, err := json.MarshalIndent(map[string]any{
		"assets": map[string]any{"version": 1, "mappings": []any{map[string]any{
			"external":  map[string]string{"rail": "fiat", "scheme": "iso4217", "code": "USD"},
			"canonical": stage.Dollars, "decimals": 2, "since": 1_700_000_000,
		}}},
		"limits": []any{map[string]any{
			"asset": stage.Dollars, "max_exposure": float, "max_counterparty_exposure": float,
			"max_transfer": most, "rate_count": 60, "rate_window": 60,
		}},
		"accounts": accounts,
	}, "", "  ")
	if err != nil {
		return err
	}
	a.inbox = filepath.Join(a.Dir, "inbox")
	path := filepath.Join(a.Dir, "connector.json")
	if err := errors.Join(os.Mkdir(a.inbox, 0o700), os.WriteFile(path, config, 0o600)); err != nil {
		return err
	}
	if a.line, err = newRelay(a.Node.BaseURL); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	server := &http.Server{Handler: a.line, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	go func() { <-a.Done(); server.Close() }()
	if err := a.Daemon([]string{"ARNE_MNEMONIC=" + mnemonic, "ARNE_API=http://" + listener.Addr().String()}, a.heard,
		"connector", "run", "--inbox", a.inbox, "--config", path, "--max-fee", "10000", "--metrics-listen", "", "--interval", "1s"); err != nil {
		return err
	}
	a.Note(stage.Entry{
		Who: "Setup", Title: "The processor's connector is running",
		Text: "Savanna Pay keeps " + stage.Money(float) + " on the network to pay out from. Its connector watches a folder for the bank's files. The configuration says which account belongs to which bank account number, and that one payment may be at most " + stage.Money(most) + ".",
		CLI:  "arned connector run --inbox inbox --config connector.json --max-fee 10000",
		Wire: json.RawMessage(config),
	})
	return nil
}

// xml is the bank's message, in the pacs.008 format banks use between them.
func (p *payment) xml() string {
	return strings.NewReplacer("{id}", p.ID, "{amount}", stage.Plain(p.Cents), "{payer}", p.Payer, "{payee}", p.Payee, "{iban}", p.iban, "{why}", p.Why).Replace(message)
}

// enqueue drops a file into the connector's folder.
func (a *app) enqueue(ctx context.Context, name, xml string) (string, error) {
	path := filepath.Join(a.Dir, name)
	if err := os.WriteFile(path, []byte(xml), 0o600); err != nil {
		return "", err
	}
	out, err := a.CLI(ctx, "connector", "enqueue", "--inbox", a.inbox, "--file", path)
	if err != nil {
		return "", err
	}
	var queued struct{ Queued string }
	return queued.Queued, json.Unmarshal([]byte(out), &queued)
}

const enqueueCLI = "arned connector enqueue --inbox inbox --file payment.xml"

func (a *app) send(ctx context.Context, i int, text string) error {
	defer a.Act()()
	a.mu.Lock()
	p := a.payments[i]
	sent := p.Status != ""
	if !sent {
		p.Status = "queued"
	}
	a.mu.Unlock()
	if sent {
		return errors.New("the bank has sent this payment already")
	}
	xml := p.xml()
	a.Note(stage.Entry{
		Who: "The bank", Title: "Sent " + p.ID + ": " + stage.Money(p.Cents) + " to " + p.Payee,
		Text: text, CLI: enqueueCLI, Wire: xml,
	})
	file, err := a.enqueue(ctx, p.ID+".xml", xml)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		p.Status = ""
		return err
	}
	p.File = file
	return nil
}

func (a *app) first(ctx context.Context) error {
	return a.send(ctx, 0, "The file is an ordinary pacs.008 message. It has names, bank account numbers, and an amount in dollars, and knows nothing about this network.")
}

// same sends the first file again, exactly as it was.
func (a *app) same(ctx context.Context) error {
	defer a.Act()()
	p := a.payments[0]
	if p.status(a) != "paid" {
		return errors.New("the first payment has not been made yet")
	}
	_, err := a.enqueue(ctx, "again.xml", p.xml())
	if err == nil {
		return errors.New("the same file was queued twice")
	}
	if !strings.Contains(err.Error(), "already") {
		return err
	}
	a.Refuse("same", "FILE", stage.Entry{
		Who: "Savanna Pay's folder", Title: "Refused: this file was here before",
		Text: "The folder recognizes the file by its content, whatever its name is.", CLI: enqueueCLI, Wire: err.Error(),
	})
	return nil
}

// copy sends the same payment in a file that is not byte for byte the same.
func (a *app) copy(ctx context.Context) error {
	defer a.Act()()
	p := a.payments[0]
	if p.status(a) != "paid" {
		return errors.New("the first payment has not been made yet")
	}
	xml := strings.Replace(p.xml(), "<GrpHdr>", "\n    <GrpHdr>", 1)
	a.Note(stage.Entry{
		Who: "The bank", Title: "Sent " + p.ID + " once more, in a new file",
		Text: "The bank's system was restarted and made the file again. One line break is different, so the folder cannot tell.", CLI: enqueueCLI, Wire: xml,
	})
	if _, err := a.enqueue(ctx, "copy.xml", xml); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.copied = true
	return nil
}

// breakLine sends the second payment and loses the node's answer to it.
func (a *app) breakLine(ctx context.Context) error {
	a.line.set(true, false)
	return a.send(ctx, 1, "While the connector pays this one, the line to the network breaks: after the network took the payment, and before the connector hears about it.")
}

func (a *app) repair(context.Context) error {
	if !a.line.down() {
		return errors.New("the line is not broken")
	}
	a.line.set(false, false)
	a.Note(stage.Entry{Who: "Savanna Pay", Title: "The line works again", Text: "Nobody tells the connector what to do about the open payment."})
	return nil
}

func (a *app) large(ctx context.Context) error {
	return a.send(ctx, 2, "Somebody at the bank meant six thousand dollars and typed sixty thousand.")
}

// heard reads what the connector prints, as an operator would read its log.
func (a *app) heard(line string) {
	file, text, _ := strings.Cut(line, ": ")
	if !strings.HasSuffix(file, ".xml") {
		return // about the connector itself
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// Only the second copy uses numbers that were used before.
	if strings.Contains(text, "already used for a different payment") {
		a.Refuse("copy", "USED", stage.Entry{
			Who: "The connector", Title: "Not paid again: these numbers were used before",
			Text: "The connector keeps a record of every payment, by the bank's own numbers. This file has the numbers of a payment that was made, but it is not the same file, so it went to the “failed” folder for a person to look at.", Wire: line,
		})
		a.known = true
		return
	}
	for _, p := range a.payments {
		// The connector can be faster than the answer to the enqueue command.
		if p.Status != "queued" && p.Status != "stuck" || p.File != "" && p.File != file {
			continue
		}
		switch {
		case strings.HasPrefix(text, "settled "), strings.Contains(text, "already paid"):
			title, why := p.Payee+" was paid "+stage.Money(p.Cents), "The connector signed the transfer, sent it, and waited for the result. Then it moved the file to its “done” folder."
			if p.Status == "stuck" {
				title, why = "The open payment was found: "+p.ID+" is paid", "Before it sends anything again, the connector looks for the payment it had signed. The network had it all along, so "+p.Payee+" was paid once."
			}
			p.Status = "paid"
			a.Note(stage.Entry{Who: "The connector", Title: title, Text: why, Wire: line})
		case strings.Contains(text, "still open"):
			if p.Status != "stuck" {
				p.Status = "stuck"
				a.Note(stage.Entry{
					Who: "The connector", Title: "Is " + p.ID + " paid or not? The connector cannot know",
					Text: "It sent the payment and got no answer. It does not guess: the file stays in the folder, and nothing new is signed for it.", Wire: line,
				})
			}
		case strings.Contains(text, "limit"):
			p.Status = "failed"
			a.Refuse("large", "LIMIT", stage.Entry{
				Who: "The connector", Title: "Not paid: " + p.ID + " is over the limit",
				Text: "One payment may be at most " + stage.Money(most) + ". The file went to the “failed” folder for a person to look at, and no money moved.", Wire: line,
			})
		default:
			a.Note(stage.Entry{Who: "The connector", Title: "Something else happened to " + p.ID, Text: "This is not part of the story. The connector's own words are below.", Wire: line})
		}
		return
	}
}

func (p *payment) status(a *app) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return p.Status
}

// Book does nothing: this story reads the connector's own log.
func (a *app) Book(arne.Receipt, string) {}

type state struct {
	Payments  []payment `json:"payments"`
	Processor string    `json:"account"`
	Float     uint64    `json:"float"`
	Broken    bool      `json:"broken"`
	Copied    bool      `json:"copied"`
	Files     []string  `json:"files"`
}

func (a *app) View(ctx context.Context) (any, error) { return a.view(ctx) }

func (a *app) view(ctx context.Context) (s state, err error) {
	s = state{Processor: a.processor.Address, Broken: a.line.down()}
	a.mu.Lock()
	s.Copied = a.copied
	for _, p := range a.payments {
		s.Payments = append(s.Payments, *p)
	}
	a.mu.Unlock()
	for i := range s.Payments {
		if s.Payments[i].Arrived, err = a.Balance(ctx, s.Payments[i].wallet); err != nil {
			return s, err
		}
	}
	for _, folder := range []string{"", "done", "failed"} {
		files, _ := filepath.Glob(filepath.Join(a.inbox, folder, "*.xml"))
		s.Files = append(s.Files, strconv.Itoa(len(files)))
	}
	s.Float, err = a.Balance(ctx, a.processor)
	return s, err
}

// Story plays the week and checks that every payee was paid once, or not at all.
func (a *app) Story(ctx context.Context) error {
	arrived := func(paid uint64, cents ...uint64) func(context.Context) error {
		return func(ctx context.Context) error {
			s, err := a.view(ctx)
			if err != nil {
				return err
			}
			for i, want := range cents {
				if s.Payments[i].Arrived != want {
					return fmt.Errorf("%s has %s", s.Payments[i].Payee, stage.Money(s.Payments[i].Arrived))
				}
			}
			if s.Float != float-paid {
				return fmt.Errorf("the processor has %s", stage.Money(s.Float))
			}
			return nil
		}
	}
	// then does something and waits until the connector has dealt with it.
	then := func(do func(context.Context) error, i int, status string) func(context.Context) error {
		return func(ctx context.Context) error {
			if err := do(ctx); err != nil {
				return err
			}
			return stage.Until(ctx, func() bool { return a.payments[i].status(a) == status })
		}
	}
	again := func(ctx context.Context) error {
		if err := a.copy(ctx); err != nil {
			return err
		}
		return stage.Until(ctx, func() bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.known
		})
	}
	return a.Steps(ctx,
		stage.Step{Name: "first payment", Do: then(a.first, 0, "paid"), Check: arrived(1_500_50, 1_500_50, 0, 0)},
		stage.Step{Name: "same file", Do: a.same, Refused: "same FILE", Check: arrived(1_500_50, 1_500_50, 0, 0)},
		stage.Step{Name: "new file, same payment", Do: again, Refused: "copy USED", Check: arrived(1_500_50, 1_500_50, 0, 0)},
		stage.Step{Name: "line breaks", Do: then(a.breakLine, 1, "stuck")},
		stage.Step{Name: "line works", Do: then(a.repair, 1, "paid"), Check: arrived(2_320_50, 1_500_50, 820_00, 0)},
		stage.Step{Name: "too large", Do: then(a.large, 2, "failed"), Refused: "large LIMIT", Check: arrived(2_320_50, 1_500_50, 820_00, 0)},
	)
}
