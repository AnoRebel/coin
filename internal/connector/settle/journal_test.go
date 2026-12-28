package settle

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/connector/limits"
	"github.com/anorebel/coin/sdk/go/arne"
)

// chain is a fake node that includes what it receives, like a real one.
type chain struct {
	fakeNode
	loseReply bool   // take the transaction, then fail the request
	hold      bool   // take the transaction, but do not include it yet
	reject    bool   // include it as failed
	replayed  string // the answer to a second copy that a proxy sent
}

func (c *chain) SubmitTx(ctx context.Context, tx arne.Tx) (string, error) {
	hash, err := tx.Hash()
	if err != nil {
		return "", err
	}
	if c.err != nil {
		return "", c.err
	}
	if tx.Nonce != c.nonce {
		return "", &arne.Error{Status: 400, Code: "BAD_NONCE"}
	}
	if !c.hold {
		c.submitted = append(c.submitted, tx)
		c.receipts[hash] = arne.Receipt{Hash: hash, Success: !c.reject, Code: "X", Fee: 1000}
		c.nonce++
	}
	if c.replayed != "" {
		return "", &arne.Error{Status: 400, Code: c.replayed}
	}
	if c.loseReply {
		return "", errors.New("connection reset")
	}
	return hash, nil
}

func journaled(t *testing.T) (*Pipeline, *chain) {
	node := &chain{fakeNode: fakeNode{receipts: map[string]arne.Receipt{}}}
	p, _ := pipeline(t, node)
	var err error
	if p.Journal, err = OpenJournal(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	return p, node
}

func exposure(p *Pipeline) uint64 { return p.Limits.Exposure("tzs:devnet") }

func TestSameMessageIsPaidOnce(t *testing.T) {
	p, node := journaled(t)
	first, err := p.Settle(context.Background(), pacs008(t))
	if err != nil || first.Duplicate {
		t.Fatalf("first: %+v %v", first, err)
	}
	again, err := p.Settle(context.Background(), pacs008(t))
	if err != nil || !again.Duplicate || again.Hash != first.Hash {
		t.Fatalf("again: %+v %v", again, err)
	}
	changed := bytes.Replace(pacs008(t), []byte("1500.50"), []byte("1500.51"), 1)
	if _, err := p.Settle(context.Background(), changed); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("same IDs, other amount: %v", err)
	}
	if len(node.submitted) != 1 || exposure(p) != 150_050 {
		t.Fatalf("%d payments, exposure %d", len(node.submitted), exposure(p))
	}
	next := bytes.Replace(pacs008(t), []byte("ARNE-MSG-0001"), []byte("ARNE-MSG-0002"), 1)
	if _, err := p.Settle(context.Background(), next); err != nil || len(node.submitted) != 2 {
		t.Fatalf("new message: %v, %d payments", err, len(node.submitted))
	}
}

func TestLostReplyIsNotPaidTwice(t *testing.T) {
	p, node := journaled(t)
	node.loseReply = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatalf("lost reply: %v", err)
	}
	if exposure(p) != 150_050 {
		t.Fatalf("exposure released for a payment that may have moved: %d", exposure(p))
	}
	node.loseReply = false
	if result, err := p.Settle(context.Background(), pacs008(t)); err != nil || !result.Duplicate {
		t.Fatalf("retry: %+v %v", result, err)
	}
	if len(node.submitted) != 1 {
		t.Fatalf("%d payments", len(node.submitted))
	}
}

func TestOpenPaymentIsResentUnchanged(t *testing.T) {
	p, node := journaled(t)
	node.hold = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatalf("held: %v", err)
	}
	// Another payment waits: it must not take the open one's nonce.
	other := bytes.Replace(pacs008(t), []byte("ARNE-MSG-0001"), []byte("ARNE-MSG-0002"), 1)
	if _, err := p.Settle(context.Background(), other); !errors.Is(err, ErrPending) {
		t.Fatalf("other: %v", err)
	}
	node.hold, p.Confirm = false, 5*time.Second
	if _, err := p.Settle(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if len(node.submitted) != 2 || node.submitted[0].Nonce != 0 || node.submitted[1].Nonce != 1 {
		t.Fatalf("submitted %+v", node.submitted)
	}
}

