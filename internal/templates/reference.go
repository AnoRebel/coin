package templates

import "math"

// Reference is an independent, hand-written implementation of the six
// template lifecycles. Tests apply the same parameters and actions to a
// Template and a Reference, then require identical transfers, events, errors,
// and final state. It shares only the parameter ABI and identifier derivation;
// the workflow rules are written out again on purpose.
type Reference struct {
	ID        string
	Kind      Kind
	Params    Params
	Status    string
	Locked    uint64
	Start     uint64
	Charged   uint32
	Rounds    uint32
	Approvals []string
}

// NewReference configures the reference contract.
func NewReference(network string, kind Kind, params Params, height uint64) (*Reference, Effects, error) {
	if err := Validate(kind, params); err != nil {
		return nil, Effects{}, err
	}
	id, err := ID(network, kind, params)
	if err != nil {
		return nil, Effects{}, err
	}
	r := &Reference{
		ID: id, Kind: kind, Params: params, Status: "open", Start: height,
	}
	effects := Effects{Events: []Event{{Type: "created", Height: height}}}
	if kind == Escrow || kind == Multisig || kind == Conditional {
		r.Locked = params.Amount
		effects.Transfers = []Transfer{{
			From: params.Payer, To: id, Asset: params.Asset, Amount: params.Amount,
		}}
	}
	return r, effects, nil
}

// Apply runs one action against the reference lifecycle.
func (r *Reference) Apply(a Action) (Effects, error) {
	if a.Actor == "" {
		return Effects{}, ErrUnauthorized
	}
	if r.Status != "open" {
		return Effects{}, ErrFinished
	}
	switch r.Kind {
	case Escrow:
		return r.escrow(a)
	case Subscription:
		return r.subscription(a)
	case Payroll:
		return r.payroll(a)
	case Multisig:
		return r.multisig(a)
	case Invoice:
		return r.invoice(a)
	case Conditional:
		return r.conditional(a)
	}
	return Effects{}, ErrKind
}

func (r *Reference) escrow(a Action) (Effects, error) {
	p := r.Params
	if a.Name == "release" {
		allowed := a.Actor == p.Arbiter || a.Actor == p.Payer ||
			(a.Actor == p.Payee && a.Height >= p.Timeout)
		if !allowed {
			return Effects{}, ErrUnauthorized
		}
		return r.payout("released", a, p.Payee)
	}
	if a.Name == "refund" {
		allowed := a.Actor == p.Arbiter || (a.Actor == p.Payer && a.Height >= p.Timeout)
		if !allowed {
			return Effects{}, ErrUnauthorized
		}
		return r.payout("refunded", a, p.Payer)
	}
	return Effects{}, ErrAction
}

func (r *Reference) payout(event string, a Action, to string) (Effects, error) {
	r.Status = "done"
	r.Locked = 0
	return Effects{
		Transfers: []Transfer{{
			From: r.ID, To: to, Asset: r.Params.Asset, Amount: r.Params.Amount,
		}},
		Events: []Event{{
			Type: event, Actor: a.Actor, Height: a.Height, Amount: r.Params.Amount,
		}},
	}, nil
}

func (r *Reference) subscription(a Action) (Effects, error) {
	p := r.Params
	if a.Name == "cancel" {
		if a.Actor != p.Payer {
			return Effects{}, ErrUnauthorized
		}
		r.Status = "cancelled"
		return Effects{Events: []Event{{Type: "cancelled", Actor: a.Actor, Height: a.Height}}}, nil
	}
	if a.Name != "charge" {
		return Effects{}, ErrAction
	}
	if a.Actor != p.Payee {
		return Effects{}, ErrUnauthorized
	}
	if r.Charged == p.Periods || a.Height < r.Start+uint64(r.Charged)*p.Period {
		return Effects{}, ErrLimit
	}
	r.Charged++
	if r.Charged == p.Periods {
		r.Status = "done"
	}
	return Effects{
		Transfers: []Transfer{{
			From: p.Payer, To: p.Payee, Asset: p.Asset, Amount: p.Amount,
		}},
		Events: []Event{{
			Type: "charged", Actor: a.Actor, Height: a.Height,
			Amount: p.Amount, Count: r.Charged,
		}},
	}, nil
}

