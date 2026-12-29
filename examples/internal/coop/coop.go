// Package coop is a cooperative whose members vote on what their shared money is
// spent on. It runs on a CometBFT network of its own, because the voting periods
// are part of a network's genesis.
package coop

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anorebel/coin/examples/internal/stage"
	"github.com/anorebel/coin/sdk/go/arne"
)

//go:embed scene.html
var page string

// Scene is the cooperative story.
var Scene = stage.Scene{
	ID: "coop", Title: "A cooperative votes on its money",
	Summary: "Four farmers share a treasury that nobody can open alone. They vote on a budget and two grants, and one of the grants is more than the budget allows. Days pass in seconds here.",
	Page:    page, Command: command, New: func(s *stage.Stage) stage.Play { return newApp(s) },
}

const (
	treasury = 20_000_00
	budget   = 5_000_00
	stake    = 50_00000000 // 50 ARCE each
	arce     = 1_00000000

	// Seconds here, days on a real network: 3 days, 7 days, and 2 days.
	discussion, voting, cooling = 3, 25, 4

	// The network counts in block times, which are a little behind the clock.
	margin = 2
)

// command prepares a network with one validator, short voting periods, and money
// in the treasury, and starts it in place of the devnet.
func command(ctx context.Context, l *stage.Launch) error {
	root := filepath.Join(l.Dir, "net-"+l.Address[strings.LastIndex(l.Address, ":")+1:])
	out, err := exec.CommandContext(ctx, l.Arned, "testnet", "init", "--root", root, "--nodes", "1", "--mnemonic", l.Mnemonic, "--block-interval", "500ms").CombinedOutput()
	if err != nil {
		return fmt.Errorf("testnet init: %s", out)
	}
	// It prints the command that starts the validator.
	_, start, ok := strings.Cut(string(out), "\narned start ")
	if !ok {
		return errors.New("testnet init did not print a start command")
	}
	start, _, _ = strings.Cut(start, "\n")
	// The path may contain spaces, so it is put back after the split.
	args := append([]string{"start"}, strings.Fields(strings.ReplaceAll(start, root, "\x00"))...)
	for i := range args {
		args[i] = strings.ReplaceAll(args[i], "\x00", root)
	}
	// The rest is as for the devnet: address, log level, and webhook. The last
	// value of a flag counts.
	for i := 0; i+1 < len(l.Args); i++ {
		switch l.Args[i] {
		case "--listen", "--log-level", "--webhook", "--webhook-key":
			args = append(args, l.Args[i], l.Args[i+1])
		}
	}
	l.Args = args
	return editGenesis(filepath.Join(root, "node-0", "config", "genesis.json"))
}

