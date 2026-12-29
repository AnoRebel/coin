// Package lender is a company that shows a lender it has enough money, without
// showing how much. Every private step is a real arned command.
package lender

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/anorebel/coin/examples/internal/stage"
	"github.com/anorebel/coin/sdk/go/arne"
)

//go:embed scene.html
var page string

// Scene is the private proof story.
var Scene = stage.Scene{
	ID: "lender", Title: "A loan without showing the books",
	Summary: "A company needs a loan. The lender wants to know that it has at least $10,000, and the company does not want to say how much it has. You play the treasurer and the lender.",
	Page:    page, New: func(s *stage.Stage) stage.Play { return &app{Stage: s} },
}

const (
	deposit            = 15_000_00
	wages              = 2_000_00
	loan               = 4_000_00
	enough             = "10000"
	tooMuch            = "20000"
	context1, context2 = "savanna-bank:4821", "other-lender:77"
)

type app struct {
	*stage.Stage
	company, landlord *arne.Wallet
	mnemonic          string // the treasurer's
	owner, incoming   string // the designer's private-payment keys

	mu    sync.Mutex // guards everything below
	step  map[string]bool
	bytes int
}

func (a *app) Routes(mux *http.ServeMux) {
	for name, do := range map[string]func(context.Context) error{
		"deposit": a.deposit, "send": a.send, "lie": a.lie, "prove": a.prove, "check": a.check, "reuse": a.reuse, "spend": a.spend, "late": a.late,
	} {
		stage.Action(mux, "api/"+name, func(ctx context.Context, _ struct{}) (any, error) {
			defer a.Act()()
			return nil, do(ctx)
		})
	}
}

func (a *app) SetUp(ctx context.Context) error {
	var err error
	if a.company, a.mnemonic, err = arne.NewWallet(stage.Network); err != nil {
		return err
	}
	if a.landlord, _, err = arne.NewWallet(stage.Network); err != nil {
		return err
	}
	if err := a.Fees(ctx, a.company); err != nil {
		return err
	}
	if _, err := a.Issue(ctx, a.company, deposit); err != nil {
		return err
	}
	_, designer, err := arne.NewWallet(stage.Network)
	if err != nil {
		return err
	}
	keys, err := a.CLI(ctx, "shielded", "keys", "--mnemonic", designer)
	if err != nil {
		return err
	}
	fields := strings.Fields(keys)
	if len(fields) != 4 {
		return errors.New("shielded keys printed something unexpected")
	}
	a.owner, a.incoming = fields[1], fields[3]
	a.step = map[string]bool{}
	a.Note(stage.Entry{
		Who: "Setup", Title: "The company has " + stage.Money(deposit) + ", and everyone can see it",
		Text: "Ordinary accounts are public: whoever knows the company's address can read its balance.",
		CLI:  "arned balance --address " + a.company.Address,
	})
	return nil
}

func (a *app) notes() string { return filepath.Join(a.Dir, "notes.json") }
func (a *app) proof() string { return filepath.Join(a.Dir, "proof.json") }

// wallet runs one of the treasurer's private-pool commands.
func (a *app) wallet(ctx context.Context, name string, args ...string) (string, error) {
	return a.CLI(ctx, append([]string{"shielded", name, "--mnemonic", a.mnemonic, "--file", a.notes(), "--asset", stage.Dollars}, args...)...)
}

func (a *app) done(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.step[name] = true
}

func (a *app) after(name, before string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.step[name] {
		return errors.New("this is done already")
	}
	if before != "" && !a.step[before] {
		return errors.New("something else comes first")
	}
	return nil
}

func (a *app) deposit(ctx context.Context) error {
	if err := a.after("deposit", ""); err != nil {
		return err
	}
	out, err := a.wallet(ctx, "deposit", "--amount", stage.Plain(deposit))
	if err != nil {
		return err
	}
	a.done("deposit")
	a.Note(stage.Entry{
		Who: "Grace, treasurer", Title: "Moved " + stage.Money(deposit) + " into the private pool",
		Text: "This step is still public: anyone can see that " + stage.Money(deposit) + " went in. From here on, amounts are hidden.",
		CLI:  "arned shielded deposit --mnemonic \"$MNEMONIC\" --asset usd:devnet --amount " + stage.Plain(deposit), Wire: out,
	})
	return nil
}

