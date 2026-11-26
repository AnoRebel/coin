package ledger

import (
	"fmt"
	"strings"

	"github.com/anorebel/coin/internal/protocol"
)

// UnbondingEntry is one withdrawal that is still locked.
type UnbondingEntry struct {
	Amount  uint64 `json:"amount"`
	Release uint64 `json:"release"`
}

// Stake returns an account's bonded ARCE.
func (s *State) Stake(addr string) uint64 {
	return s.getUint(fmt.Sprintf(kStake, addr))
}

// Delegation returns the account a voter delegated to, or "".
func (s *State) Delegation(addr string) string {
	b, ok := s.get(fmt.Sprintf(kDelegate, addr))
	if !ok {
		return ""
	}
	return string(b)
}

// Unbonding returns an account's pending withdrawals in sequence order.
func (s *State) Unbonding(addr string) ([]UnbondingEntry, error) {
	prefix := "unbonding/" + addr + "/"
	out := []UnbondingEntry{}
	for _, k := range s.keysWithPrefix(prefix) {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		entry, err := s.unbondingAt(k)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, nil
}

func (s *State) unbondingAt(key string) (UnbondingEntry, error) {
	b, _ := s.get(key)
	m, err := protocol.DecodeMap(b)
	if err != nil {
		return UnbondingEntry{}, fmt.Errorf("unbonding %s: %w", key, err)
	}
	amount, ok := m["amount"].(uint64)
	if !ok {
		return UnbondingEntry{}, fmt.Errorf("unbonding %s: amount", key)
	}
	release, ok := m["release"].(uint64)
	if !ok {
		return UnbondingEntry{}, fmt.Errorf("unbonding %s: release", key)
	}
	return UnbondingEntry{Amount: amount, Release: release}, nil
}

// BondedStake returns every account with bonded stake.
func (s *State) BondedStake() map[string]uint64 {
	out := map[string]uint64{}
	for _, k := range s.keysWithPrefix("stake/") {
		if !strings.HasPrefix(k, "stake/") {
			continue
		}
		if amount := s.getUint(k); amount > 0 {
			out[strings.TrimPrefix(k, "stake/")] = amount
		}
	}
	return out
}

// Delegations returns every non-empty delegation.
func (s *State) Delegations() map[string]string {
	out := map[string]string{}
	for _, k := range s.keysWithPrefix("delegation/") {
		if !strings.HasPrefix(k, "delegation/") {
			continue
		}
		b, _ := s.get(k)
		if len(b) > 0 {
			out[strings.TrimPrefix(k, "delegation/")] = string(b)
		}
	}
	return out
}

func (s *State) execBond(tx protocol.Tx, _ uint64, r *Receipt) error {
	amount, err := payloadUint(tx.Payload, "amount")
	if err != nil {
		return err
	}
	if amount == 0 {
		return txErr(CodeInvalidPayload, "amount must be positive")
	}
	native := protocol.NativeAsset(s.Network)
	if err := s.subBalance(tx.Signer, native, amount); err != nil {
		return err
	}
	s.addPool(PoolStaked, native, amount)
	s.setUint(fmt.Sprintf(kStake, tx.Signer), s.Stake(tx.Signer)+amount)
	r.Events = append(r.Events, Event{Type: "bond", Attrs: map[string]string{
		"asset": native, "amount": fmt.Sprint(amount),
	}})
	return nil
}

func (s *State) execUnbond(tx protocol.Tx, now uint64, r *Receipt) error {
	amount, err := payloadUint(tx.Payload, "amount")
	if err != nil {
		return err
	}
	if amount == 0 {
		return txErr(CodeInvalidPayload, "amount must be positive")
	}
	held := s.Stake(tx.Signer)
	if amount > held {
		return txErr(CodeInsufficientStake, "unbond %d above stake %d", amount, held)
	}
	native := protocol.NativeAsset(s.Network)
	s.setUint(fmt.Sprintf(kStake, tx.Signer), held-amount)
	if err := s.subPool(PoolStaked, native, amount); err != nil {
		return err
	}
	s.addPool(PoolUnbonding, native, amount)
	seq := s.getUint(fmt.Sprintf(kUnbondSeq, tx.Signer))
	s.setUint(fmt.Sprintf(kUnbondSeq, tx.Signer), seq+1)
	if err := s.putUnbonding(tx.Signer, seq, UnbondingEntry{
		Amount: amount, Release: now + s.Params.UnbondingSeconds,
	}); err != nil {
		return err
	}
	r.Events = append(r.Events, Event{Type: "unbond", Attrs: map[string]string{
		"asset": native, "amount": fmt.Sprint(amount), "release": fmt.Sprint(now + s.Params.UnbondingSeconds),
	}})
	return nil
}

func (s *State) putUnbonding(addr string, seq uint64, entry UnbondingEntry) error {
	b, err := protocol.Encode(map[string]any{"amount": entry.Amount, "release": entry.Release})
	if err != nil {
		return err
	}
	s.set(fmt.Sprintf(kUnbond, addr, seq), b)
	return nil
}

func (s *State) execDelegate(tx protocol.Tx, _ uint64, r *Receipt) error {
	delegate, err := payloadString(tx.Payload, "delegate")
	if err != nil {
		return err
	}
	if delegate != "" {
		if err := s.requireAddress(delegate); err != nil {
			return txErr(CodeDelegation, "delegate address: %v", err)
		}
		if delegate == tx.Signer {
			return txErr(CodeDelegation, "self-delegation")
		}
		for at := delegate; at != ""; at = s.Delegation(at) {
			if at == tx.Signer {
				return txErr(CodeDelegation, "delegation cycle")
			}
		}
	}
	if s.Stake(tx.Signer) == 0 {
		return txErr(CodeInsufficientStake, "bond before delegating")
	}
	if delegate == "" {
		s.del(fmt.Sprintf(kDelegate, tx.Signer))
	} else {
		s.set(fmt.Sprintf(kDelegate, tx.Signer), []byte(delegate))
	}
	r.Events = append(r.Events, Event{Type: "delegate", Attrs: map[string]string{
		"delegate": delegate,
	}})
	return nil
}

func (s *State) execWithdrawUnbonded(tx protocol.Tx, now uint64, r *Receipt) error {
	prefix := "unbonding/" + tx.Signer + "/"
	var total uint64
	for _, k := range s.keysWithPrefix(prefix) {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		entry, err := s.unbondingAt(k)
		if err != nil {
			return err
		}
		if entry.Release > now {
			continue
		}
		total += entry.Amount
		s.del(k)
	}
	if total == 0 {
		return nil
	}
	native := protocol.NativeAsset(s.Network)
	if err := s.subPool(PoolUnbonding, native, total); err != nil {
		return err
	}
	s.addBalance(tx.Signer, native, total)
	r.Events = append(r.Events, Event{Type: "withdraw_unbonded", Attrs: map[string]string{
		"asset": native, "amount": fmt.Sprint(total),
	}})
	return nil
}

// CheckStake verifies that the staked and unbonding pools back every claim.
func (s *State) CheckStake() error {
	native := protocol.NativeAsset(s.Network)
	var stake uint64
	for _, k := range s.keysWithPrefix("stake/") {
		if strings.HasPrefix(k, "stake/") {
			stake += s.getUint(k)
		}
	}
	if got := s.PoolBalance(PoolStaked, native); got != stake {
		return fmt.Errorf("%w: staked pool %d != stake %d", ErrInvariant, got, stake)
	}
	var unbonding uint64
	for _, k := range s.keysWithPrefix("unbonding/") {
		if !strings.HasPrefix(k, "unbonding/") {
			continue
		}
		entry, err := s.unbondingAt(k)
		if err != nil {
			return err
		}
		unbonding += entry.Amount
	}
	if got := s.PoolBalance(PoolUnbonding, native); got != unbonding {
		return fmt.Errorf("%w: unbonding pool %d != claims %d", ErrInvariant, got, unbonding)
	}
	return nil
}
