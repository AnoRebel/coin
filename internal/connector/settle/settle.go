// Package settle turns an inbound ISO 20022 payment into a signed ledger
// transfer. It is the wiring the iso20022 package deliberately does not do:
// parse the message, map its currency to a registered asset, check the
// connector's exposure limits, sign a transfer from the connector's
// settlement account, and submit it.
//
// The connector holds a pre-funded settlement account and its own key. It does
// not hold customer keys, so a compromised connector can only move its float,
// and every payment it makes is bounded by the limits it was given.
package settle

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/anorebel/coin/internal/connector/assetmap"
	"github.com/anorebel/coin/internal/connector/iso20022"
	"github.com/anorebel/coin/internal/connector/limits"
	"github.com/anorebel/coin/internal/telemetry"
	"github.com/anorebel/coin/sdk/go/arne"
)

// ErrUnresolved means no ledger address is known for an ISO account.
var ErrUnresolved = errors.New("settle: unresolved account")

// Node is the slice of *arne.Client the pipeline needs.
type Node interface {
	Account(ctx context.Context, address string) (arne.Account, error)
	SubmitTx(ctx context.Context, tx arne.Tx) (string, error)
	Receipt(ctx context.Context, hash string) (arne.Receipt, error)
	Transfer(ctx context.Context, hash string) (arne.TransferDetail, error)
}

// defaultTTL is how long a payment may wait for a block. It also bounds how long
// a payment with an unknown outcome can hold up the next one.
const defaultTTL = 10 * time.Minute

// Resolver maps an ISO 20022 account identifier to the ledger address that
// receives the payment.
type Resolver interface {
	Resolve(account string) (string, error)
}

// Static is a fixed account map for tests and small deployments.
type Static map[string]string

// Resolve returns the address for one ISO account.
func (s Static) Resolve(account string) (string, error) {
	address, ok := s[strings.TrimSpace(account)]
	if !ok || address == "" {
		return "", fmt.Errorf("%w: %q", ErrUnresolved, account)
	}
	return address, nil
}

// Result is one settled payment.
type Result struct {
	Hash        string `json:"hash"`
	EndToEndID  string `json:"end_to_end_id"`
	Asset       string `json:"asset"`
	Amount      uint64 `json:"amount"`
	To          string `json:"to"`
	Reservation string `json:"reservation"`
	// Duplicate marks a message that was paid earlier; nothing was sent now.
	Duplicate bool `json:"duplicate,omitempty"`
}

// Pipeline settles inbound pacs.008 messages from one connector account.
type Pipeline struct {
	Assets   *assetmap.Registry
	Limits   *limits.Book
	Wallet   *arne.Wallet
	Node     Node
	Accounts Resolver
	// Now defaults to time.Now.
	Now func() time.Time
	// MaxFee overrides the wallet default when non-zero. TTL is how long a payment
	// may wait for a block; zero means ten minutes.
	MaxFee uint64
	TTL    time.Duration
	// Save, when set, stores the limit book after every reservation change.
	// A reservation that cannot be saved is released and the payment refused,
	// so a restart never forgets exposure for a payment that went out.
	Save func(*limits.Book) error
	// Journal makes a payment safe to repeat. Without one, settling a message
	// twice pays it twice, and Settle does not wait for the receipt.
	Journal *Journal
	// Confirm is how long to wait for a receipt before ErrPending.
	Confirm time.Duration
	// Tracer records one span per settlement; nil uses the in-process
	// default. Node calls made with the span's context join its trace when
	// the client's transport propagates it (telemetry.Transport).
	Tracer oteltrace.Tracer
}

// Settle parses one pacs.008 document and pays its creditor on the ledger.
// A payment the node refuses stays open, and holds its exposure, until it has
// expired: behind a proxy, another node may have accepted it.
func (p *Pipeline) Settle(ctx context.Context, raw []byte) (Result, error) {
	tracer := p.Tracer
	if tracer == nil {
		tracer = telemetry.Default().Tracer("arne/connector")
	}
	// Amounts and account identifiers stay out of the span: they are
	// customer data. The asset and the outcome are enough to follow a trace.
	ctx, span := tracer.Start(ctx, "connector.settle", oteltrace.WithSpanKind(oteltrace.SpanKindInternal))
	defer span.End()
	result, err := p.settle(ctx, raw)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return result, err
	}
	span.SetAttributes(attribute.String("arne.asset", result.Asset), attribute.String("arne.tx.hash", result.Hash))
	return result, nil
}

