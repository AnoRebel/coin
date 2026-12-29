// Package team is a small support team that shares one node, with a role for each
// person.
package team

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/anorebel/coin/examples/internal/stage"
	"github.com/anorebel/coin/sdk/go/arne"
)

//go:embed scene.html
var page string

// Scene is the team story.
var Scene = stage.Scene{
	ID: "team", Title: "A support team and its auditor",
	Summary: "A customer is owed money. The team talks about it, the owner pays, and an auditor looks over their shoulder, but only as far as the owner allows. You play all of them, and an intruder.",
	Page:    page, Command: command, New: func(s *stage.Stage) stage.Play { return &app{Stage: s, open: map[string]string{}} },
}

const (
	funds    = 500_00
	owed     = 35_00
	reported = "Customer 88 paid twice for order 77. Can we send $35 back?"
)

// The keys identify people to the node. Real ones must be long and random.
var keys = map[string]string{"halima": "demo-key-halima", "juma": "demo-key-juma", "grace": "demo-key-grace", "stranger": "a-guessed-key"}

// command starts the node with the team's roles.
func command(_ context.Context, l *stage.Launch) error {
	path := filepath.Join(l.Dir, "workspace.json")
	raw, err := json.Marshal(map[string]any{
		"members":    map[string]string{"halima": "owner", "juma": "member", "grace": "auditor"},
		"principals": map[string]string{keys["halima"]: "halima", keys["juma"]: "juma", keys["grace"]: "grace"},
	})
	if err != nil {
		return err
	}
	l.Args = append(l.Args, "--workspace", path)
	l.APIKey = keys["halima"]
	return os.WriteFile(path, raw, 0o600)
}

type app struct {
	*stage.Stage
	company, customer *arne.Wallet

	mu   sync.Mutex        // guards open
	open map[string]string // "payment": its hash, "grant": its ID, "audited": what Grace saw
}

func (a *app) Routes(mux *http.ServeMux) {
	for name, do := range map[string]func(context.Context) error{
		"report": a.report, "again": a.again, "pay": a.pay, "forge": a.forge, "intrude": a.intrude,
		"look": a.look, "grant": a.grant, "log": a.log,
	} {
		stage.Action(mux, "api/"+name, func(ctx context.Context, _ struct{}) (any, error) {
			defer a.Act()()
			return nil, do(ctx)
		})
	}
}

func (a *app) SetUp(ctx context.Context) error {
	wallets, err := a.Wallets(ctx, 2)
	if err != nil {
		return err
	}
	a.company, a.customer = wallets[0], wallets[1]
	if _, err := a.Issue(ctx, a.company, funds); err != nil {
		return err
	}
	a.Note(stage.Entry{
		Who: "Setup", Title: "Three people, three keys, three roles",
		Text: "Halima owns the company, Juma works in support, and Grace audits. The company's node knows them by their keys, and checks the role for every request.",
		CLI:  "arned devnet --ephemeral --workspace workspace.json",
		Wire: map[string]any{"members": map[string]string{"halima": "owner", "juma": "member", "grace": "auditor"}},
	})
	return nil
}

// as is the node, used with someone's own key.
func (a *app) as(who string) *arne.Client {
	client := *a.Node
	client.APIKey = keys[who]
	return &client
}

// request is for the parts of the API that the SDK does not cover.
func (a *app) request(ctx context.Context, who, method, path string, in any) (json.RawMessage, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, method, a.Node.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+keys[who])
	r.Header.Set("Content-Type", "application/json")
	response, err := a.Node.HTTP.Do(r)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	out, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err == nil && response.StatusCode >= 300 {
		err = fmt.Errorf("the node answered %d: %s", response.StatusCode, out)
	}
	return out, err
}

func (a *app) get(name string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.open[name]
}

func (a *app) set(name, value string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.open[name] = value
}

func curl(who, method, path, body string) string {
	text := "curl -H \"Authorization: Bearer $" + who + "_KEY\""
	if method != "GET" {
		text += " -X " + method + " \\\n  -H \"Content-Type: application/json\" -d '" + body + "'"
	}
	return text + " \\\n  \"$ARNE_API" + path + "\""
}

func (a *app) publish(ctx context.Context) (arne.ChannelPublishResult, error) {
	return a.as("juma").PublishMessage(ctx, "support", arne.ChannelMessage{ClientID: "ticket-88", Text: reported})
}

