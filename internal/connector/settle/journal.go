package settle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"

	"github.com/anorebel/coin/internal/connector/iso20022"
	"github.com/anorebel/coin/internal/connector/limits"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/sdk/go/arne"
)

var (
	// ErrDuplicate means the message IDs were already paid with other content.
	ErrDuplicate = errors.New("settle: message IDs were already used for a different payment")
	// ErrPending means a payment was sent and its outcome is not known yet.
	// Settle the same message again to continue; it is never paid twice.
	ErrPending = errors.New("settle: payment outcome is not known yet")
	// ErrFailed means the ledger refused the payment, so nothing moved.
	ErrFailed = errors.New("settle: payment failed")
)

// Journal records every payment on disk before it is submitted: first as
// <key>.open.json, then as <key>.json once the ledger has executed it. The key
// covers the message IDs, so a crash, a lost reply, or a resent file continues
// the same signed transaction instead of paying again. The Python connector
// reads and writes the same files.
type Journal struct {
	dir string
	mu  sync.Mutex
}

// lock admits one payment at a time, across goroutines and processes. Without it
// two of them could both find a message unpaid.
func (j *Journal) lock() (func(), error) {
	j.mu.Lock()
	file, err := vfs.Default.Lock(filepath.Join(j.dir, "lock"))
	if err != nil {
		j.mu.Unlock()
		return nil, fmt.Errorf("%w: journal %s is in use: %v", ErrPending, j.dir, err)
	}
	return func() {
		_ = file.Close()
		j.mu.Unlock()
	}, nil
}

type entry struct {
	Key      string `json:"key"`
	Document string `json:"document"`
	Tx       string `json:"tx"`
	Nonce    uint64 `json:"nonce"`
	Expires  uint64 `json:"expires"`
	Result   Result `json:"result"`
}

// OpenJournal uses dir, creating it if needed.
func OpenJournal(dir string) (*Journal, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("settle: journal: %w", err)
	}
	return &Journal{dir: dir}, nil
}