func (a *app) send(ctx context.Context) error {
	if err := a.after("send", "deposit"); err != nil {
		return err
	}
	out, err := a.wallet(ctx, "send", "--amount", stage.Plain(wages), "--to", a.owner, "--to-incoming", a.incoming)
	if err != nil {
		return err
	}
	a.done("send")
	hash := regexp.MustCompile(`(?m)^[0-9a-f]{64}$`).FindString(out)
	receipt, err := a.Node.Receipt(ctx, hash)
	if err != nil {
		return err
	}
	a.Note(stage.Entry{
		Who: "Grace, treasurer", Title: "Paid the designer privately",
		Text: "It was " + stage.Money(wages) + ", which only Grace and the designer know. The network checked, without seeing the amount, that no money was made up. This is all that was made public:",
		CLI:  "arned shielded send --mnemonic \"$MNEMONIC\" --asset usd:devnet --amount " + stage.Plain(wages) + " --to <owner key> --to-incoming <incoming key>",
		Wire: receipt,
	})
	return nil
}

func proveCLI(amount string) string {
	return "arned shielded prove-threshold --mnemonic \"$MNEMONIC\" --asset usd:devnet --at-least " + amount + " --context \"" + context1 + "\" > proof.json"
}

func verifyCLI(context string) string {
	return "arned shielded verify-threshold --proof proof.json --at-least " + enough + " --context \"" + context + "\""
}

// lie asks for a proof of something that is not true.
func (a *app) lie(ctx context.Context) error {
	if err := a.after("prove", "send"); err != nil {
		return err
	}
	_, err := a.wallet(ctx, "prove-threshold", "--at-least", tooMuch, "--context", context1)
	if err == nil {
		return errors.New("a false claim was proved")
	}
	if !strings.Contains(err.Error(), "do not satisfy") {
		return err
	}
	a.Refuse("lie", "FALSE", stage.Entry{
		Who: "Grace, treasurer", Title: "There is no proof of $20,000",
		Text: "The command refuses, because the claim is not true. A changed program would not help: a proof of a false claim does not pass the lender's check.",
		CLI:  proveCLI(tooMuch), Wire: err.Error(),
	})
	return nil
}

func (a *app) prove(ctx context.Context) error {
	if err := a.after("prove", "send"); err != nil {
		return err
	}
	out, err := a.wallet(ctx, "prove-threshold", "--at-least", enough, "--context", context1)
	if err != nil {
		return err
	}
	if err := os.WriteFile(a.proof(), []byte(out), 0o600); err != nil {
		return err
	}
	a.mu.Lock()
	a.bytes = len(out)
	a.mu.Unlock()
	a.done("prove")
	var file map[string]any
	if err := json.Unmarshal([]byte(out), &file); err != nil {
		return err
	}
	if text, ok := file["proof"].(string); ok && len(text) > 80 {
		file["proof"] = text[:80] + "…"
	}
	a.Note(stage.Entry{
		Who: "Grace, treasurer", Title: "Made a proof of at least $10,000 for the lender",
		Text: "The lender chose the words “" + context1 + "”, so the proof is for this lender and this request. The balance is not in it.",
		CLI:  proveCLI(enough), Wire: file,
	})
	return nil
}

func (a *app) verify(ctx context.Context, context string) (string, error) {
	return a.CLI(ctx, "shielded", "verify-threshold", "--proof", a.proof(), "--at-least", enough, "--context", context)
}

func (a *app) check(ctx context.Context) error {
	if err := a.after("check", "prove"); err != nil {
		return err
	}
	out, err := a.verify(ctx, context1)
	if err != nil {
		return err
	}
	a.done("check")
	a.Note(stage.Entry{
		Who: "Savanna Bank, the lender", Title: "The proof is good",
		Text: "The lender checked it against the network, and did not have to trust Grace. The lender knows that it is at least $10,000, and nothing more.",
		CLI:  verifyCLI(context1), Wire: strings.TrimSpace(out),
	})
	return nil
}

// refusedProof is a check that must fail.
func (a *app) refusedProof(ctx context.Context, action, context, reason string, e stage.Entry) error {
	_, err := a.verify(ctx, context)
	if err == nil {
		return errors.New("the proof was accepted")
	}
	if !strings.Contains(err.Error(), reason) {
		return err
	}
	e.CLI, e.Wire = verifyCLI(context), strings.TrimSpace(err.Error())
	a.Refuse(action, "INVALID", e)
	return nil
}