func TestExpiredPaymentIsClosedOnlyWhenItCannotLand(t *testing.T) {
	p, node := journaled(t)
	node.hold = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	p.Now = func() time.Time { return time.Unix(1_700_100_000, 0) }
	node.nonce = 1 // the nonce was used, and the receipt is unknown
	if _, err := p.resolve(context.Background(), ""); !errors.Is(err, ErrPending) {
		t.Fatalf("used nonce: %v", err)
	}
	// The local clock is past the expiry but the node is still catching up.
	if _, err := p.resolve(context.Background(), ""); !errors.Is(err, ErrPending) {
		t.Fatalf("node behind: %v", err)
	}
	node.time = 1_700_100_000
	if _, err := p.resolve(context.Background(), ""); err != nil || exposure(p) != 0 {
		t.Fatalf("expired: %v, exposure %d", err, exposure(p))
	}
}

// snapshot is a node that started from a snapshot: it has the ledger's record of
// transfers but no old receipts.
type snapshot struct{ *chain }

func (snapshot) Receipt(context.Context, string) (arne.Receipt, error) {
	return arne.Receipt{}, &arne.Error{Status: 404, Code: "TX_NOT_FOUND"}
}

func TestLedgerRecordDecidesWithoutAReceipt(t *testing.T) {
	p, node := journaled(t)
	node.loseReply = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	p.Node, node.time = snapshot{node}, 2_000_000_000
	if result, err := p.Settle(context.Background(), pacs008(t)); err != nil || !result.Duplicate {
		t.Fatalf("made payment: %+v %v", result, err)
	}
	if len(node.submitted) != 1 || exposure(p) != 150_050 {
		t.Fatalf("%d payments, exposure %d", len(node.submitted), exposure(p))
	}
}

// settle closes payments that run opened, and run's saved exposure must follow.
func TestSharedJournalKeepsSavedExposureRight(t *testing.T) {
	for _, test := range []struct {
		name   string
		reject bool
		crash  bool // run stopped before it saved the exposure
		want   uint64
	}{{"failed", true, false, 0}, {"paid", false, false, 150_050}, {"paid after a crash", false, true, 150_050}} {
		t.Run(test.name, func(t *testing.T) {
			run, node := journaled(t)
			run.Save = func(*limits.Book) error { return nil }
			node.hold = true
			if _, err := run.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
				t.Fatal(err)
			}
			if test.crash {
				_, run.Limits = pipeline(t, node)
			}
			once, _ := pipeline(t, node)
			once.Journal, once.Confirm = run.Journal, 5*time.Second
			node.hold, node.reject = false, test.reject
			if _, err := once.resolve(context.Background(), ""); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := run.resolve(context.Background(), ""); err != nil || exposure(run) != test.want {
					t.Fatalf("%v, exposure %d, want %d", err, exposure(run), test.want)
				}
			}
			if left, _ := filepath.Glob(filepath.Join(run.Journal.dir, "*.release")); len(left) > 0 {
				t.Fatal("note not removed")
			}
		})
	}
}

func TestFailedPaymentReleasesExposure(t *testing.T) {
	p, node := journaled(t)
	node.reject = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrFailed) || exposure(p) != 0 {
		t.Fatalf("failed: %v, exposure %d", err, exposure(p))
	}
}

// A proposer can include an executed transaction again. Its failure on the used
// nonce costs nothing and says nothing about the payment.
func TestReceiptThatCostNothingIsNotFinal(t *testing.T) {
	p, node := journaled(t)
	node.loseReply = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	for hash := range node.receipts {
		node.receipts[hash] = arne.Receipt{Hash: hash, Code: "BAD_NONCE"}
	}
	node.loseReply = false
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatalf("replayed: %v", err)
	}
	if len(node.submitted) != 1 || exposure(p) != 150_050 {
		t.Fatalf("%d payments, exposure %d", len(node.submitted), exposure(p))
	}
}

func TestJournalAdmitsOnePaymentAtATime(t *testing.T) {
	p, node := journaled(t)
	other, err := OpenJournal(p.Journal.dir)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := other.lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) || len(node.submitted) != 0 {
		t.Fatalf("locked journal: %v, %d payments", err, len(node.submitted))
	}
	unlock()
	if _, err := p.Settle(context.Background(), pacs008(t)); err != nil {
		t.Fatal(err)
	}
}

