package ledger

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
)

func blankText(s string) bool { return governance.Blank(s) }

// govErr maps governance outcomes onto stable ledger error codes.
func govErr(err error) error {
	var ledgerErr *Error
	if errors.As(err, &ledgerErr) {
		return err
	}
	switch {
	case errors.Is(err, governance.ErrUnknown):
		return txErr(CodeProposalNotFound, "%v", err)
	case errors.Is(err, governance.ErrDuplicate):
		return txErr(CodeProposalExists, "%v", err)
	case errors.Is(err, governance.ErrVoted):
		return txErr(CodeProposalVoted, "%v", err)
	case errors.Is(err, governance.ErrPower):
		return txErr(CodeProposalPower, "%v", err)
	case errors.Is(err, governance.ErrStatus):
		return txErr(CodeProposalState, "%v", err)
	case errors.Is(err, governance.ErrUnauthorized), errors.Is(err, governance.ErrConstitutional):
		return txErr(CodeUnauthorized, "%v", err)
	default:
		return txErr(CodeInvalidPayload, "%v", err)
	}
}

// votingPower derives ballots from bonded stake and on-chain delegations.
func (s *State) votingPower() *governance.VotingPower {
	power := governance.NewVotingPower()
	for addr, amount := range s.BondedStake() {
		_ = power.SetStake(addr, amount)
	}
	for addr, delegate := range s.Delegations() {
		if _, ok := power.Stake[addr]; ok {
			_ = power.SetDelegation(addr, delegate)
		}
	}
	if st, err := s.Governance(); err == nil {
		power.MaxVoterBps = st.Params.MaxVoterBps
	}
	return power
}

func (s *State) refundDeposit(id, proposer string) error {
	key := fmt.Sprintf(kGovDeposit, id)
	amount := s.getUint(key)
	if amount == 0 {
		return nil
	}
	native := protocol.NativeAsset(s.Network)
	if err := s.subPool(PoolGovernance, native, amount); err != nil {
		return err
	}
	s.ensureAccount(proposer)
	s.addBalance(proposer, native, amount)
	s.del(key)
	return nil
}

// AdvanceGovernance closes deposit and voting periods at a block boundary and
// refunds the deposit of a rejected proposal to its proposer.
func (s *State) AdvanceGovernance(now uint64) error {
	st, err := s.Governance()
	if err != nil {
		return err
	}
	changed := st.Advance(now)
	if len(changed) == 0 {
		return nil
	}
	for _, id := range changed {
		p, ok := st.Get(id)
		if !ok || (p.Status != governance.Rejected && p.Status != governance.Passed) {
			continue
		}
		if err := s.refundDeposit(id, p.Proposer); err != nil {
			return err
		}
	}
	return s.putGovernance(st)
}

func payloadActions(m map[string]any) ([]governance.Action, error) {
	raw, ok := m["actions"]
	if !ok {
		return nil, txErr(CodeInvalidPayload, "actions must be a non-empty array")
	}
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil, txErr(CodeInvalidPayload, "actions must be a non-empty array")
	}
	if encoded, err := protocol.Encode(items); err != nil || len(encoded) > governance.MaxActionBytes {
		return nil, txErr(CodeInvalidPayload, "actions are larger than %d bytes", governance.MaxActionBytes)
	}
	actions := make([]governance.Action, 0, len(items))
	for i, item := range items {
		am, ok := item.(map[string]any)
		if !ok {
			return nil, txErr(CodeInvalidPayload, "action %d must be a map", i)
		}
		typ, err := payloadString(am, "type")
		if err != nil {
			return nil, txErr(CodeInvalidPayload, "action %d type must be text", i)
		}
		action := governance.Action{Type: typ}
		if rawParams, ok := am["params"]; ok {
			pm, ok := rawParams.(map[string]any)
			if !ok {
				return nil, txErr(CodeInvalidPayload, "action %d params must be a map", i)
			}
			action.Params = pm
		}
		actions = append(actions, action)
	}
	return actions, nil
}

