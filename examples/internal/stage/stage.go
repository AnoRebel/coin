// Package stage runs the use-case simulations: each one gets a throwaway node, a
// web page, signed webhooks, and a log of what just happened.
//
// A simulation is an ordinary client. It starts `arned devnet` as a separate
// process and then uses only the public API, the Go SDK, and the arned command.
// The people and the money are made up. The transactions are not.
package stage

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anorebel/coin/sdk/go/arne"
)

const (
	Network = "arne:devnet"
	Dollars = "usd:devnet" // two decimals; the bank issues it
)

// Scene is one use case.
type Scene struct {
	ID, Title, Summary string
	Page               string // the scene's part of the page: markup and a script
	New                func(*Stage) Play
	// Command changes how the scene's network is run. It gets the usual `arned
	// devnet` arguments. Nil keeps them.
	Command func(context.Context, *Launch) error
}

// Launch is a network about to be started.
type Launch struct {
	Arned, Dir, Address, Mnemonic string
	Args                          []string
	APIKey                        string // sent with the program's own requests
}

// Play is a scene that is running.
type Play interface {
	SetUp(context.Context) error
	Routes(*http.ServeMux)             // the page's buttons, under api/; see Action
	View(context.Context) (any, error) // everything the page shows
	Book(receipt arne.Receipt, how string)
	Story(context.Context) error // plays every step and checks the results
}

// Entry is one line of "what just happened".
type Entry struct {
	Who   string `json:"who"`
	Title string `json:"title"`
	Text  string `json:"text"`
	CLI   string `json:"cli,omitempty"`  // the same step from a terminal
	Wire  any    `json:"wire,omitempty"` // what went over the network
}

// Stage is what a scene runs on.
type Stage struct {
	Node *arne.Client
	Bank *arne.Wallet // account 0 of the devnet: it issues the demo dollars
	Dir  string       // a private directory, removed with the scene

	ctx     context.Context // ends with the scene
	arned   string
	hookKey string
	play    Play
	pages   http.Handler

	acting  sync.Mutex // see Act
	mu      sync.Mutex // guards everything below; never held while calling the play
	seen    map[string]bool
	waiting map[string]bool // transactions without a result yet
	refused map[string]bool // refusals so far, as "action CODE"
	log     []Entry
}

// open starts a node and sets the scene up. stop ends both.
func open(ctx context.Context, scene Scene, arned, hook string) (_ *Stage, stop func(), err error) {
	bank, mnemonic, err := arne.NewWallet(Network)
	if err != nil {
		return nil, nil, err
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "arne-"+scene.ID+"-")
	if err != nil {
		return nil, nil, err
	}
	var node *arne.Client
	var stopNode func()
	for range 3 { // another program can take the free port first
		launch := &Launch{Arned: arned, Dir: dir, Mnemonic: mnemonic}
		node, stopNode, err = startNode(ctx, scene, launch, bank.Address, hook, hex.EncodeToString(seed))
		if !errors.Is(err, errPort) {
			break
		}
	}
	if err != nil {
		os.RemoveAll(dir)
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	stop = func() { cancel(); stopNode(); os.RemoveAll(dir) }
	s := &Stage{
		Node: node, Bank: bank, Dir: dir, ctx: ctx, arned: arned,
		seen: map[string]bool{}, waiting: map[string]bool{}, refused: map[string]bool{},
		hookKey: hex.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)),
	}
	s.play = scene.New(s)
	if err := s.play.SetUp(ctx); err != nil {
		stop()
		return nil, nil, err
	}
	s.pages = s.routes()
	return s, stop, nil
}

var errPort = errors.New("the node stopped while starting")

