// Package limits enforces connector exposure caps and rate limits, and records
// every governed limit change.
//
// A reservation is the connector's promise to move value. Submitting one checks
// the single-transfer size, the counterparty's rate window, the asset-wide
// exposure cap, and the counterparty exposure cap, in that order, before any
// value moves. Releasing a reservation gives the exposure back.
package limits

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	ErrInvalid      = errors.New("limits: invalid")
	ErrUnknownAsset = errors.New("limits: asset is not configured")
	ErrTransfer     = errors.New("limits: transfer exceeds the maximum size")
	ErrRate         = errors.New("limits: rate limit exceeded")
	ErrExposure     = errors.New("limits: exposure cap reached")
	ErrUnknown      = errors.New("limits: unknown reservation")
	ErrState        = errors.New("limits: reservation is already released")
)

// Policy is one asset's limits. The caps must be ordered: a single transfer
// cannot exceed the counterparty cap, and a counterparty cannot exceed the
// asset cap.
type Policy struct {
	Asset                   string `json:"asset"`
	MaxExposure             uint64 `json:"max_exposure"`
	MaxCounterpartyExposure uint64 `json:"max_counterparty_exposure"`
	MaxTransfer             uint64 `json:"max_transfer"`
	RateCount               int    `json:"rate_count"`
	RateWindow              int64  `json:"rate_window"`
}

// Reservation is an accepted submission that holds exposure until released.
type Reservation struct {
	ID           string `json:"id"`
	Asset        string `json:"asset"`
	Counterparty string `json:"counterparty"`
	Amount       uint64 `json:"amount"`
	At           int64  `json:"at"`
	Released     bool   `json:"released"`
}

// Change is one governed limit update. Prior is the zero Policy when the asset
// is configured for the first time.
type Change struct {
	Asset  string `json:"asset"`
	Actor  string `json:"actor"`
	Reason string `json:"reason"`
	At     int64  `json:"at"`
	Prior  Policy `json:"prior"`
	Next   Policy `json:"next"`
}

// Book is the limit state for every configured asset. It is not safe for
// concurrent use. MarshalState and LoadState carry it across restarts.
type Book struct {
	policies map[string]Policy
	exposure map[string]uint64
	counter  map[string]uint64
	rates    map[string][]int64
	held     map[string]*Reservation
	order    []*Reservation
	history  []Change
	seq      uint64
}

// New starts an empty book.
func New() *Book {
	return &Book{
		policies: map[string]Policy{},
		exposure: map[string]uint64{},
		counter:  map[string]uint64{},
		rates:    map[string][]int64{},
		held:     map[string]*Reservation{},
	}
}

// Govern validates and installs a policy, recording who changed it, why, when,
// and the prior value. Lowering a cap below current exposure is allowed: it
// stops new reservations without invalidating ones already made.
func (b *Book) Govern(next Policy, actor, reason string, now int64) (Change, error) {
	if err := next.validate(); err != nil {
		return Change{}, err
	}
	if err := text("actor", actor, 128); err != nil {
		return Change{}, err
	}
	if err := text("reason", reason, 512); err != nil {
		return Change{}, err
	}
	if now < 0 {
		return Change{}, fmt.Errorf("%w: now must not be negative", ErrInvalid)
	}
	change := Change{
		Asset: next.Asset, Actor: actor, Reason: reason, At: now,
		Prior: b.policies[next.Asset], Next: next,
	}
	b.policies[next.Asset] = next
	b.history = append(b.history, change)
	return change, nil
}

