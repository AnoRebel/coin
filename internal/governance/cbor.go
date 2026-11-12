package governance

import "fmt"

// StateVersion is the canonical CBOR layout of persisted governance state.
const StateVersion uint64 = 1

// ToCBOR returns the canonical map stored on-chain.
func (s *State) ToCBOR() map[string]any {
	proposals := make(map[string]any, len(s.Proposals))
	for id, p := range s.Proposals {
		proposals[id] = p.ToCBOR()
	}
	invariants := make(map[string]any, len(s.Invariants))
	for name, on := range s.Invariants {
		invariants[name] = on
	}
	return map[string]any{
		"v": StateVersion, "network": s.Network,
		"params": s.Params.ToCBOR(), "invariants": invariants,
		"proposals": proposals,
	}
}

// FromCBOR restores persisted governance state.
func FromCBOR(m map[string]any) (*State, error) {
	v, err := uintField(m, "v")
	if err != nil {
		return nil, err
	}
	if v != StateVersion {
		return nil, fmt.Errorf("%w: state version %d", ErrInvalid, v)
	}
	network, err := strField(m, "network")
	if err != nil {
		return nil, err
	}
	rawParams, ok := m["params"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	params, err := ParamsFromCBOR(rawParams)
	if err != nil {
		return nil, err
	}
	s := &State{
		Network: network, Params: params,
		Invariants: map[string]bool{},
		Proposals:  map[string]*Proposal{},
	}
	if raw, ok := m["invariants"]; ok {
		inv, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: invariants", ErrInvalid)
		}
		for name, value := range inv {
			on, ok := value.(bool)
			if !ok {
				return nil, fmt.Errorf("%w: invariant %s", ErrInvalid, name)
			}
			s.Invariants[name] = on
		}
	}
	if raw, ok := m["proposals"]; ok {
		props, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: proposals", ErrInvalid)
		}
		for id, value := range props {
			pm, ok := value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%w: proposal %s", ErrInvalid, id)
			}
			p, err := proposalFromCBOR(pm)
			if err != nil {
				return nil, fmt.Errorf("%w: proposal %s: %v", ErrInvalid, id, err)
			}
			s.Proposals[id] = p
		}
	}
	return s, nil
}

// ToCBOR returns the canonical parameter map.
func (p Params) ToCBOR() map[string]any {
	return map[string]any{
		"min_deposit": p.MinDeposit, "deposit_period": p.DepositPeriod,
		"voting_period": p.VotingPeriod, "timelock": p.Timelock,
		"quorum_bps": p.QuorumBps, "threshold_bps": p.ThresholdBps,
		"constitutional_threshold_bps": p.ConstitutionalThresholdBps,
		"constitutional_timelock":      p.ConstitutionalTimelock,
		"max_actions":                  p.MaxActions, "max_voter_bps": p.MaxVoterBps,
	}
}

// ParamsFromCBOR restores parameters and validates them.
func ParamsFromCBOR(m map[string]any) (Params, error) {
	var p Params
	var err error
	if p.MinDeposit, err = uintField(m, "min_deposit"); err != nil {
		return p, err
	}
	if p.DepositPeriod, err = uintField(m, "deposit_period"); err != nil {
		return p, err
	}
	if p.VotingPeriod, err = uintField(m, "voting_period"); err != nil {
		return p, err
	}
	if p.Timelock, err = uintField(m, "timelock"); err != nil {
		return p, err
	}
	var bps uint64
	if bps, err = uintField(m, "quorum_bps"); err != nil {
		return p, err
	}
	p.QuorumBps = uint32(bps)
	if bps, err = uintField(m, "threshold_bps"); err != nil {
		return p, err
	}
	p.ThresholdBps = uint32(bps)
	if bps, err = uintField(m, "constitutional_threshold_bps"); err != nil {
		return p, err
	}
	p.ConstitutionalThresholdBps = uint32(bps)
	if p.ConstitutionalTimelock, err = uintField(m, "constitutional_timelock"); err != nil {
		return p, err
	}
	var actions uint64
	if actions, err = uintField(m, "max_actions"); err != nil {
		return p, err
	}
	p.MaxActions = int(actions)
	if bps, err = uintField(m, "max_voter_bps"); err != nil {
		return p, err
	}
	p.MaxVoterBps = uint32(bps)
	if err := p.Validate(); err != nil {
		return p, err
	}
	return p, nil
}