// startNode runs a throwaway network and waits until it answers.
func startNode(ctx context.Context, scene Scene, l *Launch, bank, hook, hookSeed string) (*arne.Client, func(), error) {
	path, err := exec.LookPath(l.Arned)
	if err != nil {
		return nil, nil, fmt.Errorf("arned not found: run `make install`, or name it with --arned (%w)", err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	l.Address = probe.Addr().String()
	probe.Close()
	// Other users of this computer can read a command line. These keys are thrown
	// away with the network; never pass real ones like this.
	l.Args = []string{"devnet", "--ephemeral", "--log-level", "error", "--listen", l.Address,
		"--mnemonic", l.Mnemonic, "--webhook", hook, "--webhook-key", hookSeed}
	if scene.Command != nil {
		if err := scene.Command(ctx, l); err != nil {
			return nil, nil, err
		}
	}
	cmd := exec.Command(path, l.Args...)
	cmd.Env = append(os.Environ(), "ARNE_MNEMONIC="+l.Mnemonic)
	errs := &problems{}
	cmd.Stderr = errs
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	stop := func() {
		errs.stopping.Store(true) // CometBFT reports its own shutdown as errors
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
	client := arne.New("http://" + l.Address)
	client.APIKey = l.APIKey
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); {
		// Only this network's genesis pays this bank, so it is not somebody else's node.
		if account, err := client.Account(ctx, bank); err == nil && account.Balances[arne.NativeAsset(Network)] > 0 {
			return client, stop, nil
		}
		select {
		case <-ctx.Done():
			stop()
			return nil, nil, ctx.Err()
		case <-exited:
			return nil, nil, errPort
		case <-time.After(200 * time.Millisecond):
		}
	}
	stop()
	return nil, nil, errors.New("the node did not start in time")
}

// Note adds a line to the log.
func (s *Stage) Note(e Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, e)
}

// Wallets makes n wallets and gives each a little ARCE for network fees.
func (s *Stage) Wallets(ctx context.Context, n int) ([]*arne.Wallet, error) {
	wallets := make([]*arne.Wallet, n)
	for i := range wallets {
		var err error
		if wallets[i], _, err = arne.NewWallet(Network); err != nil {
			return nil, err
		}
	}
	return wallets, s.Fees(ctx, wallets...)
}

// Fees gives each wallet 1 ARCE for network fees.
func (s *Stage) Fees(ctx context.Context, wallets ...*arne.Wallet) error {
	var fees arne.Batch
	for _, wallet := range wallets {
		fees.Items = append(fees.Items, arne.BatchItem{To: wallet.Address, Asset: arne.NativeAsset(Network), Amount: 100_000_000})
	}
	if _, err := s.Do(ctx, s.Bank, arne.TxBatch, fees.Payload()); err != nil {
		return fmt.Errorf("fee money: %w", err)
	}
	return nil
}

// Issue is the bank creating dollars for someone who paid it a deposit.
func (s *Stage) Issue(ctx context.Context, to *arne.Wallet, cents uint64) (arne.Receipt, error) {
	return s.Do(ctx, s.Bank, arne.TxMint, map[string]any{"asset": Dollars, "to": to.Address, "amount": cents})
}

// Balance is someone's dollars, from the ledger.
func (s *Stage) Balance(ctx context.Context, w *arne.Wallet) (uint64, error) {
	account, err := s.Node.Account(ctx, w.Address)
	return account.Balances[Dollars], err
}

// Do sends a transaction and waits for its result.
func (s *Stage) Do(ctx context.Context, w *arne.Wallet, typ string, payload map[string]any) (arne.Receipt, error) {
	receipt, err := w.SendAndWait(ctx, s.Node, typ, payload)
	if err == nil && !receipt.Success {
		err = fmt.Errorf("%s: %s", receipt.Code, receipt.Error)
	}
	return receipt, err
}

// Try is a dry run: the network says whether it would accept the transaction, and
// nothing is sent or charged. The code is empty if it would.
func (s *Stage) Try(ctx context.Context, w *arne.Wallet, typ string, payload map[string]any) (code string, trial arne.Receipt, err error) {
	trial, err = w.Simulate(ctx, s.Node, typ, payload)
	if err == nil && !trial.Success {
		code = string(trial.Code)
	}
	return code, trial, err
}

// Send signs and sends a transaction, and returns at once. The result arrives at
// the play's Book.
//
// booked is called with the hash before sending. If the reply is then lost, the
// payment stays booked and is looked up by its hash, never signed again: that
// would pay twice. undo is called if the node certainly refused it.
func (s *Stage) Send(ctx context.Context, w *arne.Wallet, typ string, payload map[string]any, booked func(hash string), undo func()) error {
	tx, err := w.Build(ctx, s.Node, typ, payload)
	if err != nil {
		return err
	}
	hash, err := tx.Hash()
	if err != nil {
		return err
	}
	booked(hash)
	if _, err := s.Node.SubmitTx(ctx, tx); err != nil && arne.Refused(err) {
		undo()
		return err
	}
	go s.lookUp(hash)
	return nil
}

// Act starts an action and returns what ends it. Actions take turns, so no two
// use the same nonce.
func (s *Stage) Act() func() {
	s.acting.Lock()
	return s.acting.Unlock
}

// Attempt asks the network first, so that a refusal costs nothing, and then
// sends. done is logged if the transaction was sent, and why explains a refusal.
// A refusal is part of the story, not an error.
func (s *Stage) Attempt(ctx context.Context, w *arne.Wallet, typ string, payload map[string]any, action string, done Entry, why string) error {
	s.mu.Lock()
	busy := len(s.waiting) > 0
	s.mu.Unlock()
	if busy {
		return errors.New("wait for the last transaction to finish")
	}
	code, trial, err := s.Try(ctx, w, typ, payload)
	if err != nil {
		return err
	}
	if code != "" {
		s.Refuse(action, code, Entry{Who: "Network", Title: "Refused: " + code, Text: why, CLI: done.CLI, Wire: trial})
		return nil
	}
	var sent string
	if err := s.Send(ctx, w, typ, payload, func(hash string) { sent = hash; s.wait(hash, true) }, func() { s.wait(sent, false) }); err != nil {
		return err
	}
	s.Note(done)
	return nil
}

func (s *Stage) wait(hash string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.waiting[hash] = true
	} else {
		delete(s.waiting, hash)
	}
}