func editGenesis(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc, app map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if err := json.Unmarshal(doc["app_state"], &app); err != nil {
		return err
	}
	// These are the defaults, but for the four periods.
	governance := map[string]any{
		"min_deposit": arce, "deposit_period": discussion, "voting_period": voting, "timelock": cooling,
		"quorum_bps": 2000, "threshold_bps": 5001, "constitutional_threshold_bps": 6667, "constitutional_timelock": cooling,
		"max_actions": 16, "max_voter_bps": 1000,
	}
	pools := map[string]any{"treasury": map[string]uint64{stage.Dollars: treasury}}
	if app["governance"], err = json.Marshal(governance); err != nil {
		return err
	}
	if app["pools"], err = json.Marshal(pools); err != nil {
		return err
	}
	if doc["app_state"], err = json.Marshal(app); err != nil {
		return err
	}
	if raw, err = json.Marshal(doc); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// motion is one thing the members vote on.
type motion struct {
	Title  string         `json:"title"`
	Cents  uint64         `json:"cents"`
	ID     string         `json:"id"`
	Ledger *arne.Proposal `json:"ledger"` // as the network records it
	action arne.ProposalAction
	no     int // how many members vote against it
}

type app struct {
	*stage.Stage
	members           []*arne.Wallet
	school, neighbour *arne.Wallet

	mu      sync.Mutex // guards the motions
	motions []motion
}

var names = []string{"Asha", "Juma", "Neema", "Tobias"}

func newApp(s *stage.Stage) *app { return &app{Stage: s} }

func (a *app) Routes(mux *http.ServeMux) {
	stage.Action(mux, "api/propose", func(ctx context.Context, in struct{ Motions []int }) (any, error) {
		return nil, a.propose(ctx, in.Motions...)
	})
	stage.Action(mux, "api/outsider", func(ctx context.Context, in struct{ Motion int }) (any, error) {
		return nil, a.outsider(ctx, in.Motion)
	})
	stage.Action(mux, "api/vote", func(ctx context.Context, in struct{ Motions []int }) (any, error) {
		return nil, a.vote(ctx, in.Motions...)
	})
	stage.Action(mux, "api/queue", func(ctx context.Context, in struct{ Motions []int }) (any, error) {
		return nil, a.queue(ctx, in.Motions...)
	})
	stage.Action(mux, "api/execute", func(ctx context.Context, in struct{ Motion int }) (any, error) { return nil, a.execute(ctx, in.Motion) })
}

func (a *app) SetUp(ctx context.Context) error {
	wallets, err := a.Wallets(ctx, 6)
	if err != nil {
		return err
	}
	a.members, a.school, a.neighbour = wallets[:4], wallets[4], wallets[5]
	spend := func(cents uint64, to *arne.Wallet) arne.ProposalAction {
		return arne.ProposalAction{Type: "treasury_spend", Params: map[string]any{"category": "grants", "asset": stage.Dollars, "to": to.Address, "amount": cents}}
	}
	a.motions = []motion{
		{Title: "Spend up to $5,000 on grants", Cents: budget, no: 1, action: arne.ProposalAction{
			Type: "set_treasury_budget", Params: map[string]any{"category": "grants", "asset": stage.Dollars, "limit": uint64(budget)},
		}},
		{Title: "$3,000 for the school library", Cents: 3_000_00, action: spend(3_000_00, a.school)},
		{Title: "$4,000 for a neighbour's well", Cents: 4_000_00, no: 1, action: spend(4_000_00, a.neighbour)},
	}
	var stakes arne.Batch
	for _, m := range a.members {
		stakes.Items = append(stakes.Items, arne.BatchItem{To: m.Address, Asset: arne.NativeAsset(stage.Network), Amount: stake + 10*arce})
	}
	if _, err := a.Do(ctx, a.Bank, arne.TxBatch, stakes.Payload()); err != nil {
		return err
	}
	if err := a.each(ctx, a.members, func(ctx context.Context, i int, m *arne.Wallet) error {
		_, err := a.Do(ctx, m, "bond", map[string]any{"amount": uint64(stake)})
		return err
	}); err != nil {
		return err
	}
	a.Note(stage.Entry{
		Who: "Setup", Title: "Four members, one treasury with " + stage.Money(treasury),
		Text: "Each member put 50 ARCE aside to be allowed to vote, and can take it out again later. The treasury has no key. Money leaves it only through a vote.",
		CLI:  "arned stake bond --mnemonic \"$MNEMONIC\" --amount 50 --wait",
	})
	return nil
}

// each does something for several wallets at the same time.
func (a *app) each(ctx context.Context, wallets []*arne.Wallet, do func(context.Context, int, *arne.Wallet) error) error {
	errs := make([]error, len(wallets))
	var group sync.WaitGroup
	for i, w := range wallets {
		group.Go(func() { errs[i] = do(ctx, i, w) })
	}
	group.Wait()
	return errors.Join(errs...)
}

func (a *app) motion(i int) (motion, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i < 0 || i >= len(a.motions) {
		return motion{}, errors.New("there is no such motion")
	}
	return a.motions[i], nil
}

// propose puts motions to the vote. One that failed to pass can be tried again.
func (a *app) propose(ctx context.Context, which ...int) error {
	defer a.Act()()
	for _, i := range which {
		m, err := a.motion(i)
		if err != nil {
			return err
		}
		if m.ID != "" {
			if now, err := a.Node.Proposal(ctx, m.ID); err != nil || now.Status != "rejected" {
				return errors.Join(errors.New("this motion has been proposed already"), err)
			}
		}
		receipt, err := a.Do(ctx, a.members[0], "submit_proposal", arne.ProposalSubmit{
			Kind: "treasury", Title: m.Title, Deposit: arce, ActivationHeight: 1, Actions: []arne.ProposalAction{m.action},
		}.Payload())
		if err != nil {
			return err
		}
		for _, e := range receipt.Events {
			if e.Type == "proposal_submitted" {
				a.mu.Lock()
				a.motions[i].ID = e.Attrs["id"]
				a.mu.Unlock()
			}
		}
		action, _ := json.Marshal(m.action)
		a.Note(stage.Entry{
			Who: "Asha, member", Title: "Proposed: " + m.Title,
			Text: "Any member can propose. Asha left a deposit of 1 ARCE, which comes back when the vote is over. Voting opens after a time to talk about it.",
			CLI:  "arned governance submit --mnemonic \"$MNEMONIC\" --kind treasury --title \"" + m.Title + "\" --deposit 1 --activation-height 1 \\\n  --action '" + string(action) + "' --wait",
			Wire: receipt,
		})
	}
	return nil
}

// outsider is someone without a stake trying to vote.
func (a *app) outsider(ctx context.Context, i int) error {
	defer a.Act()()
	m, err := a.motion(i)
	if err != nil {
		return err
	}
	return a.Attempt(ctx, a.neighbour, "vote_proposal", arne.ProposalVote{ID: m.ID, Option: "yes"}.Payload(), "outsider", stage.Entry{
		Who: "The neighbour", Title: "Voted", Text: "This should not have been possible.",
		CLI: "arned governance vote --mnemonic \"$MNEMONIC\" --id " + m.ID + " --option yes",
	}, "The neighbour has nothing at stake in the cooperative, so there is no vote to count.")
}

func (a *app) vote(ctx context.Context, which ...int) error {
	defer a.Act()()
	for _, i := range which {
		m, err := a.motion(i)
		if err != nil {
			return err
		}
		if err := a.each(ctx, a.members, func(ctx context.Context, n int, w *arne.Wallet) error {
			option := "yes"
			if n >= len(names)-m.no {
				option = "no"
			}
			_, err := a.Do(ctx, w, "vote_proposal", arne.ProposalVote{ID: m.ID, Option: option}.Payload())
			return err
		}); err != nil {
			return err
		}
		result := "All four voted yes."
		if m.no > 0 {
			result = "Asha, Juma, and Neema voted yes. Tobias voted no."
		}
		a.Note(stage.Entry{
			Who: "The members", Title: "Voted on: " + m.Title,
			Text: result + " Everyone can see each vote. However much a member puts aside, one vote never counts for more than a tenth of all the voting power.",
			CLI:  "arned governance vote --mnemonic \"$MNEMONIC\" --id " + m.ID + " --option yes",
		})
	}
	return nil
}

func (a *app) queue(ctx context.Context, which ...int) error {
	defer a.Act()()
	for _, i := range which {
		m, err := a.motion(i)
		if err != nil {
			return err
		}
		receipt, err := a.Do(ctx, a.members[1], "queue_proposal", arne.ProposalRef{ID: m.ID}.Payload())
		if err != nil {
			return err
		}
		a.Note(stage.Entry{
			Who: "Juma, member", Title: "It passed, and now it waits: " + m.Title,
			Text: "Between the vote and the money there is a pause, so that nobody is surprised.",
			CLI:  "arned governance queue --mnemonic \"$MNEMONIC\" --id " + m.ID, Wire: receipt,
		})
	}
	return nil
}

func (a *app) execute(ctx context.Context, i int) error {
	defer a.Act()()
	m, err := a.motion(i)
	if err != nil {
		return err
	}
	receipt, err := a.Do(ctx, a.members[1], "execute_proposal", arne.ProposalRef{ID: m.ID}.Payload())
	if err != nil {
		return err
	}
	e := stage.Entry{
		Who: "Network", Title: "Done: " + m.Title,
		Text: "Juma only pressed the button. What happens was fixed when it was proposed, and anyone could have pressed it.",
		CLI:  "arned governance execute --mnemonic \"$MNEMONIC\" --id " + m.ID, Wire: receipt,
	}
	for _, event := range receipt.Events {
		if event.Type == "proposal_failed" {
			e.Title, e.Text = "Not paid: "+m.Title, "The members said yes, but they also decided that grants may cost $5,000 in all, and $3,000 of that is spent. That limit holds until they vote to change it. No money moved."
			a.Refuse("grant", "BUDGET", e)
			return nil
		}
	}
	a.Note(e)
	return nil
}

// Book does nothing: each member waits for the result.
func (a *app) Book(arne.Receipt, string) {}

type state struct {
	Motions   []motion `json:"motions"`
	Treasury  uint64   `json:"treasury"`
	School    uint64   `json:"school"`
	Neighbour uint64   `json:"neighbour"`
	Now       uint64   `json:"now"`
	Account   string   `json:"account"`
}

func (a *app) View(ctx context.Context) (any, error) { return a.view(ctx) }

func (a *app) view(ctx context.Context) (s state, err error) {
	s = state{Now: uint64(time.Now().Unix()), Account: a.members[0].Address}
	a.mu.Lock()
	s.Motions = append(s.Motions, a.motions...)
	a.mu.Unlock()
	for i := range s.Motions {
		if m := &s.Motions[i]; m.ID != "" {
			proposal, err := a.Node.Proposal(ctx, m.ID)
			if err != nil {
				return s, err
			}
			m.Ledger = &proposal
		}
	}
	if s.School, err = a.Balance(ctx, a.school); err != nil {
		return s, err
	}
	if s.Neighbour, err = a.Balance(ctx, a.neighbour); err != nil {
		return s, err
	}
	s.Treasury = treasury - s.School - s.Neighbour
	return s, nil
}

// Story plays the three votes and checks the money after each.
func (a *app) Story(ctx context.Context) error {
	money := func(school, neighbour uint64) func(context.Context) error {
		return func(ctx context.Context) error {
			s, err := a.view(ctx)
			if err == nil && (s.School != school || s.Neighbour != neighbour) {
				err = fmt.Errorf("the school has %s and the neighbour %s", stage.Money(s.School), stage.Money(s.Neighbour))
			}
			return err
		}
	}
	// when waits until the last motion named has reached a state.
	when := func(status string, which ...int) func(context.Context) error {
		return func(ctx context.Context) error {
			var err error
			return errors.Join(stage.Until(ctx, func() bool {
				var s state
				if s, err = a.view(ctx); err != nil {
					return true
				}
				p := s.Motions[which[len(which)-1]].Ledger
				if status == "ready" {
					return p.Status == "timelock" && s.Now > p.TimelockEnd+margin
				}
				return string(p.Status) == status
			}), err)
		}
	}
	do := func(f func(context.Context, ...int) error, which ...int) func(context.Context) error {
		return func(ctx context.Context) error { return f(ctx, which...) }
	}
	run := func(i int) func(context.Context) error {
		return func(ctx context.Context) error { return a.execute(ctx, i) }
	}
	return a.Steps(ctx,
		stage.Step{Name: "propose", Do: do(a.propose, 0, 1, 2)},
		stage.Step{Name: "talk", Do: when("voting", 0, 1, 2)},
		stage.Step{Name: "outsider votes", Do: func(ctx context.Context) error { return a.outsider(ctx, 1) }, Refused: "outsider PROPOSAL_POWER"},
		stage.Step{Name: "vote", Do: do(a.vote, 0, 1, 2)},
		stage.Step{Name: "voting ends", Do: when("passed", 0, 1, 2)},
		stage.Step{Name: "queue", Do: do(a.queue, 0, 1, 2)},
		stage.Step{Name: "pause", Do: when("ready", 0, 1, 2)},
		stage.Step{Name: "set the budget", Do: run(0), Check: money(0, 0)},
		stage.Step{Name: "pay the school", Do: run(1), Check: money(3_000_00, 0)},
		stage.Step{Name: "pay the neighbour", Do: run(2), Refused: "grant BUDGET", Check: money(3_000_00, 0)},
	)
}