func (a *app) report(ctx context.Context) error {
	sent, err := a.publish(ctx)
	if err != nil {
		return err
	}
	a.set("reported", "yes")
	a.Note(stage.Entry{
		Who: "Juma, support", Title: "Wrote to the support channel",
		Text: "Juma did not say who is writing. The node knows it from the key, so nobody can write in somebody else's name.",
		CLI:  curl("JUMA", "POST", "/v1/channels/support/messages", `{"client_id":"ticket-88","text":"…"}`), Wire: sent,
	})
	return nil
}

// again is a phone that repeats a message because it saw no answer.
func (a *app) again(ctx context.Context) error {
	if a.get("reported") == "" {
		return errors.New("there is no message yet")
	}
	sent, err := a.publish(ctx)
	if err != nil {
		return err
	}
	if !sent.Duplicate {
		return errors.New("the message was stored twice")
	}
	a.set("again", "yes")
	a.Note(stage.Entry{
		Who: "Juma, support", Title: "Sent the message again. It is there once",
		Text: "The phone gave the message a number of its own. The node has seen that number, so it answers with the first message.",
		Wire: sent,
	})
	return nil
}

func (a *app) pay(ctx context.Context) error {
	if a.get("payment") != "" {
		return errors.New("this has been paid already")
	}
	receipt, err := a.Do(ctx, a.company, arne.TxTransfer, arne.Payment{To: a.customer.Address, Asset: stage.Dollars, Amount: owed}.Payload())
	if err != nil {
		return err
	}
	a.set("payment", receipt.Hash)
	a.Note(stage.Entry{
		Who: "Halima, owner", Title: "Sent " + stage.Money(owed) + " to the customer",
		Text: "Two things were needed: the company's signature on the payment, and a key that the node accepts payments from.", Wire: receipt,
	})
	if _, err := a.as("halima").PublishMessage(ctx, "support", arne.ChannelMessage{ClientID: "ticket-88-paid", Text: "Done. Payment " + receipt.Hash[:12] + "…"}); err != nil {
		return err
	}
	return nil
}

// refuse checks that the node said no in the expected way.
func (a *app) refuse(action, code string, err error, e stage.Entry) error {
	if err == nil {
		return errors.New("the node allowed it")
	}
	if !arne.IsCode(err, code) {
		return err
	}
	e.Wire = err.Error()
	a.Refuse(action, code, e)
	return nil
}

// forge is the auditor sending a payment that is signed correctly.
func (a *app) forge(ctx context.Context) error {
	tx, err := a.company.Build(ctx, a.Node, arne.TxTransfer, arne.Payment{To: a.customer.Address, Asset: stage.Dollars, Amount: owed}.Payload())
	if err != nil {
		return err
	}
	_, err = a.as("grace").SubmitTx(ctx, tx)
	return a.refuse("forge", "FORBIDDEN", err, stage.Entry{
		Who: "The node", Title: "Refused: an auditor cannot pay",
		Text: "Suppose Grace found a signed payment. The signature is good, but Grace's key may only read, so the node does not even take it.",
	})
}

func (a *app) intrude(ctx context.Context) error {
	_, err := a.as("stranger").Messages(ctx, "support", 0, 10)
	return a.refuse("intrude", "UNAUTHORIZED", err, stage.Entry{
		Who: "The node", Title: "Refused: nobody knows this key",
		Text: "Without a key from the team, the channel cannot be read or written.",
		CLI:  curl("GUESSED", "GET", "/v1/channels/support/messages", ""),
	})
}

// look is the auditor opening the payment.
func (a *app) look(ctx context.Context) error {
	hash := a.get("payment")
	if hash == "" {
		return errors.New("there is no payment yet")
	}
	detail, err := a.as("grace").Transfer(ctx, hash)
	cli := curl("GRACE", "GET", "/v1/transfers/"+hash, "")
	if err != nil {
		return a.refuse("look", "AUDIT_SCOPE", err, stage.Entry{
			Who: "The node", Title: "Refused: this is outside the audit",
			Text: "Being the auditor is not enough. Somebody has to say which money the audit is about, and for how long.", CLI: cli,
		})
	}
	a.set("audited", stage.Money(detail.Amount))
	a.Note(stage.Entry{
		Who: "Grace, auditor", Title: "Read the payment of " + stage.Money(detail.Amount),
		Text: "Now it is allowed. Grace sees this from the company's node, with a key that cannot change anything.", CLI: cli, Wire: detail,
	})
	return nil
}