// paymentKey identifies a message on a network. It leaves out the signing
// account, so changing that account does not pay old messages again.
func paymentKey(network string, t iso20022.Transfer) string {
	h := sha256.New()
	for _, part := range []string{network, t.Debtor.Agent, t.MessageID, t.EndToEndID} {
		fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (j *Journal) open(key string) string { return filepath.Join(j.dir, key+".open.json") }
func (j *Journal) done(key string) string { return filepath.Join(j.dir, key+".json") }

func readEntry(path string) (entry, error) {
	var e entry
	raw, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(raw, &e)
	}
	if err == nil && (e.Key+".json" != strings.Replace(filepath.Base(path), ".open.", ".", 1) || len(e.Result.Hash) != 64) {
		err = errors.New("not a payment record")
	}
	return e, err
}

// write stores e at path durably. With create set it fails if path exists.
func (j *Journal) write(path string, e entry, create bool) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(j.dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(raw)
	if err == nil {
		err = temp.Sync()
	}
	if cerr := temp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if create {
		err = os.Link(temp.Name(), path)
	} else {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		return err
	}
	return j.sync()
}

func (j *Journal) sync() error {
	dir, err := os.Open(j.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (j *Journal) finish(e entry) error {
	if err := j.write(j.done(e.Key), e, false); err != nil {
		return err
	}
	return j.drop(e)
}

func (j *Journal) drop(e entry) error {
	if err := os.Remove(j.open(e.Key)); err != nil {
		return err
	}
	return j.sync()
}

// resolve settles what earlier calls left open. One payment is in flight at a
// time, so the next one always has a free nonce.
// shortcut: one payment per block; chain the nonces if throughput matters.
func (p *Pipeline) resolve(ctx context.Context) error {
	paths, err := filepath.Glob(filepath.Join(p.Journal.dir, "*.open.json"))
	if err != nil {
		return err
	}
	for _, path := range paths {
		e, err := readEntry(path)
		if err != nil {
			// Its payment may have been made, so nothing else is paid until an
			// operator has looked.
			return fmt.Errorf("%w: unreadable journal file %s: %v", ErrPending, path, err)
		}
		// Its exposure is missing after a crash, or when another connector that
		// shares this journal opened it.
		if p.Limits.Hold(limits.Reservation{
			ID: e.Result.Reservation, Asset: e.Result.Asset, Counterparty: e.Result.To,
			Amount: e.Result.Amount, At: p.now().Unix(),
		}) && p.Save != nil {
			if err := p.Save(p.Limits); err != nil {
				return fmt.Errorf("%w: save limits: %v", ErrPending, err)
			}
		}
		// A failed payment is closed; settling its message again starts afresh.
		if err := p.confirm(ctx, e, true); err != nil && !errors.Is(err, ErrFailed) {
			return err
		}
	}
	return nil
}

// confirm waits for the receipt of a journaled payment, first sending the same
// signed transaction again if resend is set.
func (p *Pipeline) confirm(ctx context.Context, e entry, resend bool) error {
	tx, err := e.transaction()
	if err != nil {
		return fmt.Errorf("%w: journal %s: %v", ErrPending, p.Journal.open(e.Key), err)
	}
	deadline := time.Now().Add(p.Confirm)
	for {
		// Read before the receipt. Once the chain is past the expiry nothing can
		// change the outcome, so the receipt that follows is the last one.
		over := p.expired(ctx, tx)
		receipt, err := p.Node.Receipt(ctx, e.Result.Hash)
		var apiErr *arne.Error
		switch {
		case err == nil && receipt.Success:
			return p.Journal.finish(e)
		case err == nil && (receipt.Fee > 0 || over && executed(string(receipt.Code))):
			return p.fail(e, fmt.Errorf("%w: %s: %s", ErrFailed, receipt.Code, receipt.Error))
		// A failure that cost nothing did not use the nonce, so the transaction
		// can still be included and is as undecided as one with no receipt.
		case err == nil, errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
			err = nil
			if p.dead(ctx, tx) {
				return p.fail(e, fmt.Errorf("%w: expired before it was included", ErrFailed))
			}
			if resend {
				resend = false
				_, err = p.Node.SubmitTx(ctx, tx)
			}
		}
		if !time.Now().Before(deadline) {
			if err == nil {
				err = errors.New("no receipt yet")
			}
			return fmt.Errorf("%w: tx %s: %v (journal %s)", ErrPending, e.Result.Hash, err, p.Journal.open(e.Key))
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: tx %s: %v", ErrPending, e.Result.Hash, ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// executed reports that a failure came after the nonce check, so it is not a
// repeat of a transaction that ran. It may still have failed on its fee, without
// using the nonce, so it is final only once the transaction has expired.
func executed(code string) bool {
	switch code {
	case "INVALID_SCHEMA", "WRONG_NETWORK", "EXPIRED", "BAD_SIGNATURE", "BAD_NONCE":
		return false
	}
	return true
}

// dead reports that a transaction can never be included. The chain itself must
// be past the expiry, not just the local clock, with the nonce still unused: a
// node that is catching up shows an old nonce, but also an old block time.
func (p *Pipeline) dead(ctx context.Context, tx arne.Tx) bool {
	if !p.expired(ctx, tx) {
		return false
	}
	account, err := p.Node.Account(ctx, tx.Signer)
	return err == nil && account.Nonce <= tx.Nonce
}

func (p *Pipeline) expired(ctx context.Context, tx arne.Tx) bool {
	status, err := p.Node.Status(ctx)
	return err == nil && status.Chain == tx.Chain && tx.ExpiresAt != 0 && status.Time > tx.ExpiresAt
}

// transaction decodes the stored transaction and checks it is the recorded one.
func (e entry) transaction() (arne.Tx, error) {
	raw, err := hex.DecodeString(e.Tx)
	if err != nil {
		return arne.Tx{}, err
	}
	m, err := protocol.DecodeMap(raw)
	if err != nil {
		return arne.Tx{}, err
	}
	tx, err := protocol.TxFromCBOR(m)
	if err != nil {
		return arne.Tx{}, err
	}
	if hash, err := tx.Hash(); err != nil || hash != e.Result.Hash {
		return arne.Tx{}, errors.New("transaction does not match its hash")
	}
	return tx, nil
}

// fail closes a payment that did not move money and frees its exposure.
func (p *Pipeline) fail(e entry, cause error) error {
	// Exposure first: a crash in between leaves the entry, which holds it again.
	cause = p.release(e.Result.Reservation, cause)
	if err := p.Journal.drop(e); err != nil {
		return fmt.Errorf("%w: %v (journal: %v)", ErrPending, cause, err)
	}
	return cause
}

// refused reports that the node definitely did not take a transaction. A lost
// reply, a server error, or an error from a proxy in between does not say, so
// the payment stays open.
func refused(err error) bool {
	var apiErr *arne.Error
	return errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 && apiErr.Code != "HTTP_ERROR"
}

func (p *Pipeline) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func documentHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// paid returns the result of a message that was already paid.
func (p *Pipeline) paid(key string, raw []byte) (Result, bool, error) {
	e, err := readEntry(p.Journal.done(key))
	if errors.Is(err, os.ErrNotExist) {
		return Result{}, false, nil
	}
	if err != nil {
		return Result{}, false, fmt.Errorf("%w: unreadable journal file %s: %v", ErrPending, p.Journal.done(key), err)
	}
	if e.Document != documentHash(raw) {
		return Result{}, false, fmt.Errorf("%w: tx %s", ErrDuplicate, e.Result.Hash)
	}
	e.Result.Duplicate = true
	return e.Result, true, nil
}

// JournalDir is where a connector keeps its journal by default.
func JournalDir(statePath string) string { return strings.TrimSuffix(statePath, ".json") + ".payments" }
