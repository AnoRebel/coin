// Package templates provides audited declarative templates for common team and
// payment workflows: escrow, subscription, payroll, multisig, invoice, and
// conditional payment.
//
// A template is configured once with typed parameters. Its identifier and
// parameters are immutable; callers only apply declared actions. Every action
// produces ledger transfers and events, so a template's effects can be
// compared with an equivalent hand-written reference contract.
package templates

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strings"

	"github.com/anorebel/coin/internal/protocol"
)

var (
	// ErrNetwork means the template has no network identifier.
	ErrNetwork = errors.New("missing_network")
	// ErrKind means the template kind is unknown.
	ErrKind = errors.New("unknown_template")
	// ErrParams means the parameters are missing, extra, or malformed.
	ErrParams = errors.New("invalid_params")
	// ErrImmutable means a template parameter cannot change after creation.
	ErrImmutable = errors.New("immutable")
	// ErrFinished means the template already completed or was cancelled.
	ErrFinished = errors.New("finished")
	// ErrUnauthorized means the actor may not perform this action yet.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrLimit means a period, round, or count limit is not satisfied.
	ErrLimit = errors.New("limit_exceeded")
	// ErrDuplicate means the actor already performed this one-shot action.
	ErrDuplicate = errors.New("duplicate_action")
	// ErrNotApproved means the owner has no approval to revoke.
	ErrNotApproved = errors.New("not_approved")
	// ErrAction means the action is not part of the template.
	ErrAction = errors.New("unknown_action")
	// ErrExpired means the invoice deadline has passed or not yet arrived.
	ErrExpired = errors.New("expired")
)

// Domain separates template identifiers from other hashes.
const Domain = "arne-template-v1"

// Kind is one supported template family.
type Kind string

const (
	Escrow       Kind = "escrow"
	Subscription Kind = "subscription"
	Payroll      Kind = "payroll"
	Multisig     Kind = "multisig"
	Invoice      Kind = "invoice"
	Conditional  Kind = "conditional"
)

// Kinds lists every supported template.
var Kinds = []Kind{Escrow, Subscription, Payroll, Multisig, Invoice, Conditional}

// Recipient is one payroll line.
type Recipient struct {
	Payee  string `json:"payee"`
	Amount uint64 `json:"amount"`
}

// Params is the typed parameter set. Each kind uses a fixed subset; a field
// outside that subset is rejected rather than ignored.
type Params struct {
	Payer      string      `json:"payer,omitempty"`
	Payee      string      `json:"payee,omitempty"`
	Arbiter    string      `json:"arbiter,omitempty"`
	Attestor   string      `json:"attestor,omitempty"`
	Asset      string      `json:"asset,omitempty"`
	Amount     uint64      `json:"amount,omitempty"`
	Timeout    uint64      `json:"timeout,omitempty"`
	Period     uint64      `json:"period,omitempty"`
	Periods    uint32      `json:"periods,omitempty"`
	Due        uint64      `json:"due,omitempty"`
	Owners     []string    `json:"owners,omitempty"`
	Threshold  uint32      `json:"threshold,omitempty"`
	Recipients []Recipient `json:"recipients,omitempty"`
	Reference  string      `json:"reference,omitempty"`
}

// Action is one call against a template. Amounts come from the parameters, so
// a caller cannot change value by passing a different number.
type Action struct {
	Name   string `json:"name"`
	Actor  string `json:"actor"`
	Height uint64 `json:"height"`
}

// Transfer is one ledger movement produced by a template.
type Transfer struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Asset  string `json:"asset"`
	Amount uint64 `json:"amount"`
}

// Event is one receipt event produced by a template.
type Event struct {
	Type   string `json:"type"`
	Actor  string `json:"actor,omitempty"`
	Height uint64 `json:"height"`
	Amount uint64 `json:"amount,omitempty"`
	Count  uint32 `json:"count,omitempty"`
}

// Effects is everything one template step does to the ledger.
type Effects struct {
	Transfers []Transfer `json:"transfers,omitempty"`
	Events    []Event    `json:"events,omitempty"`
}

// Template is one configured instance.
type Template struct {
	ID        string   `json:"id"`
	Network   string   `json:"network"`
	Kind      Kind     `json:"kind"`
	Params    Params   `json:"params"`
	Status    string   `json:"status"`
	Locked    uint64   `json:"locked"`
	Start     uint64   `json:"start"`
	Charged   uint32   `json:"charged"`
	Rounds    uint32   `json:"rounds"`
	Approvals []string `json:"approvals,omitempty"`
}