func (s *State) execSubmitProposal(tx protocol.Tx, now uint64, r *Receipt) error {
	kind, err := payloadString(tx.Payload, "kind")
	if err != nil {
		return err
	}
	deposit, err := payloadUint(tx.Payload, "deposit")
	if err != nil {
		return err
	}
	activation, err := payloadUint(tx.Payload, "activation_height")
	if err != nil {
		return err
	}
	title := ""
	if raw, ok := tx.Payload["title"]; ok {
		title, ok = raw.(string)
		if !ok {
			return txErr(CodeInvalidPayload, "title must be text")
		}
	}
	actions, err := payloadActions(tx.Payload)
	if err != nil {
		return err
	}
	st, err := s.Governance()
	if err != nil {
		return err
	}
	power := s.votingPower()
	proposal := governance.Proposal{
		Kind: governance.Kind(kind), Proposer: tx.Signer, Nonce: tx.Nonce,
		Title: title, Actions: actions, Deposit: deposit, ActivationHeight: activation,
	}
	if err := st.Submit(proposal, power.Total(), now); err != nil {
		return govErr(err)
	}
	native := protocol.NativeAsset(s.Network)
	if err := s.subBalance(tx.Signer, native, deposit); err != nil {
		return err
	}
	s.addPool(PoolGovernance, native, deposit)
	id := governance.ProposalID(s.Network, tx.Signer, tx.Nonce)
	s.setUint(fmt.Sprintf(kGovDeposit, id), deposit)
	if err := s.putGovernance(st); err != nil {
		return err
	}
	p, _ := st.Get(id)
	r.Events = append(r.Events, Event{Type: "proposal_submitted", Attrs: map[string]string{
		"id": id, "proposer": tx.Signer, "kind": kind,
		"deposit": fmt.Sprint(deposit), "voting_start": fmt.Sprint(p.VotingStart),
		"voting_end": fmt.Sprint(p.VotingEnd),
	}})
	return nil
}

func (s *State) execVoteProposal(tx protocol.Tx, now uint64, r *Receipt) error {
	id, err := payloadString(tx.Payload, "id")
	if err != nil {
		return err
	}
	option, err := payloadString(tx.Payload, "option")
	if err != nil {
		return err
	}
	st, err := s.Governance()
	if err != nil {
		return err
	}
	if err := st.CastVote(id, tx.Signer, governance.Option(option), s.votingPower(), now); err != nil {
		return govErr(err)
	}
	p, _ := st.Get(id)
	weight := p.Votes[tx.Signer].Weight
	if err := s.putGovernance(st); err != nil {
		return err
	}
	r.Events = append(r.Events, Event{Type: "proposal_vote", Attrs: map[string]string{
		"id": id, "voter": tx.Signer, "option": option, "weight": fmt.Sprint(weight),
	}})
	return nil
}

func (s *State) execQueueProposal(tx protocol.Tx, now uint64, r *Receipt) error {
	id, err := payloadString(tx.Payload, "id")
	if err != nil {
		return err
	}
	st, err := s.Governance()
	if err != nil {
		return err
	}
	if err := st.Queue(id, now); err != nil {
		return govErr(err)
	}
	if err := s.putGovernance(st); err != nil {
		return err
	}
	p, _ := st.Get(id)
	r.Events = append(r.Events, Event{Type: "proposal_queued", Attrs: map[string]string{
		"id": id, "timelock_end": fmt.Sprint(p.TimelockEnd),
	}})
	return nil
}

func (s *State) execExecuteProposal(tx protocol.Tx, now uint64, r *Receipt) error {
	id, err := payloadString(tx.Payload, "id")
	if err != nil {
		return err
	}
	st, err := s.Governance()
	if err != nil {
		return err
	}
	p, ok := st.Get(id)
	if !ok {
		return txErr(CodeProposalNotFound, "proposal %s", id)
	}
	if p.Status != governance.Timelocked {
		return txErr(CodeProposalState, "proposal is %s", p.Status)
	}
	if now < p.TimelockEnd {
		return txErr(CodeProposalState, "timelock ends at %d", p.TimelockEnd)
	}
	// A failed action reverts every partial change but still commits the
	// proposal as failed; the transaction itself succeeds so the outcome is
	// observable on chain.
	if execErr := st.Execute(id, now, s.governanceRegistry()); execErr != nil {
		// State holds the stable code only. Error text may differ between
		// implementations, and state is hashed; the receipt has the text.
		p.ExecutionError = string(CodeInvalidPayload)
		var ledgerErr *Error
		if errors.As(govErr(execErr), &ledgerErr) {
			p.ExecutionError = string(ledgerErr.Code)
		}
		if err := s.putGovernance(st); err != nil {
			return err
		}
		r.Events = append(r.Events, Event{Type: "proposal_failed", Attrs: map[string]string{
			"id": id, "error": execErr.Error(),
		}})
		return nil
	}
	if err := s.putGovernance(st); err != nil {
		return err
	}
	r.Events = append(r.Events, Event{Type: "proposal_executed", Attrs: map[string]string{"id": id}})
	return nil
}