func (p *Pipeline) settle(ctx context.Context, raw []byte) (Result, error) {
	if p.Assets == nil || p.Limits == nil || p.Wallet == nil || p.Node == nil || p.Accounts == nil {
		return Result{}, errors.New("settle: pipeline is not configured")
	}
	transfer, err := iso20022.ParsePacs008(raw)
	if err != nil {
		return Result{}, err
	}
	mapping, err := p.Assets.Resolve(assetmap.External{
		Rail: assetmap.Fiat, Scheme: "iso4217", Code: transfer.Amount.Currency,
	})
	if err != nil {
		return Result{}, fmt.Errorf("settle: currency %s: %w", transfer.Amount.Currency, err)
	}
	amount, err := BaseUnits(transfer.Amount.Value, mapping.Decimals)
	if err != nil {
		return Result{}, fmt.Errorf("settle: amount %s: %w", transfer.Amount.Value, err)
	}
	to, err := p.Accounts.Resolve(transfer.Creditor.Account)
	if err != nil {
		return Result{}, err
	}
	key := paymentKey(p.Wallet.Network, transfer)
	retries := 0
	if p.Journal != nil {
		unlock, err := p.Journal.lock()
		if err != nil {
			return Result{}, err
		}
		defer unlock()
		if retries, err = p.resolve(ctx, key); err != nil {
			return Result{}, err
		}
		if result, ok, err := p.paid(key, raw); ok || err != nil {
			return result, err
		}
	}
	now := p.now
	// Before the limits, so that attempts during an outage do not use up the rate.
	account, err := p.Node.Account(ctx, p.Wallet.Address)
	if err != nil {
		return Result{}, unsent("account", err)
	}
	// Exposure is reserved before signing, so a burst of messages cannot
	// overshoot a limit while transactions are in flight.
	reservation, err := p.Limits.Submit(mapping.Canonical, to, amount, now().Unix())
	if err != nil {
		return Result{}, err
	}
	wallet := *p.Wallet
	if p.MaxFee > 0 {
		wallet.MaxFee = p.MaxFee
	}
	if wallet.TTL = p.TTL; wallet.TTL <= 0 {
		wallet.TTL = defaultTTL
	}
	payload := map[string]any{
		"asset": mapping.Canonical, "to": to, "amount": amount,
	}
	if ref := strings.TrimSpace(transfer.EndToEndID); ref != "" {
		payload["memo"] = ref
	}
	tx, err := wallet.BuildNonce(arne.TxTransfer, payload, account.Nonce, now())
	if err != nil {
		return Result{}, p.release(reservation.ID, err)
	}
	result := Result{
		EndToEndID: transfer.EndToEndID, Asset: mapping.Canonical,
		Amount: amount, To: to, Reservation: reservation.ID,
	}
	if result.Hash, err = tx.Hash(); err != nil {
		return Result{}, p.release(reservation.ID, err)
	}
	encoded, err := arne.Encode(tx.ToCBOR())
	if err != nil {
		return Result{}, p.release(reservation.ID, err)
	}
	e := entry{
		Key: key, Document: documentHash(raw), Tx: hex.EncodeToString(encoded),
		Nonce: tx.Nonce, Expires: tx.ExpiresAt, Counted: p.Save != nil, Retries: retries, Result: result,
	}
	if p.Journal != nil {
		if err := p.Journal.write(p.Journal.open(key), e, true); err != nil {
			p.Limits.Unsent(reservation.ID)
			return Result{}, p.release(reservation.ID, unsent("journal", err))
		}
	}
	// After the journal: a crash in between leaves an entry, and resolve holds
	// its exposure again. The other order would leave exposure nobody owns.
	if p.Save != nil {
		if err := p.Save(p.Limits); err != nil {
			err = unsent("save limits", err)
			p.Limits.Unsent(reservation.ID)
			if p.Journal != nil {
				return Result{}, p.fail(e, err)
			}
			return Result{}, p.release(reservation.ID, err)
		}
	}
	if _, err := p.Node.SubmitTx(ctx, tx); err != nil {
		if p.Journal != nil {
			return Result{}, p.refused(ctx, e, err)
		}
		if arne.Refused(err) {
			return Result{}, p.release(reservation.ID, err)
		}
		return Result{}, fmt.Errorf("%w: tx %s: %v", ErrPending, result.Hash, err)
	}
	if p.Journal != nil {
		if err := p.confirm(ctx, e, false); err != nil {
			return Result{}, err
		}
	}
	return result, nil
}