// Refuse logs that something was refused, as it should be.
func (s *Stage) Refuse(action, code string, e Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refused[action+" "+code] = true
	s.log = append(s.log, e)
}

// lookUp asks for a receipt if the webhook does not bring it in time.
func (s *Stage) lookUp(hash string) {
	ctx, cancel := context.WithTimeout(s.ctx, time.Hour)
	defer cancel()
	select {
	case <-ctx.Done():
		return
	case <-time.After(8 * time.Second):
	}
	s.mu.Lock()
	seen := s.seen[hash]
	s.mu.Unlock()
	if seen {
		return
	}
	if receipt, err := s.Node.WaitReceipt(ctx, hash); err == nil {
		s.deliver(receipt, "The system asked the node for the result, because no webhook had arrived.")
	}
}

// webhook takes a delivery from the node. Anyone can post here, so it counts only
// with the node's signature.
func (s *Stage) webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err == nil {
		_, err = arne.VerifyWebhookRequest(r.Header, body, s.hookKey, time.Now(), 0)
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
		s.deliver(event.Data.Receipt, "The node called the system's webhook. The signature was checked before anything was booked.")
	}
}

// deliver passes each result on once. Deliveries can repeat.
func (s *Stage) deliver(receipt arne.Receipt, how string) {
	// A failure that cost no fee is not final: the transaction can still be included.
	final := receipt.Success || receipt.Fee > 0
	s.mu.Lock()
	repeat, ours := s.seen[receipt.Hash], s.waiting[receipt.Hash]
	if final {
		s.seen[receipt.Hash] = true
	}
	s.mu.Unlock()
	if !final || repeat {
		return
	}
	if ours && !receipt.Success {
		s.Note(Entry{Who: "Network", Title: "Refused: " + string(receipt.Code), Text: how + " Only the fee was charged.", Wire: receipt})
	}
	s.play.Book(receipt, how)
	s.wait(receipt.Hash, false)
}

// CLI runs an arned command against this scene's node.
func (s *Stage) CLI(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, s.arned, args...)
	cmd.Env = append(os.Environ(), "ARNE_API="+s.Node.BaseURL)
	out, err := cmd.Output()
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		err = fmt.Errorf("arned %s: %s", args[0], failed.Stderr)
	}
	return string(out), err
}