// New validates parameters, derives the identifier, and returns the creation
// effects. Locked templates (escrow, multisig, conditional) move the principal
// from the payer to the template.
func New(network string, kind Kind, params Params, height uint64) (*Template, Effects, error) {
	if strings.TrimSpace(network) == "" {
		return nil, Effects{}, ErrNetwork
	}
	if err := Validate(kind, params); err != nil {
		return nil, Effects{}, err
	}
	id, err := ID(network, kind, params)
	if err != nil {
		return nil, Effects{}, err
	}
	t := &Template{
		ID: id, Network: network, Kind: kind, Params: params,
		Status: "open", Start: height,
	}
	effects := Effects{Events: []Event{{Type: "created", Height: height}}}
	switch kind {
	case Escrow, Multisig, Conditional:
		t.Locked = params.Amount
		effects.Transfers = []Transfer{{
			From: params.Payer, To: id, Asset: params.Asset, Amount: params.Amount,
		}}
	}
	return t, effects, nil
}

// Validate checks the parameter subset and per-kind rules.
func Validate(kind Kind, p Params) error {
	allowed, ok := allowedFields[kind]
	if !ok {
		return ErrKind
	}
	for name := range fieldSet(p) {
		if !allowed[name] {
			return ErrParams
		}
	}
	switch kind {
	case Escrow, Subscription, Conditional:
		if p.Payer == "" || p.Payee == "" || p.Asset == "" || p.Amount == 0 {
			return ErrParams
		}
	}
	switch kind {
	case Escrow:
		if p.Arbiter == "" || p.Timeout == 0 {
			return ErrParams
		}
	case Subscription:
		if p.Period == 0 || p.Periods == 0 {
			return ErrParams
		}
	case Payroll:
		if p.Payer == "" || p.Asset == "" || p.Period == 0 || p.Periods == 0 ||
			len(p.Recipients) == 0 {
			return ErrParams
		}
		seen := map[string]bool{}
		for _, r := range p.Recipients {
			if r.Payee == "" || r.Amount == 0 || seen[r.Payee] {
				return ErrParams
			}
			seen[r.Payee] = true
		}
	case Multisig:
		if p.Payer == "" || p.Payee == "" || p.Asset == "" || p.Amount == 0 ||
			p.Threshold == 0 || uint32(len(p.Owners)) == 0 ||
			p.Threshold > uint32(len(p.Owners)) {
			return ErrParams
		}
		seen := map[string]bool{}
		for _, owner := range p.Owners {
			if owner == "" || seen[owner] {
				return ErrParams
			}
			seen[owner] = true
		}
	case Invoice:
		if p.Payer == "" || p.Payee == "" || p.Asset == "" || p.Amount == 0 ||
			p.Due == 0 || !validReference(p.Reference) {
			return ErrParams
		}
	case Conditional:
		if p.Attestor == "" || p.Due == 0 {
			return ErrParams
		}
	}
	return nil
}

var allowedFields = map[Kind]map[string]bool{
	Escrow:       fieldNames("payer", "payee", "arbiter", "asset", "amount", "timeout"),
	Subscription: fieldNames("payer", "payee", "asset", "amount", "period", "periods"),
	Payroll:      fieldNames("payer", "asset", "period", "periods", "recipients"),
	Multisig:     fieldNames("payer", "payee", "asset", "amount", "owners", "threshold"),
	Invoice:      fieldNames("payer", "payee", "asset", "amount", "due", "reference"),
	Conditional:  fieldNames("payer", "payee", "attestor", "asset", "amount", "due"),
}