func (s *State) execCancelProposal(tx protocol.Tx, now uint64, r *Receipt) error {
	id, err := payloadString(tx.Payload, "id")
	if err != nil {
		return err
	}
	st, err := s.Governance()
	if err != nil {
		return err
	}
	if err := st.Cancel(id, tx.Signer, now); err != nil {
		return govErr(err)
	}
	p, ok := st.Get(id)
	if ok && p.Refunded {
		if err := s.refundDeposit(id, p.Proposer); err != nil {
			return err
		}
	}
	if err := s.putGovernance(st); err != nil {
		return err
	}
	r.Events = append(r.Events, Event{Type: "proposal_cancelled", Attrs: map[string]string{
		"id": id, "refunded": fmt.Sprint(p != nil && p.Refunded),
	}})
	return nil
}

func (s *State) governanceRegistry() *governance.Registry {
	registry := governance.NewRegistry()
	_ = registry.Register("set_parameter", s.actionSetParameter)
	_ = registry.Register("treasury_spend", s.actionTreasurySpend)
	_ = registry.Register("set_treasury_budget", s.actionTreasuryBudget)
	_ = registry.Register("set_shielded_policy", s.actionShieldedPolicy)
	_ = registry.Register("install_shielded_circuit", s.actionInstallCircuit)
	_ = registry.Register("enable_signature_suite", s.actionEnableSuite)
	return registry
}

// actionSetParameter applies one whitelisted ledger parameter change.
func (s *State) actionSetParameter(action governance.Action, _ *governance.Proposal) (func(), error) {
	name, err := payloadString(action.Params, "name")
	if err != nil {
		return nil, err
	}
	value, err := payloadUint(action.Params, "value")
	if err != nil {
		return nil, err
	}
	previous := s.Params
	next := previous
	switch name {
	case "base_fee":
		next.BaseFee = value
	case "min_fee":
		next.MinFee = value
	case "max_priority_fee":
		next.MaxPriorityFee = value
	case "fee_burn_bps":
		if value > 10_000 {
			return nil, txErr(CodeInvalidPayload, "fee_burn_bps above 10000")
		}
		next.FeeBurnBps = uint32(value)
	case "fee_validator_bps":
		if value > 10_000 {
			return nil, txErr(CodeInvalidPayload, "fee_validator_bps above 10000")
		}
		next.FeeValidatorBps = uint32(value)
	case "fee_treasury_bps":
		if value > 10_000 {
			return nil, txErr(CodeInvalidPayload, "fee_treasury_bps above 10000")
		}
		next.FeeTreasuryBps = uint32(value)
	case "max_memo_bytes":
		if value > math.MaxInt {
			return nil, txErr(CodeInvalidPayload, "max_memo_bytes above max_int")
		}
		next.MaxMemoBytes = int(value)
	case "max_batch_items":
		if value > math.MaxInt {
			return nil, txErr(CodeInvalidPayload, "max_batch_items above max_int")
		}
		next.MaxBatchItems = int(value)
	case "native_max_supply":
		// The cap may never drop below what is already in circulation.
		if value < s.Supply(protocol.NativeAsset(s.Network)) {
			return nil, txErr(CodeSupplyLimit, "cap below current supply")
		}
		next.NativeMaxSupply = value
	case "max_tx_validity":
		next.MaxTxValidity = value
	case "unbonding_seconds":
		next.UnbondingSeconds = value
	default:
		return nil, txErr(CodeInvalidPayload, "unknown parameter %s", name)
	}
	if err := s.setParams(next); err != nil {
		return nil, txErr(CodeInvalidPayload, "%s", strings.TrimPrefix(err.Error(), protocol.ErrValidation.Error()+": "))
	}
	return func() { _ = s.setParams(previous) }, nil
}