// ToCBOR returns the canonical proposal map.
func (p *Proposal) ToCBOR() map[string]any {
	actions := make([]any, len(p.Actions))
	for i, a := range p.Actions {
		actions[i] = a.ToCBOR()
	}
	votes := make(map[string]any, len(p.Votes))
	for voter, v := range p.Votes {
		votes[voter] = v.ToCBOR()
	}
	attributed := make(map[string]any, len(p.Attributed))
	for voter, by := range p.Attributed {
		attributed[voter] = by
	}
	return map[string]any{
		"id": p.ID, "network": p.Network, "kind": string(p.Kind),
		"proposer": p.Proposer, "nonce": p.Nonce, "title": p.Title,
		"actions": actions, "deposit": p.Deposit, "status": string(p.Status),
		"created_at": p.CreatedAt, "voting_start": p.VotingStart,
		"voting_end": p.VotingEnd, "timelock_end": p.TimelockEnd,
		"activation_height": p.ActivationHeight, "total_power": p.TotalPower,
		"yes": p.Yes, "no": p.No, "abstain": p.Abstain,
		"votes": votes, "attributed": attributed, "refunded": p.Refunded,
		"execution_error": p.ExecutionError,
	}
}

func proposalFromCBOR(m map[string]any) (*Proposal, error) {
	p := &Proposal{
		Votes:      map[string]Vote{},
		Attributed: map[string]string{},
	}
	var err error
	if p.ID, err = strField(m, "id"); err != nil {
		return nil, err
	}
	if p.Network, err = strField(m, "network"); err != nil {
		return nil, err
	}
	var kind string
	if kind, err = strField(m, "kind"); err != nil {
		return nil, err
	}
	p.Kind = Kind(kind)
	if !kinds[p.Kind] {
		return nil, fmt.Errorf("%w: kind %q", ErrInvalid, kind)
	}
	if p.Proposer, err = strField(m, "proposer"); err != nil {
		return nil, err
	}
	if p.Nonce, err = uintField(m, "nonce"); err != nil {
		return nil, err
	}
	if p.Title, err = strField(m, "title"); err != nil {
		return nil, err
	}
	if raw, ok := m["actions"]; ok {
		arr, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("%w: actions", ErrInvalid)
		}
		for _, item := range arr {
			am, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%w: action", ErrInvalid)
			}
			a, err := actionFromCBOR(am)
			if err != nil {
				return nil, err
			}
			p.Actions = append(p.Actions, a)
		}
	}
	if p.Deposit, err = uintField(m, "deposit"); err != nil {
		return nil, err
	}
	var status string
	if status, err = strField(m, "status"); err != nil {
		return nil, err
	}
	p.Status = Status(status)
	if p.CreatedAt, err = uintField(m, "created_at"); err != nil {
		return nil, err
	}
	if p.VotingStart, err = uintField(m, "voting_start"); err != nil {
		return nil, err
	}
	if p.VotingEnd, err = uintField(m, "voting_end"); err != nil {
		return nil, err
	}
	if p.TimelockEnd, err = uintField(m, "timelock_end"); err != nil {
		return nil, err
	}
	if p.ActivationHeight, err = uintField(m, "activation_height"); err != nil {
		return nil, err
	}
	if p.TotalPower, err = uintField(m, "total_power"); err != nil {
		return nil, err
	}
	if p.Yes, err = uintField(m, "yes"); err != nil {
		return nil, err
	}
	if p.No, err = uintField(m, "no"); err != nil {
		return nil, err
	}
	if p.Abstain, err = uintField(m, "abstain"); err != nil {
		return nil, err
	}
	if raw, ok := m["votes"]; ok {
		votes, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: votes", ErrInvalid)
		}
		for voter, value := range votes {
			vm, ok := value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%w: vote %s", ErrInvalid, voter)
			}
			v, err := voteFromCBOR(vm)
			if err != nil {
				return nil, err
			}
			p.Votes[voter] = v
		}
	}
	if raw, ok := m["attributed"]; ok {
		attributed, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: attributed", ErrInvalid)
		}
		for voter, value := range attributed {
			by, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("%w: attributed %s", ErrInvalid, voter)
			}
			p.Attributed[voter] = by
		}
	}
	if p.Refunded, err = boolField(m, "refunded"); err != nil {
		return nil, err
	}
	if p.ExecutionError, err = strField(m, "execution_error"); err != nil {
		return nil, err
	}
	return p, nil
}