// unsent is the error for a fault that is not the message's, met before anything was
// sent. The message stays in the queue, where a refused one would leave it.
func unsent(what string, cause error) error {
	return fmt.Errorf("%w: nothing was sent: %s: %w", ErrPending, what, cause)
}

// Config is the on-disk settlement configuration: which external currencies
// map to which ledger assets, the connector's exposure limits, and the ISO
// account to ledger address table. It holds no secrets, so it can live in a
// repository next to the connector's code.
type Config struct {
	Assets   assetmap.Set    `json:"assets"`
	Limits   []limits.Policy `json:"limits"`
	Accounts Static          `json:"accounts"`
}

// LoadConfig parses a configuration file and validates every part of it.
// Unknown fields are rejected so a typo cannot silently drop a limit.
func LoadConfig(raw []byte) (*Config, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("settle: config: %w", err)
	}
	if len(cfg.Accounts) == 0 {
		return nil, errors.New("settle: config: accounts map is empty")
	}
	if _, err := assetmap.New(cfg.Assets.Version, cfg.Assets.Mappings); err != nil {
		return nil, fmt.Errorf("settle: config: assets: %w", err)
	}
	// Limits are applied in order, so their ordering rules are checked here
	// rather than at the first payment.
	if _, err := cfg.Pipeline(nil, nil); err != nil {
		return nil, fmt.Errorf("settle: config: limits: %w", err)
	}
	return &cfg, nil
}

// Pipeline builds the pipeline for one connector wallet and node. The wallet
// must belong to the account the limits were written for; the caller decides
// that, because the config file carries no keys.
func (c *Config) Pipeline(wallet *arne.Wallet, node Node) (*Pipeline, error) {
	assets, err := assetmap.New(c.Assets.Version, c.Assets.Mappings)
	if err != nil {
		return nil, err
	}
	book := limits.New()
	for _, policy := range c.Limits {
		if _, err := book.Govern(policy, "config", "startup policy", time.Now().Unix()); err != nil {
			return nil, err
		}
	}
	return &Pipeline{
		Assets: assets, Limits: book, Wallet: wallet, Node: node,
		Accounts: c.Accounts,
	}, nil
}

// release frees the reservation and keeps the original error visible. A failed
// save after a release only over-counts exposure until the next save.
func (p *Pipeline) release(id string, cause error) error {
	if _, err := p.Limits.Release(id); err != nil {
		return fmt.Errorf("%w (releasing reservation: %v)", cause, err)
	}
	if p.Save != nil {
		_ = p.Save(p.Limits)
	}
	return cause
}

// BaseUnits converts an ISO 20022 decimal string to ledger base units. A
// value with more precision than the asset supports is refused instead of
// being rounded, because rounding a payment silently changes its amount.
func BaseUnits(value string, decimals uint8) (uint64, error) {
	if decimals > 18 {
		return 0, fmt.Errorf("settle: decimals %d above 18", decimals)
	}
	whole, frac, _ := strings.Cut(strings.TrimSpace(value), ".")
	if whole == "" || strings.TrimLeft(whole, "0123456789") != "" {
		return 0, fmt.Errorf("settle: %q is not a positive decimal", value)
	}
	if strings.TrimLeft(frac, "0123456789") != "" {
		return 0, fmt.Errorf("settle: %q is not a positive decimal", value)
	}
	if len(frac) > int(decimals) {
		if strings.Trim(frac[decimals:], "0") != "" {
			return 0, fmt.Errorf("settle: %s needs more than %d decimals", value, decimals)
		}
		frac = frac[:decimals]
	}
	units, err := strconv.ParseUint(whole+frac+strings.Repeat("0", int(decimals)-len(frac)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("settle: %s is out of range", value)
	}
	return units, nil
}