// actionTreasuryBudget sets or replaces one cumulative category limit. The
// previous limit is restored when the proposal is rolled back.
func (s *State) actionTreasuryBudget(action governance.Action, proposal *governance.Proposal) (func(), error) {
	category, err := payloadString(action.Params, "category")
	if err != nil {
		return nil, err
	}
	asset, err := payloadString(action.Params, "asset")
	if err != nil {
		return nil, err
	}
	limit, err := payloadUint(action.Params, "limit")
	if err != nil {
		return nil, err
	}
	if blankText(category) {
		return nil, txErr(CodeInvalidPayload, "category is required")
	}
	if err := s.requireAsset(asset); err != nil {
		return nil, err
	}
	if proposal.Kind != governance.Treasury {
		return nil, txErr(CodeUnauthorized, "treasury actions require a treasury proposal")
	}
	key := fmt.Sprintf(kGovBudget, category, asset)
	previous, had := s.get(key)
	s.setUint(key, limit)
	return func() {
		if had {
			s.set(key, previous)
		} else {
			s.del(key)
		}
	}, nil
}

// treasurySpent sums the journal for one category and asset. The sum is not
// bounded by 64 bits because a crafted proposal can journal absurd amounts and
// Python compares the exact integer sum.
func (s *State) treasurySpent(category, asset string) *big.Int {
	total := new(big.Int)
	for _, key := range s.keysWithPrefix("gov/treasury/") {
		if !strings.HasPrefix(key, "gov/treasury/") {
			continue
		}
		raw, _ := s.get(key)
		entry, err := protocol.DecodeMap(raw)
		if err != nil {
			continue
		}
		if entry["category"] != category || entry["asset"] != asset {
			continue
		}
		amount, err := payloadUint(entry, "amount")
		if err != nil {
			continue
		}
		total.Add(total, new(big.Int).SetUint64(amount))
	}
	return total
}

// actionTreasurySpend moves treasury funds to a recipient and journals the
// spend under gov/treasury.
func (s *State) actionTreasurySpend(action governance.Action, proposal *governance.Proposal) (func(), error) {
	asset, err := payloadString(action.Params, "asset")
	if err != nil {
		return nil, err
	}
	to, err := payloadString(action.Params, "to")
	if err != nil {
		return nil, err
	}
	amount, err := payloadUint(action.Params, "amount")
	if err != nil {
		return nil, err
	}
	category, err := payloadString(action.Params, "category")
	if err != nil {
		return nil, err
	}
	if amount == 0 {
		return nil, txErr(CodeInvalidPayload, "amount must be positive")
	}
	if blankText(category) {
		return nil, txErr(CodeInvalidPayload, "category is required")
	}
	if err := s.requireAsset(asset); err != nil {
		return nil, err
	}
	if err := s.requireAddress(to); err != nil {
		return nil, txErr(CodeInvalidPayload, "to must be a valid address")
	}
	if proposal.Kind != governance.Treasury {
		return nil, txErr(CodeUnauthorized, "treasury actions require a treasury proposal")
	}
	// Budgets are set by a treasury proposal and are cumulative per category
	// and asset. A category without a budget cannot spend at all.
	limit, ok := s.get(fmt.Sprintf(kGovBudget, category, asset))
	if !ok {
		return nil, txErr(CodeLimitExceeded, "category %s has no budget in %s", category, asset)
	}
	limitAmount := decodeUint(limit)
	spent := s.treasurySpent(category, asset)
	total := new(big.Int).Add(spent, new(big.Int).SetUint64(amount))
	if total.Cmp(new(big.Int).SetUint64(limitAmount)) > 0 {
		return nil, txErr(CodeLimitExceeded, "category %s would spend %s of %d in %s",
			category, total.String(), limitAmount, asset)
	}
	if err := s.subPool(PoolTreasury, asset, amount); err != nil {
		return nil, err
	}
	s.ensureAccount(to)
	s.addBalance(to, asset, amount)
	entry, err := protocol.Encode(map[string]any{
		"v": uint64(1), "proposal": proposal.ID, "asset": asset, "to": to,
		"amount": amount, "category": category, "activation_height": proposal.ActivationHeight,
	})
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf(kGovTreasury, protocol.HashHex(entry)[:32])
	s.set(key, entry)
	undo := func() {
		s.del(key)
		s.addPool(PoolTreasury, asset, amount)
		_ = s.subBalance(to, asset, amount)
	}
	return undo, nil
}