// Daemon runs an arned command until the scene ends, and passes on each line it
// prints.
func (s *Stage) Daemon(env []string, line func(string), args ...string) error {
	cmd := exec.CommandContext(s.ctx, s.arned, args...)
	cmd.Env = append(os.Environ(), env...)
	out, in, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = in, in
	err = cmd.Start()
	in.Close()
	if err != nil {
		out.Close()
		return err
	}
	go func() {
		defer out.Close()
		for lines := bufio.NewScanner(out); lines.Scan(); {
			line(lines.Text())
		}
		_ = cmd.Wait()
	}()
	return nil
}

// Done is closed when the scene ends.
func (s *Stage) Done() <-chan struct{} { return s.ctx.Done() }

// problems passes on what a node prints, without CometBFT's info and debug lines.
type problems struct {
	rest     []byte
	stopping atomic.Bool
}

func (p *problems) Write(b []byte) (int, error) {
	p.rest = append(p.rest, b...)
	for {
		end := bytes.IndexByte(p.rest, '\n')
		if end < 0 {
			return len(b), nil
		}
		if line := p.rest[:end+1]; !p.stopping.Load() && !bytes.HasPrefix(line, []byte("I[")) && !bytes.HasPrefix(line, []byte("D[")) {
			_, _ = os.Stderr.Write(line)
		}
		p.rest = p.rest[end+1:]
	}
}

type state struct {
	Node   string  `json:"node"`
	Height uint64  `json:"height"`
	Log    []Entry `json:"log"`
	Play   any     `json:"play"`

	Waiting bool            `json:"waiting"`
	Refused map[string]bool `json:"refused"`
}

func (s *Stage) view(ctx context.Context) (state, error) {
	status, err := s.Node.Status(ctx)
	if err != nil {
		return state{}, err
	}
	play, err := s.play.View(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	return state{
		Node: s.Node.BaseURL, Height: status.Height, Log: append([]Entry{}, s.log...), Play: play,
		Waiting: len(s.waiting) > 0, Refused: maps.Clone(s.refused),
	}, err
}

func (s *Stage) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		view, err := s.view(r.Context())
		reply(w, view, err)
	})
	mux.HandleFunc("GET /api/public", func(w http.ResponseWriter, r *http.Request) {
		detail, err := s.Node.Transfer(r.Context(), r.URL.Query().Get("ref"))
		reply(w, detail, err)
	})
	mux.HandleFunc("POST /hook", s.webhook)
	s.play.Routes(mux)
	return mux
}

// Action adds a button's endpoint, such as api/pay. It takes JSON only, which a page from another
// site cannot send without permission.
func Action[T any](mux *http.ServeMux, name string, do func(context.Context, T) (any, error)) {
	mux.HandleFunc("POST /"+name, func(w http.ResponseWriter, r *http.Request) {
		var in T
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "send JSON", http.StatusUnsupportedMediaType)
			return
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
			reply(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		out, err := do(ctx, in)
		reply(w, out, err)
	})
}

func reply(w http.ResponseWriter, body any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		body = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(body)
}

// Step is one step of a story.
type Step struct {
	Name    string
	Do      func(context.Context) error
	Refused string // the refusal it must end in, as "action CODE"; empty for none
	Check   func(context.Context) error
}

// Steps plays a story. After each step it waits for the result, compares the
// refusals with what was expected, and runs the step's check.
func (s *Stage) Steps(ctx context.Context, steps ...Step) error {
	refusals := func() map[string]bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return maps.Clone(s.refused)
	}
	for _, step := range steps {
		before := refusals()
		err := step.Do(ctx)
		if err == nil {
			err = Until(ctx, func() bool {
				s.mu.Lock()
				defer s.mu.Unlock()
				return len(s.waiting) == 0
			})
		}
		if after := refusals(); err == nil && (step.Refused != "" && !after[step.Refused] || step.Refused == "" && len(after) != len(before)) {
			err = fmt.Errorf("expected refusal %q, have %v", step.Refused, after)
		}
		if err == nil && step.Check != nil {
			err = step.Check(ctx)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", step.Name, err)
		}
	}
	return nil
}

// Until waits for the results of a step in a story.
func Until(ctx context.Context, done func() bool) error {
	for !done() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil
}
