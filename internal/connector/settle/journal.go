package settle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// ErrPending means the payment is not decided: it was sent and its outcome is not
	// known yet, or something other than the message, such as an unreachable node or a
	// full disk, kept it from being sent.
	// Settle the same message again to continue; it is never paid twice.
	ErrPending = errors.New("settle: payment is still open")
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
	// Counted marks a payment opened by a connector that saves its exposure.
	Counted bool `json:"counted,omitempty"`
	// Refused is the error a node or proxy answered the payment with. It is not final by itself: with
	// several nodes behind a proxy, one that is behind can refuse for lack of funds
	// what another accepted.
	Refused string `json:"refused,omitempty"`
	// Retries counts the earlier payments of this message that ended without being made.
	Retries int    `json:"retries,omitempty"`
	Result  Result `json:"result"`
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
func (j *Journal) write(path string, e any, create bool) error {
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

// files lists the journal's files with a suffix. It does not use Glob, which
// would read special characters in the directory name as a pattern.
func (j *Journal) files(suffix string) ([]string, error) {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), suffix) {
			paths = append(paths, filepath.Join(j.dir, e.Name()))
		}
	}
	return paths, nil
}

func (j *Journal) drop(e entry) error {
	if err := os.Remove(j.open(e.Key)); err != nil {
		return err
	}
	return j.sync()
}

// A connector that saves no exposure can close a payment opened by one that does.
// It then leaves a note: <reservation>.release for a payment that failed, or
// <reservation>.hold for one that was made, in case a crash kept the other
// connector from saving it. The Python connector writes the same notes.
func (p *Pipeline) note(e entry, kind string) error {
	if !e.Counted || p.Save != nil {
		return nil
	}
	return p.Journal.write(filepath.Join(p.Journal.dir, e.Result.Reservation+kind), p.reservation(e), false)
}

func (p *Pipeline) reservation(e entry) limits.Reservation {
	return limits.Reservation{
		ID: e.Result.Reservation, Asset: e.Result.Asset, Counterparty: e.Result.To,
		Amount: e.Result.Amount, At: p.now().Unix(),
	}
}

// applyNotes brings the saved exposure in line with what other connectors did.
func (p *Pipeline) applyNotes() error {
	if p.Save == nil {
		return nil
	}
	var done []string
	for _, kind := range []string{".hold", ".release"} {
		paths, err := p.Journal.files(kind)
		if err != nil {
			return fmt.Errorf("%w: journal: %v", ErrPending, err)
		}
		for _, path := range paths {
			var r limits.Reservation
			raw, err := os.ReadFile(path)
			if err == nil {
				err = json.Unmarshal(raw, &r)
			}
			if err != nil || r.ID+kind != filepath.Base(path) {
				return fmt.Errorf("%w: unreadable journal file %s: %v", ErrPending, path, err)
			}
			if kind == ".hold" {
				p.Limits.Hold(r)
			} else {
				_, _ = p.Limits.Release(r.ID) // already released is fine
			}
			done = append(done, path)
		}
	}
	if len(done) == 0 {
		return nil
	}
	// Saved before the notes go, so a crash applies them again.
	if err := p.Save(p.Limits); err != nil {
		return fmt.Errorf("%w: save limits: %v", ErrPending, err)
	}
	for _, path := range done {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("%w: journal: %v", ErrPending, err)
		}
	}
	return nil
}