// ToCBOR returns the canonical action map.
func (a Action) ToCBOR() map[string]any {
	params := make(map[string]any, len(a.Params))
	for k, v := range a.Params {
		params[k] = v
	}
	return map[string]any{"type": a.Type, "params": params}
}

func actionFromCBOR(m map[string]any) (Action, error) {
	var a Action
	var err error
	if a.Type, err = strField(m, "type"); err != nil {
		return a, err
	}
	if raw, ok := m["params"]; ok {
		params, ok := raw.(map[string]any)
		if !ok {
			return a, fmt.Errorf("%w: action params", ErrInvalid)
		}
		a.Params = params
	}
	return a, nil
}

// ToCBOR returns the canonical vote map.
func (v Vote) ToCBOR() map[string]any {
	delegators := make(map[string]any, len(v.Delegators))
	for who, amount := range v.Delegators {
		delegators[who] = amount
	}
	return map[string]any{
		"option": string(v.Option), "weight": v.Weight, "at": v.At,
		"role": v.Role, "delegators": delegators,
	}
}

func voteFromCBOR(m map[string]any) (Vote, error) {
	var v Vote
	var err error
	var option string
	if option, err = strField(m, "option"); err != nil {
		return v, err
	}
	v.Option = Option(option)
	if v.Option != Yes && v.Option != No && v.Option != Abstain {
		return v, fmt.Errorf("%w: option %q", ErrInvalid, option)
	}
	if v.Weight, err = uintField(m, "weight"); err != nil {
		return v, err
	}
	if v.At, err = uintField(m, "at"); err != nil {
		return v, err
	}
	if v.Role, err = strField(m, "role"); err != nil {
		return v, err
	}
	if raw, ok := m["delegators"]; ok {
		delegators, ok := raw.(map[string]any)
		if !ok {
			return v, fmt.Errorf("%w: delegators", ErrInvalid)
		}
		v.Delegators = map[string]uint64{}
		for who, value := range delegators {
			amount, ok := value.(uint64)
			if !ok {
				return v, fmt.Errorf("%w: delegator %s", ErrInvalid, who)
			}
			v.Delegators[who] = amount
		}
	}
	return v, nil
}

func strField(m map[string]any, key string) (string, error) {
	v, ok := m[key]
	if !ok {
		return "", fmt.Errorf("%w: missing %s", ErrInvalid, key)
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s is not text", ErrInvalid, key)
	}
	return s, nil
}

func uintField(m map[string]any, key string) (uint64, error) {
	v, ok := m[key]
	if !ok {
		return 0, fmt.Errorf("%w: missing %s", ErrInvalid, key)
	}
	n, ok := v.(uint64)
	if !ok {
		return 0, fmt.Errorf("%w: %s is not unsigned", ErrInvalid, key)
	}
	return n, nil
}

func boolField(m map[string]any, key string) (bool, error) {
	v, ok := m[key]
	if !ok {
		return false, fmt.Errorf("%w: missing %s", ErrInvalid, key)
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%w: %s is not a bool", ErrInvalid, key)
	}
	return b, nil
}