func (a *app) reuse(ctx context.Context) error {
	if err := a.after("spend", "check"); err != nil {
		return err
	}
	return a.refusedProof(ctx, "reuse", context2, "does not show", stage.Entry{
		Who: "Another lender", Title: "The same proof means nothing here",
		Text: "This lender asked for a proof with its own words. A proof made for somebody else does not fit, so it cannot be passed on.",
	})
}

func (a *app) spend(ctx context.Context) error {
	if err := a.after("spend", "check"); err != nil {
		return err
	}
	out, err := a.wallet(ctx, "withdraw", "--amount", stage.Plain(loan), "--to", a.landlord.Address)
	if err != nil {
		return err
	}
	a.done("spend")
	a.Note(stage.Entry{
		Who: "Grace, treasurer", Title: "Paid " + stage.Money(loan) + " of rent from the pool",
		Text: "The landlord has an ordinary account, so this amount is public again when it leaves the pool.",
		CLI:  "arned shielded withdraw --mnemonic \"$MNEMONIC\" --asset usd:devnet --amount " + stage.Plain(loan) + " --to " + a.landlord.Address, Wire: out,
	})
	return nil
}

func (a *app) late(ctx context.Context) error {
	if err := a.after("", "spend"); err != nil {
		return err
	}
	return a.refusedProof(ctx, "late", context1, "is spent", stage.Entry{
		Who: "Savanna Bank, the lender", Title: "The old proof no longer counts",
		Text: "The money it was about has been spent, so the network says no. The company has less than $10,000 now and could not make a new one. A proof is about the moment it is checked: it promises nothing about tomorrow, and says nothing about debts.",
	})
}

// Book does nothing: each command waits for its own result.
func (a *app) Book(arne.Receipt, string) {}

type state struct {
	Company string          `json:"account"`
	Step    map[string]bool `json:"step"`
	Public  uint64          `json:"public"`  // the company's ordinary balance
	Pool    uint64          `json:"pool"`    // everyone's money in the pool, which is public
	Private uint64          `json:"private"` // the company's money in the pool, which only Grace knows
	Rent    uint64          `json:"rent"`
	Bytes   int             `json:"bytes"`
}

func (a *app) View(ctx context.Context) (any, error) { return a.view(ctx) }

func (a *app) view(ctx context.Context) (s state, err error) {
	s = state{Company: a.company.Address, Step: map[string]bool{}}
	a.mu.Lock()
	for name := range a.step {
		s.Step[name] = true
	}
	s.Bytes = a.bytes
	a.mu.Unlock()
	if s.Public, err = a.Balance(ctx, a.company); err != nil {
		return s, err
	}
	if s.Rent, err = a.Balance(ctx, a.landlord); err != nil {
		return s, err
	}
	s.Pool = deposit - s.Public - s.Rent
	raw, err := os.ReadFile(a.notes())
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	var file struct {
		Notes []struct {
			Amount uint64
			Spent  bool
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return s, nil // being written
	}
	for _, note := range file.Notes {
		if !note.Spent {
			s.Private += note.Amount
		}
	}
	return s, nil
}

// Story plays the loan, with the false claim and both useless proofs.
func (a *app) Story(ctx context.Context) error {
	holds := func(public, pool, private uint64) func(context.Context) error {
		return func(ctx context.Context) error {
			s, err := a.view(ctx)
			if err == nil && (s.Public != public || s.Pool != pool || s.Private != private) {
				err = fmt.Errorf("public %s, pool %s, private %s", stage.Money(s.Public), stage.Money(s.Pool), stage.Money(s.Private))
			}
			return err
		}
	}
	return a.Steps(ctx,
		stage.Step{Name: "deposit", Do: a.deposit, Check: holds(0, 15_000_00, 15_000_00)},
		stage.Step{Name: "private payment", Do: a.send, Check: holds(0, 15_000_00, 13_000_00)},
		stage.Step{Name: "false claim", Do: a.lie, Refused: "lie FALSE"},
		stage.Step{Name: "prove", Do: a.prove},
		stage.Step{Name: "check", Do: a.check},
		stage.Step{Name: "another lender", Do: a.reuse, Refused: "reuse INVALID"},
		stage.Step{Name: "spend", Do: a.spend, Check: holds(0, 11_000_00, 9_000_00)},
		stage.Step{Name: "check too late", Do: a.late, Refused: "late INVALID"},
	)
}
