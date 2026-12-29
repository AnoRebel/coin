// Package market is a freelance marketplace that holds the buyer's money until
// the work is accepted.
package market

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/anorebel/coin/examples/internal/stage"
	"github.com/anorebel/coin/sdk/go/arne"
)

//go:embed scene.html
var page string

// Scene is the marketplace story.
var Scene = stage.Scene{
	ID: "market", Title: "A freelance marketplace",
	Summary: "Three jobs, three endings: one is accepted, one is disputed, and in one the buyer disappears. You play the buyer, the freelancer, and the person who settles disputes.",
	Page:    page, New: func(s *stage.Stage) stage.Play { return newApp(s) },
}

const (
	savings  = 1_000_00
	patience = 15 // seconds until the last job's deadline
)

type job struct {
	Title    string       `json:"title"`
	Cents    uint64       `json:"cents"`
	deadline uint64       // seconds from the start of the job
	Escrow   *arne.Escrow `json:"escrow"` // as the network records it; nil until the money is locked
}

type app struct {
	*stage.Stage
	people map[string]*arne.Wallet

	mu   sync.Mutex // guards the jobs
	jobs []job
}

func newApp(s *stage.Stage) *app {
	return &app{Stage: s, jobs: []job{
		{Title: "Logo for a tea brand", Cents: 300_00, deadline: 3600},
		{Title: "Website with a shop", Cents: 500_00, deadline: 3600},
		{Title: "Photos of a farm", Cents: 150_00, deadline: patience},
	}}
}

var names = map[string]string{"asha": "Asha, buyer", "juma": "Juma, freelancer", "rehema": "Rehema, the marketplace's arbiter"}

func (a *app) Routes(mux *http.ServeMux) {
	stage.Action(mux, "api/lock", func(ctx context.Context, in struct{ Job int }) (any, error) { return nil, a.lock(ctx, in.Job) })
	stage.Action(mux, "api/close", func(ctx context.Context, in struct {
		Job     int
		Who     string
		Release bool
	}) (any, error) {
		return nil, a.close(ctx, in.Job, in.Who, in.Release)
	})
}

func (a *app) SetUp(ctx context.Context) error {
	wallets, err := a.Wallets(ctx, 3)
	if err != nil {
		return err
	}
	a.people = map[string]*arne.Wallet{"asha": wallets[0], "juma": wallets[1], "rehema": wallets[2]}
	if _, err := a.Issue(ctx, wallets[0], savings); err != nil {
		return err
	}
	a.Note(stage.Entry{
		Who: "Setup", Title: "Asha has " + stage.Money(savings) + " to spend",
		Text: "Asha, Juma, and Rehema each hold their own keys. The marketplace never holds anyone's money.",
		CLI:  "arned wallet new",
	})
	return nil
}

func (a *app) job(i int) (job, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i < 0 || i >= len(a.jobs) {
		return job{}, errors.New("there is no such job")
	}
	return a.jobs[i], nil
}

// lock is the buyer paying into escrow.
func (a *app) lock(ctx context.Context, i int) error {
	defer a.Act()()
	j, err := a.job(i)
	if err != nil {
		return err
	}
	if j.Escrow != nil {
		return errors.New("this job's money is locked already")
	}
	timeout := uint64(time.Now().Unix()) + j.deadline
	receipt, err := a.Do(ctx, a.people["asha"], arne.TxCreateEscrow, arne.EscrowCreate{
		Beneficiary: a.people["juma"].Address, Arbiter: a.people["rehema"].Address,
		Asset: stage.Dollars, Amount: j.Cents, Timeout: timeout,
	}.Payload())
	if err != nil {
		return err
	}
	for _, e := range receipt.Events {
		if e.Type != "escrow_created" {
			continue
		}
		escrow, err := a.Node.Escrow(ctx, e.Attrs["id"])
		if err != nil {
			return err
		}
		a.mu.Lock()
		a.jobs[i].Escrow = &escrow
		a.mu.Unlock()
	}
	a.Note(stage.Entry{
		Who: names["asha"], Title: "Locked " + stage.Money(j.Cents) + " for “" + j.Title + "”",
		Text: "The money left Asha's account, but Juma does not have it yet. Juma can see that it is there, and start working. The deadline and the arbiter are fixed now.",
		CLI: fmt.Sprintf("arned escrow create --mnemonic \"$BUYER_MNEMONIC\" --beneficiary %s --arbiter %s --asset usd:devnet --amount %s --timeout %d --wait",
			a.people["juma"].Address, a.people["rehema"].Address, stage.Plain(j.Cents), timeout),
		Wire: receipt,
	})
	return nil
}