func TestUnreadableEntryStopsPayments(t *testing.T) {
	p, node := journaled(t)
	if err := os.WriteFile(filepath.Join(p.Journal.dir, "x.open.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) || len(node.submitted) != 0 {
		t.Fatalf("%v, %d payments", err, len(node.submitted))
	}
}

func TestAnotherWalletDoesNotCloseOrRepayAnEntry(t *testing.T) {
	p, node := journaled(t)
	node.loseReply = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	node.loseReply = false
	wallet, err := arne.WalletFromMnemonic(mnemonic, "", "arne:devnet", 9)
	if err != nil {
		t.Fatal(err)
	}
	p.Wallet = wallet
	if result, err := p.Settle(context.Background(), pacs008(t)); err != nil || !result.Duplicate || len(node.submitted) != 1 {
		t.Fatalf("%+v %v, %d payments", result, err, len(node.submitted))
	}
}

// A crash after the journal entry was written loses the reservation from memory
// and maybe from disk. So does another connector opening the entry.
func TestResumedPaymentHoldsItsExposureOnce(t *testing.T) {
	p, node := journaled(t)
	node.hold = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	next, book := pipeline(t, node)
	next.Journal, next.Now = p.Journal, p.Now
	for range 2 {
		if _, err := next.resolve(context.Background(), ""); !errors.Is(err, ErrPending) || book.Exposure("tzs:devnet") != 150_050 {
			t.Fatalf("resumed: %v, exposure %d", err, book.Exposure("tzs:devnet"))
		}
	}
	node.hold, node.reject = false, true
	next.Confirm = 5 * time.Second
	if _, err := next.resolve(context.Background(), ""); err != nil || book.Exposure("tzs:devnet") != 0 {
		t.Fatalf("failed: %v, exposure %d", err, book.Exposure("tzs:devnet"))
	}
}

// A shared journal must not let one connector release another's reservation.
func TestReservationsOfTwoConnectorsDiffer(t *testing.T) {
	p, node := journaled(t)
	first, err := p.Settle(context.Background(), pacs008(t))
	if err != nil {
		t.Fatal(err)
	}
	other, _ := pipeline(t, node)
	other.Journal = p.Journal
	second, err := other.Settle(context.Background(), bytes.Replace(pacs008(t), []byte("ARNE-MSG-0001"), []byte("ARNE-MSG-0002"), 1))
	if err != nil || second.Reservation == first.Reservation {
		t.Fatalf("%v: %s and %s", err, first.Reservation, second.Reservation)
	}
}

// With base_fee zero an executed failure costs nothing either.
func TestFailureOnANetworkWithoutFeesIsFinal(t *testing.T) {
	p, node := journaled(t)
	node.loseReply = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	for hash := range node.receipts {
		node.receipts[hash] = arne.Receipt{Hash: hash, Code: "INSUFFICIENT_FUNDS"}
	}
	// It may have failed on its fee, and then it can still run.
	if _, err := p.resolve(context.Background(), ""); !errors.Is(err, ErrPending) {
		t.Fatalf("closed before the expiry: %v", err)
	}
	node.time = uint64(p.now().Unix()) + 100_000
	if _, err := p.resolve(context.Background(), ""); err != nil || exposure(p) != 0 {
		t.Fatalf("%v, exposure %d", err, exposure(p))
	}
}

// A payment whose exposure could not be saved once is saved on the next try.
func TestExposureIsSavedAfterAFailedSave(t *testing.T) {
	once, node := journaled(t)
	node.hold = true
	if _, err := once.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	run, _ := pipeline(t, node)
	run.Journal, run.Confirm = once.Journal, 5*time.Second
	saves, saved := 0, uint64(0)
	run.Save = func(*limits.Book) error {
		if saves++; saves == 1 {
			return errors.New("disk full")
		}
		saved = exposure(run)
		return nil
	}
	node.hold = false
	if _, err := run.resolve(context.Background(), ""); !errors.Is(err, ErrPending) {
		t.Fatalf("failed save: %v", err)
	}
	if _, err := run.resolve(context.Background(), ""); err != nil || saved != 150_050 {
		t.Fatalf("%v, saved exposure %d", err, saved)
	}
}

func TestJournalInADirectoryNamedLikeAPattern(t *testing.T) {
	j := &Journal{dir: filepath.Join(t.TempDir(), "bank[eu]")}
	if err := os.Mkdir(j.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(j.dir, "x.open.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if paths, err := j.files(".open.json"); err != nil || len(paths) != 1 {
		t.Fatalf("%v %v", paths, err)
	}
}

// A proxy that loses the reply can send the request again. The answer to the copy
// says nothing about the payment, which was made.
func TestReplayedSubmitIsNotPaidTwice(t *testing.T) {
	for _, code := range []string{"BAD_NONCE", "EXPIRED", "RATE_LIMITED", "MEMPOOL_CONFLICT", "UNAUTHORIZED", "FORBIDDEN", "HTTP_ERROR"} {
		p, node := journaled(t)
		node.replayed = code
		if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
			t.Fatalf("%s: %v", code, err)
		}
		node.replayed = ""
		result, err := p.Settle(context.Background(), pacs008(t))
		if err != nil || !result.Duplicate || len(node.submitted) != 1 || exposure(p) != 150_050 {
			t.Fatalf("%s: %+v %v, %d payments, exposure %d", code, result, err, len(node.submitted), exposure(p))
		}
	}
}

// A node on another chain, or one that does not say how recent its answer is,
// must not close a payment.
func TestMissingTransferNeedsItsBlockTime(t *testing.T) {
	const expires = 1_700_000_700
	for _, c := range []struct {
		err   error
		never bool
	}{
		{&arne.Error{Status: 404, Code: "TRANSFER_NOT_FOUND", Chain: "arne-devnet-1", BlockTime: expires + 1}, true},
		{&arne.Error{Status: 404, Code: "TRANSFER_NOT_FOUND", Chain: "arne-devnet-1", BlockTime: expires}, false},
		{&arne.Error{Status: 404, Code: "TRANSFER_NOT_FOUND", Chain: "other", BlockTime: expires + 1}, false},
		{&arne.Error{Status: 404, Code: "TRANSFER_NOT_FOUND"}, false},
		{&arne.Error{Status: 404, Code: "HTTP_ERROR", Chain: "arne-devnet-1", BlockTime: expires + 1}, false},
		{errors.New("timeout"), false},
	} {
		p := &Pipeline{Node: missing{err: c.err}}
		if paid, never := p.onLedger(context.Background(), arne.Tx{Chain: "arne-devnet-1", ExpiresAt: expires}, Result{Hash: "h"}); paid || never != c.never {
			t.Errorf("%+v: paid %v, never %v", c.err, paid, never)
		}
	}
}

type missing struct {
	Node
	err error
}

func (m missing) Transfer(context.Context, string) (arne.TransferDetail, error) {
	return arne.TransferDetail{}, m.err
}

// A node that is behind can refuse a payment that another one accepted, and an
// unknown server can answer anything.
func TestRefusalIsNotFinalUntilExpiry(t *testing.T) {
	p, node := journaled(t)
	node.replayed = "INSUFFICIENT_FUNDS" // accepted, then refused when a proxy sent it again
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	node.replayed = ""
	if result, err := p.Settle(context.Background(), pacs008(t)); err != nil || !result.Duplicate || len(node.submitted) != 1 {
		t.Fatalf("%+v %v, %d payments", result, err, len(node.submitted))
	}

	p, node = journaled(t)
	node.err = &arne.Error{Status: 400, Code: "INSUFFICIENT_FUNDS"}
	for range 2 {
		if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) || exposure(p) != 150_050 {
			t.Fatalf("before the expiry: %v, exposure %d", err, exposure(p))
		}
	}
	node.time = 2_000_000_000
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrFailed) || exposure(p) != 0 {
		t.Fatalf("after the expiry: %v, exposure %d", err, exposure(p))
	}
	node.err = nil // topped up, and the message was sent again
	if result, err := p.Settle(context.Background(), pacs008(t)); err != nil || result.Duplicate {
		t.Fatalf("sent again: %+v %v", result, err)
	}
}