// resolve settles what earlier calls left open. One payment is in flight at a
// time, so the next one always has a free nonce.
// It returns how many payments of the message key have ended without being made.
// shortcut: one payment per block; chain the nonces if throughput matters.
func (p *Pipeline) resolve(ctx context.Context, key string) (retries int, err error) {
	if err := p.applyNotes(); err != nil {
		return 0, err
	}
	paths, err := p.Journal.files(".open.json")
	if err != nil {
		return 0, fmt.Errorf("%w: journal: %v", ErrPending, err)
	}
	for _, path := range paths {
		e, err := readEntry(path)
		if err != nil {
			// Its payment may have been made, so nothing else is paid until an
			// operator has looked.
			return 0, fmt.Errorf("%w: unreadable journal file %s: %v", ErrPending, path, err)
		}
		// Its exposure is missing after a crash, or when another connector that
		// shares this journal opened it.
		// Saved even if it was already held: an earlier save may have failed.
		p.Limits.Hold(p.reservation(e))
		if p.Save != nil {
			if err := p.Save(p.Limits); err != nil {
				return 0, fmt.Errorf("%w: save limits: %v", ErrPending, err)
			}
		}
		// Not sent again if its message is already paid, as after joining two journals.
		_, err = os.Stat(p.Journal.done(e.Key))
		resend := errors.Is(err, os.ErrNotExist)
		// A failed payment is closed, and its message starts afresh, unless this is
		// the message and a node had refused it: that would only repeat.
		err = p.confirm(ctx, e, resend)
		if err != nil && (!errors.Is(err, ErrFailed) || e.Key == key && e.Refused != "") {
			return 0, err
		}
		if err != nil && e.Key == key {
			retries = e.Retries + 1
		}
	}
	return retries, nil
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
		receipt, err := p.Node.Receipt(ctx, e.Result.Hash)
		if err == nil && receipt.Hash != e.Result.Hash {
			// Something other than a node answered, such as a maintenance page.
			err = errors.New("the reply is not this payment's receipt")
		}
		var apiErr *arne.Error
		switch {
		case err == nil && receipt.Success:
			return p.finish(e)
		case err == nil && receipt.Fee > 0:
			return p.fail(e, fmt.Errorf("%w: %s: %s", ErrFailed, receipt.Code, receipt.Error))
		// A failure that cost nothing did not use the nonce, so the transaction
		// can still be included and is as undecided as one with no receipt.
		case err == nil, errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
			err = nil
			switch paid, never := p.onLedger(ctx, tx, e.Result); {
			case paid:
				return p.finish(e)
			case never && receipt.Code != "":
				return p.fail(e, fmt.Errorf("%w: %s: %s", ErrFailed, receipt.Code, receipt.Error))
			case never && e.Refused != "":
				return p.fail(e, fmt.Errorf("%w: refused and expired: %s", ErrFailed, e.Refused))
			case never:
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

// onLedger looks a payment up in the ledger's own record of transfers. Every
// validator agrees on that record, and unlike receipts it is complete on a node
// that started from a snapshot. never means the payment was not made and cannot be
// any more: the same answer that lacks it is from a block past its expiry. The
// missing record and the block time must come together, because a load balancer can
// send two requests to nodes at different heights.
func (p *Pipeline) onLedger(ctx context.Context, tx arne.Tx, want Result) (paid, never bool) {
	got, err := p.Node.Transfer(ctx, want.Hash)
	var missing *arne.Error
	if errors.As(err, &missing) && missing.Status == http.StatusNotFound && missing.Code == "TRANSFER_NOT_FOUND" {
		return false, missing.Chain == tx.Chain && tx.ExpiresAt != 0 && missing.BlockTime > tx.ExpiresAt
	}
	// Something other than a node may have answered, such as a maintenance page.
	return err == nil && got.Hash == want.Hash && got.To == want.To && got.Asset == want.Asset && got.Amount == want.Amount, false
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

// finish closes a payment that was made.
func (p *Pipeline) finish(e entry) error {
	if err := p.note(e, ".hold"); err != nil {
		return fmt.Errorf("%w: journal: %v", ErrPending, err)
	}
	return p.Journal.finish(e)
}

// maxRetries is how often a message is signed again when sending it gets no answer.
const maxRetries = 2

// refused keeps a payment open after its submission failed. It notes the answer if
// there was one, or that the last retry got none. Without the note, a message that
// always fails the same way would be signed afresh after every expiry, and hold up the
// ones behind it for good. A connector that is being stopped notes nothing.
func (p *Pipeline) refused(ctx context.Context, e entry, cause error) error {
	answer := (*arne.Error)(nil)
	if errors.As(cause, &answer) || e.Retries >= maxRetries && ctx.Err() == nil {
		e.Refused = cause.Error()
		if err := p.Journal.write(p.Journal.open(e.Key), e, false); err != nil {
			return fmt.Errorf("%w: tx %s: %v (journal: %v)", ErrPending, e.Result.Hash, cause, err)
		}
	}
	return fmt.Errorf("%w: tx %s: %v", ErrPending, e.Result.Hash, cause)
}

// fail closes a payment that did not move money and frees its exposure.
func (p *Pipeline) fail(e entry, cause error) error {
	if err := p.note(e, ".release"); err != nil {
		return fmt.Errorf("%w: %v (journal: %v)", ErrPending, cause, err)
	}
	// Exposure first: a crash in between leaves the entry, which holds it again.
	cause = p.release(e.Result.Reservation, cause)
	if err := p.Journal.drop(e); err != nil {
		return fmt.Errorf("%w: %v (journal: %v)", ErrPending, cause, err)
	}
	return cause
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

// JournalDir is where connectors with one configuration keep their journal by
// default, so a message sent through any of them is paid once.
func JournalDir(configPath string) string {
	return strings.TrimSuffix(configPath, ".json") + ".payments"
}

// Own reserves the journal for one connector that saves its exposure, until the
// returned file is closed. Two would take each other's notes. Connectors that save
// none can still use it.
func (j *Journal) Own() (io.Closer, error) {
	file, err := vfs.Default.Lock(filepath.Join(j.dir, "owner"))
	if err != nil {
		return nil, fmt.Errorf("settle: another connector run uses the journal %s: %w", j.dir, err)
	}
	return file, nil
}