func fieldNames(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

func fieldSet(p Params) map[string]bool {
	set := map[string]bool{}
	if p.Payer != "" {
		set["payer"] = true
	}
	if p.Payee != "" {
		set["payee"] = true
	}
	if p.Arbiter != "" {
		set["arbiter"] = true
	}
	if p.Attestor != "" {
		set["attestor"] = true
	}
	if p.Asset != "" {
		set["asset"] = true
	}
	if p.Amount != 0 {
		set["amount"] = true
	}
	if p.Timeout != 0 {
		set["timeout"] = true
	}
	if p.Period != 0 {
		set["period"] = true
	}
	if p.Periods != 0 {
		set["periods"] = true
	}
	if p.Due != 0 {
		set["due"] = true
	}
	if len(p.Owners) > 0 {
		set["owners"] = true
	}
	if p.Threshold != 0 {
		set["threshold"] = true
	}
	if len(p.Recipients) > 0 {
		set["recipients"] = true
	}
	if p.Reference != "" {
		set["reference"] = true
	}
	return set
}

func validReference(ref string) bool {
	if len(ref) < 1 || len(ref) > 64 {
		return false
	}
	for _, c := range ref {
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') &&
			(c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// ID derives "template:" plus the first 40 hex characters of the canonical
// parameter hash.
func ID(network string, kind Kind, params Params) (string, error) {
	raw, err := protocol.Encode(map[string]any{
		"v": 1, "network": network, "kind": string(kind),
		"params": paramValue(params),
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte(Domain+"\x00"), raw...))
	return "template:" + hex.EncodeToString(sum[:])[:40], nil
}

func paramValue(p Params) map[string]any {
	m := map[string]any{}
	if p.Payer != "" {
		m["payer"] = p.Payer
	}
	if p.Payee != "" {
		m["payee"] = p.Payee
	}
	if p.Arbiter != "" {
		m["arbiter"] = p.Arbiter
	}
	if p.Attestor != "" {
		m["attestor"] = p.Attestor
	}
	if p.Asset != "" {
		m["asset"] = p.Asset
	}
	if p.Amount != 0 {
		m["amount"] = p.Amount
	}
	if p.Timeout != 0 {
		m["timeout"] = p.Timeout
	}
	if p.Period != 0 {
		m["period"] = p.Period
	}
	if p.Periods != 0 {
		m["periods"] = p.Periods
	}
	if p.Due != 0 {
		m["due"] = p.Due
	}
	if len(p.Owners) > 0 {
		owners := make([]any, len(p.Owners))
		for i, owner := range p.Owners {
			owners[i] = owner
		}
		m["owners"] = owners
	}
	if p.Threshold != 0 {
		m["threshold"] = p.Threshold
	}
	if len(p.Recipients) > 0 {
		recipients := make([]any, len(p.Recipients))
		for i, r := range p.Recipients {
			recipients[i] = map[string]any{"payee": r.Payee, "amount": r.Amount}
		}
		m["recipients"] = recipients
	}
	if p.Reference != "" {
		m["reference"] = p.Reference
	}
	return m
}

// Update rejects every change: a template's parameters are immutable.
func (t *Template) Update(changes map[string]any) error {
	if len(changes) == 0 {
		return nil
	}
	return ErrImmutable
}

// Apply runs one action. Effects are returned only when the call succeeds, and
// a failed call leaves the template unchanged.
func (t *Template) Apply(a Action) (Effects, error) {
	if a.Actor == "" {
		return Effects{}, ErrUnauthorized
	}
	if t.Status != "open" {
		return Effects{}, ErrFinished
	}
	switch t.Kind {
	case Escrow:
		return t.applyEscrow(a)
	case Subscription:
		return t.applySubscription(a)
	case Payroll:
		return t.applyPayroll(a)
	case Multisig:
		return t.applyMultisig(a)
	case Invoice:
		return t.applyInvoice(a)
	case Conditional:
		return t.applyConditional(a)
	}
	return Effects{}, ErrKind
}

func (t *Template) applyEscrow(a Action) (Effects, error) {
	p := t.Params
	switch a.Name {
	case "release":
		if a.Actor != p.Payer && a.Actor != p.Arbiter &&
			!(a.Actor == p.Payee && a.Height >= p.Timeout) {
			return Effects{}, ErrUnauthorized
		}
		return t.settle("released", a, p.Payee)
	case "refund":
		if a.Actor != p.Arbiter && !(a.Actor == p.Payer && a.Height >= p.Timeout) {
			return Effects{}, ErrUnauthorized
		}
		return t.settle("refunded", a, p.Payer)
	}
	return Effects{}, ErrAction
}

func (t *Template) settle(kind string, a Action, payee string) (Effects, error) {
	t.Status = "done"
	t.Locked = 0
	return Effects{
		Transfers: []Transfer{{
			From: t.ID, To: payee, Asset: t.Params.Asset, Amount: t.Params.Amount,
		}},
		Events: []Event{{
			Type: kind, Actor: a.Actor, Height: a.Height, Amount: t.Params.Amount,
		}},
	}, nil
}

func (t *Template) applySubscription(a Action) (Effects, error) {
	p := t.Params
	switch a.Name {
	case "charge":
		if a.Actor != p.Payee {
			return Effects{}, ErrUnauthorized
		}
		if t.Charged >= p.Periods || a.Height < t.Start+uint64(t.Charged)*p.Period {
			return Effects{}, ErrLimit
		}
		t.Charged++
		if t.Charged == p.Periods {
			t.Status = "done"
		}
		return Effects{
			Transfers: []Transfer{{
				From: p.Payer, To: p.Payee, Asset: p.Asset, Amount: p.Amount,
			}},
			Events: []Event{{
				Type: "charged", Actor: a.Actor, Height: a.Height,
				Amount: p.Amount, Count: t.Charged,
			}},
		}, nil
	case "cancel":
		if a.Actor != p.Payer {
			return Effects{}, ErrUnauthorized
		}
		t.Status = "cancelled"
		return Effects{Events: []Event{{Type: "cancelled", Actor: a.Actor, Height: a.Height}}}, nil
	}
	return Effects{}, ErrAction
}

func (t *Template) applyPayroll(a Action) (Effects, error) {
	p := t.Params
	switch a.Name {
	case "run":
		if a.Actor != p.Payer {
			return Effects{}, ErrUnauthorized
		}
		if t.Rounds >= p.Periods || a.Height < t.Start+uint64(t.Rounds)*p.Period {
			return Effects{}, ErrLimit
		}
		var total uint64
		transfers := make([]Transfer, 0, len(p.Recipients))
		for _, r := range p.Recipients {
			if total > math.MaxUint64-r.Amount {
				return Effects{}, ErrLimit
			}
			total += r.Amount
			transfers = append(transfers, Transfer{
				From: p.Payer, To: r.Payee, Asset: p.Asset, Amount: r.Amount,
			})
		}
		t.Rounds++
		if t.Rounds == p.Periods {
			t.Status = "done"
		}
		return Effects{
			Transfers: transfers,
			Events: []Event{{
				Type: "paid", Actor: a.Actor, Height: a.Height,
				Amount: total, Count: uint32(len(p.Recipients)),
			}},
		}, nil
	case "cancel":
		if a.Actor != p.Payer {
			return Effects{}, ErrUnauthorized
		}
		t.Status = "cancelled"
		return Effects{Events: []Event{{Type: "cancelled", Actor: a.Actor, Height: a.Height}}}, nil
	}
	return Effects{}, ErrAction
}

func (t *Template) applyMultisig(a Action) (Effects, error) {
	p := t.Params
	switch a.Name {
	case "approve":
		if !contains(p.Owners, a.Actor) {
			return Effects{}, ErrUnauthorized
		}
		if contains(t.Approvals, a.Actor) {
			return Effects{}, ErrDuplicate
		}
		t.Approvals = append(t.Approvals, a.Actor)
		if uint32(len(t.Approvals)) < p.Threshold {
			return Effects{Events: []Event{{
				Type: "approved", Actor: a.Actor, Height: a.Height,
				Count: uint32(len(t.Approvals)),
			}}}, nil
		}
		return t.settle("released", a, p.Payee)
	case "revoke":
		if !contains(p.Owners, a.Actor) {
			return Effects{}, ErrUnauthorized
		}
		if !remove(&t.Approvals, a.Actor) {
			return Effects{}, ErrNotApproved
		}
		return Effects{Events: []Event{{
			Type: "revoked", Actor: a.Actor, Height: a.Height,
			Count: uint32(len(t.Approvals)),
		}}}, nil
	}
	return Effects{}, ErrAction
}

func (t *Template) applyInvoice(a Action) (Effects, error) {
	p := t.Params
	switch a.Name {
	case "pay":
		if a.Actor != p.Payer {
			return Effects{}, ErrUnauthorized
		}
		if a.Height > p.Due {
			return Effects{}, ErrExpired
		}
		t.Status = "done"
		return Effects{
			Transfers: []Transfer{{
				From: p.Payer, To: p.Payee, Asset: p.Asset, Amount: p.Amount,
			}},
			Events: []Event{{
				Type: "paid", Actor: a.Actor, Height: a.Height, Amount: p.Amount,
			}},
		}, nil
	case "cancel":
		if a.Actor != p.Payee {
			return Effects{}, ErrUnauthorized
		}
		t.Status = "done"
		return Effects{Events: []Event{{Type: "cancelled", Actor: a.Actor, Height: a.Height}}}, nil
	case "expire":
		if a.Height <= p.Due {
			return Effects{}, ErrExpired
		}
		t.Status = "done"
		return Effects{Events: []Event{{Type: "expired", Actor: a.Actor, Height: a.Height}}}, nil
	}
	return Effects{}, ErrAction
}

func (t *Template) applyConditional(a Action) (Effects, error) {
	p := t.Params
	switch a.Name {
	case "release":
		if a.Actor != p.Attestor {
			return Effects{}, ErrUnauthorized
		}
		return t.settle("released", a, p.Payee)
	case "refund":
		if a.Actor != p.Payer || a.Height < p.Due {
			return Effects{}, ErrUnauthorized
		}
		return t.settle("refunded", a, p.Payer)
	}
	return Effects{}, ErrAction
}

func contains(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func remove(items *[]string, value string) bool {
	for i, item := range *items {
		if item == value {
			*items = append((*items)[:i], (*items)[i+1:]...)
			return true
		}
	}
	return false
}