func (r *Reference) payroll(a Action) (Effects, error) {
	p := r.Params
	if a.Name == "cancel" {
		if a.Actor != p.Payer {
			return Effects{}, ErrUnauthorized
		}
		r.Status = "cancelled"
		return Effects{Events: []Event{{Type: "cancelled", Actor: a.Actor, Height: a.Height}}}, nil
	}
	if a.Name != "run" {
		return Effects{}, ErrAction
	}
	if a.Actor != p.Payer {
		return Effects{}, ErrUnauthorized
	}
	if r.Rounds == p.Periods || a.Height < r.Start+uint64(r.Rounds)*p.Period {
		return Effects{}, ErrLimit
	}
	transfers := []Transfer{}
	var total uint64
	for _, line := range p.Recipients {
		if total > math.MaxUint64-line.Amount {
			return Effects{}, ErrLimit
		}
		total += line.Amount
		transfers = append(transfers, Transfer{
			From: p.Payer, To: line.Payee, Asset: p.Asset, Amount: line.Amount,
		})
	}
	r.Rounds++
	if r.Rounds == p.Periods {
		r.Status = "done"
	}
	return Effects{
		Transfers: transfers,
		Events: []Event{{
			Type: "paid", Actor: a.Actor, Height: a.Height,
			Amount: total, Count: uint32(len(p.Recipients)),
		}},
	}, nil
}

func (r *Reference) multisig(a Action) (Effects, error) {
	p := r.Params
	if a.Name == "approve" {
		if !contains(p.Owners, a.Actor) {
			return Effects{}, ErrUnauthorized
		}
		if contains(r.Approvals, a.Actor) {
			return Effects{}, ErrDuplicate
		}
		r.Approvals = append(r.Approvals, a.Actor)
		if uint32(len(r.Approvals)) < p.Threshold {
			return Effects{Events: []Event{{
				Type: "approved", Actor: a.Actor, Height: a.Height,
				Count: uint32(len(r.Approvals)),
			}}}, nil
		}
		return r.payout("released", a, p.Payee)
	}
	if a.Name == "revoke" {
		if !contains(p.Owners, a.Actor) {
			return Effects{}, ErrUnauthorized
		}
		if !remove(&r.Approvals, a.Actor) {
			return Effects{}, ErrNotApproved
		}
		return Effects{Events: []Event{{
			Type: "revoked", Actor: a.Actor, Height: a.Height,
			Count: uint32(len(r.Approvals)),
		}}}, nil
	}
	return Effects{}, ErrAction
}

func (r *Reference) invoice(a Action) (Effects, error) {
	p := r.Params
	if a.Name == "pay" {
		if a.Actor != p.Payer {
			return Effects{}, ErrUnauthorized
		}
		if a.Height > p.Due {
			return Effects{}, ErrExpired
		}
		r.Status = "done"
		return Effects{
			Transfers: []Transfer{{
				From: p.Payer, To: p.Payee, Asset: p.Asset, Amount: p.Amount,
			}},
			Events: []Event{{
				Type: "paid", Actor: a.Actor, Height: a.Height, Amount: p.Amount,
			}},
		}, nil
	}
	if a.Name == "cancel" {
		if a.Actor != p.Payee {
			return Effects{}, ErrUnauthorized
		}
		r.Status = "done"
		return Effects{Events: []Event{{Type: "cancelled", Actor: a.Actor, Height: a.Height}}}, nil
	}
	if a.Name == "expire" {
		if a.Height <= p.Due {
			return Effects{}, ErrExpired
		}
		r.Status = "done"
		return Effects{Events: []Event{{Type: "expired", Actor: a.Actor, Height: a.Height}}}, nil
	}
	return Effects{}, ErrAction
}

func (r *Reference) conditional(a Action) (Effects, error) {
	p := r.Params
	if a.Name == "release" {
		if a.Actor != p.Attestor {
			return Effects{}, ErrUnauthorized
		}
		return r.payout("released", a, p.Payee)
	}
	if a.Name == "refund" {
		if a.Actor != p.Payer || a.Height < p.Due {
			return Effects{}, ErrUnauthorized
		}
		return r.payout("refunded", a, p.Payer)
	}
	return Effects{}, ErrAction
}
