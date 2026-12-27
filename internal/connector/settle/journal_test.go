package settle

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anorebel/coin/sdk/go/arne"
)

// chain is a fake node that includes what it receives, like a real one.
type chain struct {
	fakeNode
	loseReply bool // take the transaction, then fail the request
	hold      bool // take the transaction, but do not include it yet
	reject    bool // include it as failed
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
		c.receipts[hash] = arne.Receipt{Success: !c.reject, Code: "X", Fee: 1000}
		c.nonce++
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
	if err := p.resolve(context.Background()); !errors.Is(err, ErrPending) {
		t.Fatalf("used nonce: %v", err)
	}
	node.nonce = 0
	// The local clock is past the expiry but the node is still catching up.
	if err := p.resolve(context.Background()); !errors.Is(err, ErrPending) {
		t.Fatalf("node behind: %v", err)
	}
	node.time = 1_700_100_000
	if err := p.resolve(context.Background()); err != nil || exposure(p) != 0 {
		t.Fatalf("expired: %v, exposure %d", err, exposure(p))
	}
}

func TestFailedPaymentReleasesExposure(t *testing.T) {
	p, node := journaled(t)
	node.reject = true
	if _, err := p.Settle(context.Background(), pacs008(t)); !errors.Is(err, ErrFailed) || exposure(p) != 0 {
		t.Fatalf("failed: %v, exposure %d", err, exposure(p))
	}
	node.err = &arne.Error{Status: 400, Code: "FEE_TOO_LOW"}
	if _, err := p.Settle(context.Background(), pacs008(t)); err == nil || errors.Is(err, ErrPending) || exposure(p) != 0 {
		t.Fatalf("refused: %v, exposure %d", err, exposure(p))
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
		node.receipts[hash] = arne.Receipt{Code: "BAD_NONCE"}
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
		if err := next.resolve(context.Background()); !errors.Is(err, ErrPending) || book.Exposure("tzs:devnet") != 150_050 {
			t.Fatalf("resumed: %v, exposure %d", err, book.Exposure("tzs:devnet"))
		}
	}
	node.hold, node.reject = false, true
	next.Confirm = 5 * time.Second
	if err := next.resolve(context.Background()); err != nil || book.Exposure("tzs:devnet") != 0 {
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
		node.receipts[hash] = arne.Receipt{Code: "INSUFFICIENT_FUNDS"}
	}
	// It may have failed on its fee, and then it can still run.
	if err := p.resolve(context.Background()); !errors.Is(err, ErrPending) {
		t.Fatalf("closed before the expiry: %v", err)
	}
	node.time = uint64(p.now().Unix()) + 100_000
	if err := p.resolve(context.Background()); err != nil || exposure(p) != 0 {
		t.Fatalf("%v, exposure %d", err, exposure(p))
	}
}