// Submit reserves exposure if every limit passes. A rejected submission
// consumes no rate budget and no exposure.
func (b *Book) Submit(asset, counterparty string, amount uint64, now int64) (Reservation, error) {
	policy, ok := b.policies[asset]
	if !ok {
		return Reservation{}, fmt.Errorf("%w: %q", ErrUnknownAsset, asset)
	}
	if err := text("counterparty", counterparty, 128); err != nil {
		return Reservation{}, err
	}
	if amount == 0 {
		return Reservation{}, fmt.Errorf("%w: amount must be positive", ErrInvalid)
	}
	if now < 0 {
		return Reservation{}, fmt.Errorf("%w: now must not be negative", ErrInvalid)
	}
	if amount > policy.MaxTransfer {
		return Reservation{}, fmt.Errorf("%w: %d above %d", ErrTransfer, amount, policy.MaxTransfer)
	}

	key := counterKey(asset, counterparty)
	window := prune(b.rates[key], now-policy.RateWindow)
	b.rates[key] = window
	if len(window) >= policy.RateCount {
		return Reservation{}, fmt.Errorf("%w: %d per %ds", ErrRate, policy.RateCount, policy.RateWindow)
	}

	if b.exposure[asset]+amount > policy.MaxExposure {
		return Reservation{}, fmt.Errorf("%w: asset %s has %d of %d",
			ErrExposure, asset, b.exposure[asset], policy.MaxExposure)
	}
	if b.counter[key]+amount > policy.MaxCounterpartyExposure {
		return Reservation{}, fmt.Errorf("%w: counterparty %s has %d of %d",
			ErrExposure, counterparty, b.counter[key], policy.MaxCounterpartyExposure)
	}

	b.seq++
	reservation := &Reservation{
		ID:           reservationID(),
		Asset:        asset,
		Counterparty: counterparty,
		Amount:       amount,
		At:           now,
	}
	b.held[reservation.ID] = reservation
	b.order = append(b.order, reservation)
	b.exposure[asset] += amount
	b.counter[key] += amount
	b.rates[key] = append(window, now)
	return *reservation, nil
}

// Hold restores a reservation of a payment that is still open, whatever the
// caps say: its money may already have moved. It reports whether the book
// changed.
func (b *Book) Hold(r Reservation) bool {
	if old, ok := b.held[r.ID]; ok && !old.Released {
		return false
	}
	r.Released = false
	b.held[r.ID] = &r
	b.order = append(b.order, &r)
	b.exposure[r.Asset] += r.Amount
	b.counter[counterKey(r.Asset, r.Counterparty)] += r.Amount
	return true
}

// Unsent gives back the rate slot of a reservation whose payment was never sent, so
// that attempts during a fault do not use up the limit. Its exposure is still held.
func (b *Book) Unsent(id string) {
	r, ok := b.held[id]
	if !ok {
		return
	}
	key := counterKey(r.Asset, r.Counterparty)
	if i := slices.Index(b.rates[key], r.At); i >= 0 {
		b.rates[key] = slices.Delete(b.rates[key], i, i+1)
	}
}

// Release gives the exposure back. Releasing twice is a state error.
func (b *Book) Release(id string) (Reservation, error) {
	reservation, ok := b.held[id]
	if !ok {
		return Reservation{}, fmt.Errorf("%w: %q", ErrUnknown, id)
	}
	if reservation.Released {
		return Reservation{}, fmt.Errorf("%w: %q", ErrState, id)
	}
	reservation.Released = true
	b.exposure[reservation.Asset] -= reservation.Amount
	key := counterKey(reservation.Asset, reservation.Counterparty)
	b.counter[key] -= reservation.Amount
	return *reservation, nil
}

// Exposure is the outstanding amount for an asset.
func (b *Book) Exposure(asset string) uint64 { return b.exposure[asset] }

// CounterpartyExposure is the outstanding amount for one asset and counterparty.
func (b *Book) CounterpartyExposure(asset, counterparty string) uint64 {
	return b.counter[counterKey(asset, counterparty)]
}

// History returns every governed change, oldest first.
func (b *Book) History() []Change { return append([]Change(nil), b.history...) }

// Reservation returns one held reservation by ID.
func (b *Book) Reservation(id string) (Reservation, bool) {
	reservation, ok := b.held[id]
	if !ok {
		return Reservation{}, false
	}
	return *reservation, true
}