func (a *app) grant(ctx context.Context) error {
	if a.get("grant") != "" {
		return errors.New("the auditor has access already")
	}
	now := time.Now().Unix()
	in := map[string]any{"auditor": "grace", "assets": []string{stage.Dollars}, "from": now - 60, "until": now + 90*86400, "purpose": "Refunds, fourth quarter"}
	body, _ := json.Marshal(in)
	out, err := a.request(ctx, "halima", http.MethodPost, "/v1/audit/grants", in)
	if err != nil {
		return err
	}
	a.set("grant", "yes")
	a.Note(stage.Entry{
		Who: "Halima, owner", Title: "Let Grace read dollar payments for 90 days",
		Text: "Access to other money is not included, and this one ends by itself.",
		CLI:  curl("HALIMA", "POST", "/v1/audit/grants", string(body)), Wire: out,
	})
	return nil
}

func (a *app) log(ctx context.Context) error {
	out, err := a.request(ctx, "halima", http.MethodGet, "/v1/workspace/audit?limit=100", nil)
	if err != nil {
		return err
	}
	a.set("log", string(out))
	a.Note(stage.Entry{
		Who: "Halima, owner", Title: "Read who tried what",
		Text: "The node wrote down the attempts that need a permission, also the ones it refused. This file is a plain log: whoever can write to the node's disk can change it, so copy it to another place.",
		CLI:  curl("HALIMA", "GET", "/v1/workspace/audit?limit=100", ""), Wire: out,
	})
	return nil
}

// Book does nothing: Halima waits for the result of the payment.
func (a *app) Book(arne.Receipt, string) {}

type state struct {
	Company  string                `json:"account"`
	Funds    uint64                `json:"funds"`
	Customer uint64                `json:"customer"`
	Messages []arne.ChannelMessage `json:"messages"`
	Done     map[string]string     `json:"done"`
}

func (a *app) View(ctx context.Context) (any, error) { return a.view(ctx) }

func (a *app) view(ctx context.Context) (s state, err error) {
	s = state{Company: a.company.Address, Done: map[string]string{}}
	a.mu.Lock()
	for name, value := range a.open {
		s.Done[name] = value
	}
	a.mu.Unlock()
	channel, err := a.as("juma").Messages(ctx, "support", 0, 50)
	if err != nil {
		return s, err
	}
	s.Messages = channel.Items
	if s.Funds, err = a.Balance(ctx, a.company); err != nil {
		return s, err
	}
	s.Customer, err = a.Balance(ctx, a.customer)
	return s, err
}

// Story plays the ticket, with everyone who tries more than they may.
func (a *app) Story(ctx context.Context) error {
	has := func(messages int, customer uint64) func(context.Context) error {
		return func(ctx context.Context) error {
			s, err := a.view(ctx)
			if err == nil && (len(s.Messages) != messages || s.Customer != customer || s.Funds != funds-customer) {
				err = fmt.Errorf("%d messages, the customer has %s", len(s.Messages), stage.Money(s.Customer))
			}
			return err
		}
	}
	return a.Steps(ctx,
		stage.Step{Name: "report", Do: a.report, Check: has(1, 0)},
		stage.Step{Name: "report again", Do: a.again, Check: has(1, 0)},
		stage.Step{Name: "pay", Do: a.pay, Check: has(2, owed)},
		stage.Step{Name: "auditor pays", Do: a.forge, Refused: "forge FORBIDDEN", Check: has(2, owed)},
		stage.Step{Name: "intruder", Do: a.intrude, Refused: "intrude UNAUTHORIZED"},
		stage.Step{Name: "auditor looks", Do: a.look, Refused: "look AUDIT_SCOPE"},
		stage.Step{Name: "grant", Do: a.grant},
		stage.Step{Name: "auditor looks again", Do: a.look, Check: func(context.Context) error {
			if a.get("audited") != stage.Money(owed) {
				return errors.New("the auditor saw something else")
			}
			return nil
		}},
		stage.Step{Name: "log", Do: a.log, Check: func(context.Context) error {
			if !bytes.Contains([]byte(a.get("log")), []byte("denied")) {
				return errors.New("the refusals are not in the log")
			}
			return nil
		}},
	)
}