// close is anyone trying to end an escrow. The network decides who may.
func (a *app) close(ctx context.Context, i int, who string, release bool) error {
	defer a.Act()()
	j, err := a.job(i)
	if err != nil {
		return err
	}
	if j.Escrow == nil || a.people[who] == nil {
		return errors.New("there is nothing to close")
	}
	typ, verb, to := arne.TxRefundEscrow, "refund", "Asha"
	if release {
		typ, verb, to = arne.TxReleaseEscrow, "release", "Juma"
	}
	text := map[string]string{
		"asha":   "Asha accepted the work and signed the release.",
		"juma":   "The deadline has passed without a word from Asha, so Juma may take the money. Nobody had to agree.",
		"rehema": "Rehema read both sides and decided. An arbiter can only send the money to one of the two, never keep it.",
	}[who]
	return a.Attempt(ctx, a.people[who], typ, arne.EscrowClose{ID: j.Escrow.ID}.Payload(), fmt.Sprintf("%s %s %d", who, verb, i), stage.Entry{
		Who: names[who], Title: "Sent the money to " + to, Text: text,
		CLI: fmt.Sprintf("arned escrow %s --mnemonic \"$MNEMONIC\" --id %s --wait", verb, j.Escrow.ID),
	}, map[bool]string{
		false: "Before the deadline, only the buyer may release the money and only the arbiter may do both. Neither side can take it alone.",
		true:  "This escrow has ended. It can be closed once, whoever asks.",
	}[j.Escrow.Status != "open"])
}

// Book notes the ending of an escrow.
func (a *app) Book(receipt arne.Receipt, how string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range receipt.Events {
		status, ended := map[string]string{"escrow_released": "released", "escrow_refunded": "refunded"}[e.Type]
		for i := range a.jobs {
			j := &a.jobs[i]
			if !ended || !receipt.Success || j.Escrow == nil || j.Escrow.ID != e.Attrs["id"] {
				continue
			}
			closed := *j.Escrow
			closed.Status = status
			j.Escrow = &closed
			title := "Juma was paid " + stage.Money(j.Cents)
			if status == "refunded" {
				title = "Asha got " + stage.Money(j.Cents) + " back"
			}
			a.Note(stage.Entry{Who: "Network", Title: fmt.Sprintf("Block %d: %s", receipt.Height, title), Text: how + " The escrow for “" + j.Title + "” is closed.", Wire: receipt})
		}
	}
}

type state struct {
	Jobs   []job  `json:"jobs"`
	Asha   uint64 `json:"asha"`
	Juma   uint64 `json:"juma"`
	Locked uint64 `json:"locked"`
	Now    uint64 `json:"now"`
	Buyer  string `json:"account"`
}

func (a *app) View(ctx context.Context) (any, error) { return a.view(ctx) }

func (a *app) view(ctx context.Context) (s state, err error) {
	s.Now, s.Buyer = uint64(time.Now().Unix()), a.people["asha"].Address
	a.mu.Lock()
	s.Jobs = append(s.Jobs, a.jobs...)
	a.mu.Unlock()
	for _, j := range s.Jobs {
		if j.Escrow != nil && j.Escrow.Status == "open" {
			s.Locked += j.Cents
		}
	}
	if s.Asha, err = a.Balance(ctx, a.people["asha"]); err != nil {
		return s, err
	}
	s.Juma, err = a.Balance(ctx, a.people["juma"])
	return s, err
}

// Story plays the three jobs and checks who has the money after each step.
func (a *app) Story(ctx context.Context) error {
	money := func(asha, juma, locked uint64) func(context.Context) error {
		return func(ctx context.Context) error {
			s, err := a.view(ctx)
			if err == nil && (s.Asha != asha || s.Juma != juma || s.Locked != locked) {
				err = fmt.Errorf("Asha has %s, Juma has %s, and %s is locked", stage.Money(s.Asha), stage.Money(s.Juma), stage.Money(s.Locked))
			}
			return err
		}
	}
	lock := func(i int) func(context.Context) error {
		return func(ctx context.Context) error { return a.lock(ctx, i) }
	}
	end := func(i int, who string, release bool) func(context.Context) error {
		return func(ctx context.Context) error { return a.close(ctx, i, who, release) }
	}
	deadline := func(ctx context.Context) error {
		j, err := a.job(2)
		if err != nil {
			return err
		}
		return stage.Until(ctx, func() bool { return uint64(time.Now().Unix()) > j.Escrow.Timeout })
	}
	return a.Steps(ctx,
		stage.Step{Name: "lock the logo", Do: lock(0), Check: money(700_00, 0, 300_00)},
		stage.Step{Name: "buyer takes it back", Do: end(0, "asha", false), Refused: "asha refund 0 UNAUTHORIZED", Check: money(700_00, 0, 300_00)},
		stage.Step{Name: "seller takes it early", Do: end(0, "juma", true), Refused: "juma release 0 UNAUTHORIZED", Check: money(700_00, 0, 300_00)},
		stage.Step{Name: "accept the logo", Do: end(0, "asha", true), Check: money(700_00, 300_00, 0)},
		stage.Step{Name: "lock the website", Do: lock(1), Check: money(200_00, 300_00, 500_00)},
		stage.Step{Name: "arbiter refunds", Do: end(1, "rehema", false), Check: money(700_00, 300_00, 0)},
		stage.Step{Name: "seller tries a closed job", Do: end(1, "juma", true), Refused: "juma release 1 ESCROW_CLOSED", Check: money(700_00, 300_00, 0)},
		stage.Step{Name: "lock the photos", Do: lock(2), Check: money(550_00, 300_00, 150_00)},
		stage.Step{Name: "deadline", Do: deadline},
		stage.Step{Name: "seller claims", Do: end(2, "juma", true), Check: money(550_00, 450_00, 0)},
	)
}