func TestOnlyTheRecordedTransferCounts(t *testing.T) {
	want := Result{Hash: "h", To: "a", Asset: "x", Amount: 1}
	for _, c := range []struct {
		got  arne.TransferDetail
		paid bool
	}{
		{arne.TransferDetail{}, false},
		{arne.TransferDetail{Hash: "h"}, false},
		{arne.TransferDetail{Hash: "h", Transfer: arne.Transfer{To: "a", Asset: "x", Amount: 2}}, false},
		{arne.TransferDetail{Hash: "h", Transfer: arne.Transfer{To: "a", Asset: "x", Amount: 1}}, true},
	} {
		p := &Pipeline{Node: found{got: c.got}}
		if paid, never := p.onLedger(context.Background(), arne.Tx{}, want); paid != c.paid || never {
			t.Errorf("%+v: paid %v, never %v", c.got, paid, never)
		}
	}
}

type found struct {
	Node
	got arne.TransferDetail
}

func (f found) Transfer(context.Context, string) (arne.TransferDetail, error) { return f.got, nil }

// A message that a filter always rejects must not hold up the queue for good.
func TestAnyAnsweredErrorEndsWithTheExpiry(t *testing.T) {
	p, node := journaled(t)
	node.err = &arne.Error{Status: 403, Code: "HTTP_ERROR"}
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	node.time = 2_000_000_000
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrFailed) || exposure(p) != 0 {
		t.Fatalf("%v, exposure %d", err, exposure(p))
	}
}