func (p Policy) validate() error {
	if err := text("asset", p.Asset, 128); err != nil {
		return err
	}
	if p.MaxExposure == 0 || p.MaxCounterpartyExposure == 0 || p.MaxTransfer == 0 {
		return fmt.Errorf("%w: caps must be positive", ErrInvalid)
	}
	if p.MaxTransfer > p.MaxCounterpartyExposure {
		return fmt.Errorf("%w: max_transfer above max_counterparty_exposure", ErrInvalid)
	}
	if p.MaxCounterpartyExposure > p.MaxExposure {
		return fmt.Errorf("%w: max_counterparty_exposure above max_exposure", ErrInvalid)
	}
	if p.RateCount <= 0 || p.RateWindow <= 0 {
		return fmt.Errorf("%w: rate_count and rate_window must be positive", ErrInvalid)
	}
	return nil
}

func text(field, value string, max int) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: %s is required", ErrInvalid, field)
	}
	if utf8.RuneCountInString(value) > max {
		return fmt.Errorf("%w: %s must be at most %d characters", ErrInvalid, field, max)
	}
	return nil
}

// prune drops timestamps that fell out of the half-open window (now-window, now].
func prune(timestamps []int64, cutoff int64) []int64 {
	out := timestamps[:0]
	for _, at := range timestamps {
		if at > cutoff {
			out = append(out, at)
		}
	}
	return out
}

func counterKey(asset, counterparty string) string {
	return asset + "\x00" + counterparty
}

// reservationID is random: connectors that share a payment journal must not
// give two reservations the same ID.
func reservationID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // never fails
	return hex.EncodeToString(raw)
}

// state is the part of a book that must survive a restart: outstanding
// reservations, recent rate-window timestamps, and the ID sequence. Policies
// and history come from configuration, so they are not stored.
type state struct {
	V            int                `json:"v"`
	Seq          uint64             `json:"seq"`
	Reservations []Reservation      `json:"reservations"`
	Rates        map[string][]int64 `json:"rates"`
}

// MarshalState encodes outstanding reservations and rate windows. Released
// reservations are dropped: they no longer hold exposure.
func (b *Book) MarshalState() ([]byte, error) {
	out := state{V: 1, Seq: b.seq, Reservations: []Reservation{}, Rates: map[string][]int64{}}
	for _, r := range b.order {
		if !r.Released {
			out.Reservations = append(out.Reservations, *r)
		}
	}
	for key, window := range b.rates {
		if len(window) > 0 {
			out.Rates[key] = window
		}
	}
	return json.Marshal(out)
}

// LoadState restores reservations and rate windows into an empty book with
// policies already installed. Reservations for an asset that is no longer
// configured still count, so a config change cannot erase exposure.
func (b *Book) LoadState(raw []byte) error {
	if len(b.held) != 0 || b.seq != 0 {
		return fmt.Errorf("%w: state must be loaded into an empty book", ErrInvalid)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var in state
	if err := dec.Decode(&in); err != nil {
		return fmt.Errorf("%w: state: %v", ErrInvalid, err)
	}
	if in.V != 1 {
		return fmt.Errorf("%w: state version %d", ErrInvalid, in.V)
	}
	for i := range in.Reservations {
		r := in.Reservations[i]
		if r.ID == "" || r.Amount == 0 || r.Released {
			return fmt.Errorf("%w: state reservation %d", ErrInvalid, i)
		}
		if _, dup := b.held[r.ID]; dup {
			return fmt.Errorf("%w: duplicate reservation %s", ErrInvalid, r.ID)
		}
		key := counterKey(r.Asset, r.Counterparty)
		if b.exposure[r.Asset]+r.Amount < b.exposure[r.Asset] {
			return fmt.Errorf("%w: exposure overflow", ErrInvalid)
		}
		b.held[r.ID] = &r
		b.order = append(b.order, &r)
		b.exposure[r.Asset] += r.Amount
		b.counter[key] += r.Amount
	}
	for key, window := range in.Rates {
		b.rates[key] = append([]int64(nil), window...)
	}
	b.seq = in.Seq
	return nil
}