// Something that drops the connection for one message must not hold up the queue for
// good, and a single dropped connection must not fail the message.
func TestUnansweredMessageEndsAfterItsRetries(t *testing.T) {
	p, node := journaled(t)
	node.err = errors.New("connection reset")
	node.time = 2_000_000_000
	for try := range maxRetries + 1 {
		if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
			t.Fatalf("try %d: %v", try, err)
		}
	}
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrFailed) || exposure(p) != 0 {
		t.Fatalf("%v, exposure %d", err, exposure(p))
	}
}

type unreachable struct{ *chain }

func (unreachable) Account(context.Context, string) (arne.Account, error) {
	return arne.Account{}, errors.New("connection refused")
}

// An outage or a full disk is not the message's fault, so the message is not given up.
func TestFaultsBeforeSendingKeepTheMessage(t *testing.T) {
	p, node := journaled(t)
	p.Node = unreachable{node}
	for range 200 { // more often than the rate limit allows payments
		if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) || exposure(p) != 0 {
			t.Fatalf("unreachable node: %v, exposure %d", err, exposure(p))
		}
	}
	p.Node = node
	p.Save = func(*limits.Book) error { return errors.New("disk full") }
	for range 200 {
		if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) || exposure(p) != 0 {
			t.Fatalf("full disk: %v, exposure %d", err, exposure(p))
		}
	}
	p.Save = nil
	if _, err := p.Settle(context.Background(), pacs008(t)); err != nil || len(node.submitted) != 1 {
		t.Fatalf("after the faults: %v, %d payments", err, len(node.submitted))
	}
}

func TestStoppingIsNotAnUnansweredRetry(t *testing.T) {
	p, node := journaled(t)
	node.err = context.Canceled
	node.time = 2_000_000_000
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := entry{Key: "k", Retries: maxRetries}
	if err := p.refused(ctx, e, node.err); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	if open, err := p.Journal.files(".open.json"); err != nil || len(open) != 0 {
		t.Fatal("a stopped connector noted a refusal", open, err)
	}
}

// Joining journals can put an open payment next to the record that its message was
// paid. It must not be sent.
func TestOpenPaymentOfAPaidMessageIsNotSent(t *testing.T) {
	p, node := journaled(t)
	node.err = &arne.Error{Status: 400, Code: "INSUFFICIENT_FUNDS"}
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	open, err := p.Journal.files(".open.json")
	if err != nil || len(open) != 1 {
		t.Fatal(open, err)
	}
	paid, err := readEntry(open[0])
	if err != nil {
		t.Fatal(err)
	}
	paid.Result.Hash = strings.Repeat("a", 64)
	if err := p.Journal.write(p.Journal.done(paid.Key), paid, true); err != nil {
		t.Fatal(err)
	}
	node.err = nil
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) || len(node.submitted) != 0 {
		t.Fatalf("%v, %d payments", err, len(node.submitted))
	}
	node.time = 2_000_000_000
	for range 2 { // the first closes the open payment and names its failure
		_, err = p.Settle(context.Background(), pacs008(t))
	}
	if result, err2 := p.Settle(context.Background(), pacs008(t)); err != nil || err2 != nil || !result.Duplicate || len(node.submitted) != 0 {
		t.Fatalf("%+v %v %v, %d payments", result, err, err2, len(node.submitted))
	}
}

func TestReceiptMustNameThePayment(t *testing.T) {
	for _, page := range []arne.Receipt{{Success: true}, {Fee: 1, Hash: "other"}} {
		p, node := journaled(t)
		node.hold = true
		if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrPending) {
			t.Fatal(err)
		}
		for _, tx := range node.submitted {
			hash, err := tx.Hash()
			if err != nil {
				t.Fatal(err)
			}
			node.receipts[hash] = page
		}
		if _, err := p.resolve(context.Background(), ""); !errors.Is(err, ErrPending) || exposure(p) != 150_050 {
			t.Fatalf("%+v: %v, exposure %d", page, err, exposure(p))
		}
	}
}
