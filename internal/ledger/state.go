// Package ledger implements the ARNE multi-asset account ledger: assets,
// balances, fees, escrow, allowances, batches, and supply conservation.
package ledger

import (
	"fmt"
	"sort"
	"strings"

	"github.com/anorebel/coin/internal/governance"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
	"github.com/anorebel/coin/internal/smt"
)

// State is the consensus state. All reads are deterministic; all writes go
// through a journal so a failed transaction rolls back completely.
type State struct {
	tree    *smt.Tree
	journal []journalEntry
	depth   int
	// held is, per asset, the sum of every balance/ and pool/ entry. It is
	// derived data kept outside the tree, updated on every tree write, so
	// CheckConservation is O(1) instead of a scan of the whole state.
	held map[string]uint64
	// changed lists keys written since the last ClearChanges, so storage can
	// persist a block's changes instead of the whole state.
	changed map[string]struct{}

	Network string
	Chain   string
	Params  Params
}

type journalEntry struct {
	key   string
	prev  []byte
	had   bool
	depth int
}

// NewState returns an empty state for a network.
func NewState(network, chain string, params Params) (*State, error) {
	if _, err := protocol.NetworkClass(network); err != nil {
		return nil, err
	}
	if want, err := protocol.ChainID(network); err != nil || want != chain {
		return nil, fmt.Errorf("%w: chain %q", protocol.ErrNetwork, chain)
	}
	if err := params.Validate(); err != nil {
		return nil, err
	}
	s := &State{tree: smt.New(), held: map[string]uint64{}, changed: map[string]struct{}{}, Network: network, Chain: chain, Params: params}
	if err := s.persistParams(); err != nil {
		return nil, err
	}
	for _, c := range shielded.GenesisCircuits() {
		if err := s.ShieldedPool().InstallCircuit(c); err != nil {
			return nil, err
		}
	}
	gov, err := governance.New(network, governance.DefaultParams())
	if err != nil {
		return nil, err
	}
	if err := s.putGovernance(gov); err != nil {
		return nil, err
	}
	return s, nil
}

// StateFromSnapshot restores a state from a key/value snapshot.
func StateFromSnapshot(network, chain string, params Params, values map[string][]byte) (*State, error) {
	s, err := NewState(network, chain, params)
	if err != nil {
		return nil, err
	}
	s.tree.Load(values)
	s.held = s.recountHeld()
	s.ClearChanges() // the loaded values are what storage already holds
	// Only the base circuits: installing a newer one here would change the
	// state root on restart and halt the node. Newer circuits come from
	// install_shielded_circuit proposals.
	for _, c := range shielded.BaseCircuits() {
		if err := s.ShieldedPool().InstallCircuit(c); err != nil {
			return nil, fmt.Errorf("restore circuits: %w", err)
		}
	}
	if b, ok := s.get(kParams); ok {
		m, err := protocol.DecodeMap(b)
		if err != nil {
			return nil, fmt.Errorf("restore params: %w", err)
		}
		if s.Params, err = paramsFromCBOR(m); err != nil {
			return nil, fmt.Errorf("restore params: %w", err)
		}
	}
	return s, nil
}

func (s *State) persistParams() error {
	b, err := protocol.Encode(s.Params.toCBOR())
	if err != nil {
		return err
	}
	s.set(kParams, b)
	return nil
}

// reloadParams re-reads committed parameters after a rollback so the in-memory
// copy cannot drift from the tree.
func (s *State) reloadParams() {
	b, ok := s.get(kParams)
	if !ok {
		return
	}
	m, err := protocol.DecodeMap(b)
	if err != nil {
		return
	}
	if p, err := paramsFromCBOR(m); err == nil {
		s.Params = p
	}
}

// Governance returns the committed governance state. It is decoded fresh so a
// rolled-back transaction can never leave mutated proposals behind.
func (s *State) Governance() (*governance.State, error) {
	b, ok := s.get(kGov)
	if !ok {
		return governance.New(s.Network, governance.DefaultParams())
	}
	m, err := protocol.DecodeMap(b)
	if err != nil {
		return nil, fmt.Errorf("governance state: %w", err)
	}
	return governance.FromCBOR(m)
}

func (s *State) putGovernance(st *governance.State) error {
	b, err := protocol.Encode(st.ToCBOR())
	if err != nil {
		return err
	}
	s.set(kGov, b)
	return nil
}

// setParams installs a validated parameter set and commits it to state.
func (s *State) setParams(next Params) error {
	if err := next.Validate(); err != nil {
		return err
	}
	prev := s.Params
	s.Params = next
	if err := s.persistParams(); err != nil {
		s.Params = prev
		return err
	}
	return nil
}

// Tree exposes the underlying tree for proofs and snapshots.
func (s *State) Tree() *smt.Tree { return s.tree }

// Root returns the current state root.
func (s *State) Root() smt.Hash { return s.tree.Root() }

// Changes returns every key written since the last ClearChanges with its
// current value, or nil when it no longer exists. Keys that were written and
// then rolled back are included with their unchanged value, which is harmless.
func (s *State) Changes() map[string][]byte {
	out := make(map[string][]byte, len(s.changed))
	for k := range s.changed {
		v, _ := s.tree.Get(k)
		out[k] = v
	}
	return out
}

// ClearChanges forgets the tracked keys; call it after they are persisted.
func (s *State) ClearChanges() { s.changed = map[string]struct{}{} }

// Snapshot returns live state as a map.
func (s *State) Snapshot() map[string][]byte { return s.tree.Snapshot() }

// Begin starts an atomic section.
func (s *State) Begin() { s.depth++ }

// Commit closes the innermost atomic section, keeping its writes. Inside an
// enclosing section the writes join it, so rolling that section back still
// undoes them; only the outermost commit forgets the undo records.
func (s *State) Commit() {
	if s.depth == 0 {
		return
	}
	if s.depth == 1 {
		s.journal = s.journal[:0]
	} else {
		for i := len(s.journal) - 1; i >= 0 && s.journal[i].depth >= s.depth; i-- {
			s.journal[i].depth = s.depth - 1
		}
	}
	s.depth--
}

// Rollback discards every write in the innermost atomic section.
func (s *State) Rollback() {
	if s.depth == 0 {
		return
	}
	for len(s.journal) > 0 && s.journal[len(s.journal)-1].depth >= s.depth {
		e := s.journal[len(s.journal)-1]
		s.journal = s.journal[:len(s.journal)-1]
		if e.had {
			s.write(e.key, e.prev)
		} else {
			s.write(e.key, nil)
		}
	}
	s.depth--
	s.reloadParams()
}

// journalDepth reports whether writes are currently journaled.
func (s *State) set(key string, value []byte) {
	if s.depth > 0 {
		prev, had := s.tree.Get(key)
		s.journal = append(s.journal, journalEntry{key: key, prev: prev, had: had, depth: s.depth})
	}
	s.write(key, value)
}

func (s *State) del(key string) {
	if s.depth > 0 {
		if prev, had := s.tree.Get(key); had {
			s.journal = append(s.journal, journalEntry{key: key, prev: prev, had: true, depth: s.depth})
		}
	}
	s.write(key, nil)
}

// write is the only path to the tree: it keeps the held totals in step.
// A nil value deletes.
func (s *State) write(key string, value []byte) {
	s.changed[key] = struct{}{}
	if asset, ok := heldAsset(key); ok {
		prev, _ := s.tree.Get(key)
		s.held[asset] = s.held[asset] - decodeUint(prev) + decodeUint(value)
	}
	if value == nil {
		s.tree.Delete(key)
		return
	}
	s.tree.Set(key, value)
}

// heldAsset reports the asset of a balance/<addr>/<asset> or
// pool/<pool>/<asset> key. Addresses and pool names contain no slash, but a
// consortium asset ID does (usd:consortium/acme), so the asset is everything
// after the second one.
func heldAsset(key string) (string, bool) {
	if !strings.HasPrefix(key, "balance/") && !strings.HasPrefix(key, "pool/") {
		return "", false
	}
	parts := strings.SplitN(key, "/", 3)
	return parts[len(parts)-1], true
}

// keysWithPrefix returns the live keys under prefix in sorted order. It scans
// the state once without sorting it and sorts only the matches.
// shortcut: still O(state) per call; add an ordered key index if a hot path
// needs prefix scans on a large state.
func (s *State) keysWithPrefix(prefix string) []string {
	var out []string
	s.tree.Range(func(k string, _ []byte) {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	})
	sort.Strings(out)
	return out
}

// recountHeld sums held value per asset from scratch.
func (s *State) recountHeld() map[string]uint64 {
	out := map[string]uint64{}
	s.tree.Range(func(k string, v []byte) {
		if asset, ok := heldAsset(k); ok {
			out[asset] += decodeUint(v)
		}
	})
	return out
}

func (s *State) get(key string) ([]byte, bool) { return s.tree.Get(key) }

func (s *State) setUint(key string, v uint64) { s.set(key, encodeUint(v)) }

func (s *State) getUint(key string) uint64 {
	b, _ := s.get(key)
	return decodeUint(b)
}

// Height returns the committed block height.
func (s *State) Height() uint64 { return s.getUint(fmt.Sprintf(kMeta, "height")) }

// SetHeight records the committed block height.
func (s *State) SetHeight(h uint64) { s.setUint(fmt.Sprintf(kMeta, "height"), h) }

// BlockTime returns the last committed block time.
func (s *State) BlockTime() uint64 { return s.getUint(fmt.Sprintf(kMeta, "time")) }

// SetBlockTime records the last committed block time.
func (s *State) SetBlockTime(t uint64) { s.setUint(fmt.Sprintf(kMeta, "time"), t) }

// Balance returns an account balance in base units.
func (s *State) Balance(addr, asset string) uint64 {
	return s.getUint(fmt.Sprintf(kBalance, addr, asset))
}

func (s *State) setBalance(addr, asset string, amount uint64) {
	s.setUint(fmt.Sprintf(kBalance, addr, asset), amount)
}

func (s *State) addBalance(addr, asset string, delta uint64) {
	s.setBalance(addr, asset, s.Balance(addr, asset)+delta)
}

func (s *State) subBalance(addr, asset string, delta uint64) error {
	cur := s.Balance(addr, asset)
	if cur < delta {
		return txErr(CodeInsufficientFunds, "insufficient %s balance", asset)
	}
	s.setBalance(addr, asset, cur-delta)
	return nil
}

// PoolBalance returns a protocol pool balance.
func (s *State) PoolBalance(pool, asset string) uint64 {
	return s.getUint(fmt.Sprintf(kPool, pool, asset))
}

func (s *State) addPool(pool, asset string, delta uint64) {
	k := fmt.Sprintf(kPool, pool, asset)
	s.setUint(k, s.getUint(k)+delta)
}

func (s *State) subPool(pool, asset string, delta uint64) error {
	k := fmt.Sprintf(kPool, pool, asset)
	cur := s.getUint(k)
	if cur < delta {
		return txErr(CodeInsufficientFunds, "pool %s/%s underfunded", pool, asset)
	}
	s.setUint(k, cur-delta)
	return nil
}

// Supply returns total ever-minted units of an asset.
func (s *State) Supply(asset string) uint64 { return s.getUint(fmt.Sprintf(kSupply, asset)) }

// Burned returns total burned units of an asset.
func (s *State) Burned(asset string) uint64 { return s.getUint(fmt.Sprintf(kBurned, asset)) }

func (s *State) addBurned(asset string, n uint64) {
	k := fmt.Sprintf(kBurned, asset)
	s.setUint(k, s.getUint(k)+n)
}

// Asset returns an asset record.
func (s *State) Asset(id string) (protocol.Asset, bool, error) {
	b, ok := s.get(fmt.Sprintf(kAsset, id))
	if !ok {
		return protocol.Asset{}, false, nil
	}
	m, err := protocol.DecodeMap(b)
	if err != nil {
		return protocol.Asset{}, false, fmt.Errorf("asset %s: %w", id, err)
	}
	a, err := protocol.AssetFromCBOR(m)
	if err != nil {
		return protocol.Asset{}, false, err
	}
	return a, true, nil
}

func (s *State) putAsset(a protocol.Asset) error {
	b, err := protocol.Encode(a.ToCBOR())
	if err != nil {
		return err
	}
	s.set(fmt.Sprintf(kAsset, a.ID), b)
	return nil
}

// Assets returns every registered asset ID, sorted.
func (s *State) Assets() []string {
	var out []string
	prefix := "asset/"
	for _, k := range s.keysWithPrefix(prefix) {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	sort.Strings(out)
	return out
}

// Escrow returns an escrow record.
func (s *State) Escrow(id string) (protocol.Escrow, bool, error) {
	b, ok := s.get(fmt.Sprintf(kEscrow, id))
	if !ok {
		return protocol.Escrow{}, false, nil
	}
	m, err := protocol.DecodeMap(b)
	if err != nil {
		return protocol.Escrow{}, false, err
	}
	e, err := protocol.EscrowFromCBOR(m)
	if err != nil {
		return protocol.Escrow{}, false, err
	}
	return e, true, nil
}

func (s *State) putEscrow(e protocol.Escrow) error {
	b, err := protocol.Encode(e.ToCBOR())
	if err != nil {
		return err
	}
	s.set(fmt.Sprintf(kEscrow, e.ID), b)
	return nil
}

// Intent returns a payment intent.
func (s *State) Intent(id string) (protocol.Intent, bool, error) {
	b, ok := s.get(fmt.Sprintf(kIntent, id))
	if !ok {
		return protocol.Intent{}, false, nil
	}
	m, err := protocol.DecodeMap(b)
	if err != nil {
		return protocol.Intent{}, false, err
	}
	in, err := protocol.IntentFromCBOR(m)
	if err != nil {
		return protocol.Intent{}, false, err
	}
	return in, true, nil
}

func (s *State) putIntent(in protocol.Intent) error {
	b, err := protocol.Encode(in.ToCBOR())
	if err != nil {
		return err
	}
	s.set(fmt.Sprintf(kIntent, in.ID), b)
	return nil
}

// Subscription returns a recurring-payment authorization.
func (s *State) Subscription(id string) (protocol.Subscription, bool, error) {
	b, ok := s.get(fmt.Sprintf(kSub, id))
	if !ok {
		return protocol.Subscription{}, false, nil
	}
	m, err := protocol.DecodeMap(b)
	if err != nil {
		return protocol.Subscription{}, false, err
	}
	sub, err := protocol.SubscriptionFromCBOR(m)
	if err != nil {
		return protocol.Subscription{}, false, err
	}
	return sub, true, nil
}

func (s *State) putSubscription(sub protocol.Subscription) error {
	b, err := protocol.Encode(sub.ToCBOR())
	if err != nil {
		return err
	}
	s.set(fmt.Sprintf(kSub, sub.ID), b)
	return nil
}

// Transfer returns the index entry for a finalized transfer.
func (s *State) Transfer(hash string) (protocol.Transfer, bool, error) {
	b, ok := s.get(fmt.Sprintf(kTransfer, hash))
	if !ok {
		return protocol.Transfer{}, false, nil
	}
	m, err := protocol.DecodeMap(b)
	if err != nil {
		return protocol.Transfer{}, false, err
	}
	t, err := protocol.TransferFromCBOR(m)
	if err != nil {
		return protocol.Transfer{}, false, err
	}
	return t, true, nil
}

func (s *State) putTransfer(hash string, t protocol.Transfer) error {
	b, err := protocol.Encode(t.ToCBOR())
	if err != nil {
		return err
	}
	s.set(fmt.Sprintf(kTransfer, hash), b)
	return nil
}

// Refunded returns the total already refunded against an original transfer.
func (s *State) Refunded(hash string) uint64 {
	return s.getUint(fmt.Sprintf(kRefunded, hash))
}

// Allowance returns the remaining allowance for spender on owner's asset.
func (s *State) Allowance(owner, spender, asset string) uint64 {
	return s.getUint(fmt.Sprintf(kAllowance, owner, spender, asset))
}

// AllowanceExpiry returns the allowance expiry (0 = none).
func (s *State) AllowanceExpiry(owner, spender, asset string) uint64 {
	return s.getUint(fmt.Sprintf(kAllowExp, owner, spender, asset))
}

// Route returns the ARCE conversion rate for a fee asset: ARCE base units per
// 1e8 base units of the asset (0 = no route).
func (s *State) Route(asset string) uint64 { return s.getUint(fmt.Sprintf(kRoute, asset)) }

// SetRoute installs a fee-conversion route. Governance-gated in production;
// exposed as an admin operation for devnet bootstrap.
func (s *State) SetRoute(asset string, rate uint64) {
	if rate == 0 {
		s.del(fmt.Sprintf(kRoute, asset))
		return
	}
	s.setUint(fmt.Sprintf(kRoute, asset), rate)
}

// AccountInfo is a read model for an account.
type AccountInfo struct {
	Address  string            `json:"address"`
	Nonce    uint64            `json:"nonce"`
	Auth     string            `json:"auth"`
	Balances map[string]uint64 `json:"balances"`
}

// Nonce returns the next nonce an address must sign with.
func (s *State) Nonce(addr string) uint64 { return s.getUint(fmt.Sprintf(kNonce, addr)) }

// Account returns an account read model. Created is false when the account has
// no state yet.
func (s *State) Account(addr string) (AccountInfo, bool) {
	info := AccountInfo{Address: addr, Balances: map[string]uint64{}}
	auth, ok := s.get(fmt.Sprintf(kAuth, addr))
	if ok {
		info.Auth = accountAuth(auth)
	}
	info.Nonce = s.getUint(fmt.Sprintf(kNonce, addr))
	// Every asset with a balance anywhere has a held total, and assets are
	// few, so look each one up instead of scanning the state.
	for asset := range s.held {
		if raw, has := s.get(fmt.Sprintf(kBalance, addr, asset)); has {
			info.Balances[asset] = decodeUint(raw)
		}
	}
	return info, ok || info.Nonce > 0 || len(info.Balances) > 0
}

func (s *State) ensureAccount(addr string) {
	if _, ok := s.get(fmt.Sprintf(kAuth, addr)); !ok {
		s.set(fmt.Sprintf(kAuth, addr), []byte(protocol.SuiteEd25519))
	}
}

// CheckConservation verifies sum(balances)+pools+escrow+burned == supply for
// one asset. It is consensus-critical and never optional.
func (s *State) CheckConservation(asset string) error {
	balances := s.held[asset]
	held := s.getUint(fmt.Sprintf(kEscrowAmt, asset))
	burned := s.Burned(asset)
	supply := s.Supply(asset)
	total := balances + held + burned
	if total != supply {
		return fmt.Errorf("%w: asset %s: balances(%d)+escrow(%d)+burned(%d)=%d != supply(%d)",
			ErrConservation, asset, balances, held, burned, total, supply)
	}
	return nil
}

// CheckAll verifies conservation for every registered asset and that the
// staking pools back every claim. It also recounts the running held totals
// that make per-transaction checks O(1), so a drift in that bookkeeping cannot
// hide a supply bug past the end of a block. It runs once per block, so all of
// it shares one pass over the state.
func (s *State) CheckAll() error {
	recount := map[string]uint64{}
	var assets, unbondingKeys []string
	var stake uint64
	s.tree.Range(func(k string, v []byte) {
		if asset, ok := heldAsset(k); ok {
			recount[asset] += decodeUint(v)
			return
		}
		switch {
		case strings.HasPrefix(k, "asset/"):
			assets = append(assets, strings.TrimPrefix(k, "asset/"))
		case strings.HasPrefix(k, "stake/"):
			stake += decodeUint(v)
		case strings.HasPrefix(k, "unbonding/"):
			unbondingKeys = append(unbondingKeys, k)
		}
	})
	for asset, sum := range recount {
		if s.held[asset] != sum {
			return fmt.Errorf("%w: held total for %s is %d, recount %d", ErrInvariant, asset, s.held[asset], sum)
		}
	}
	for asset, sum := range s.held {
		if sum != 0 && recount[asset] != sum {
			return fmt.Errorf("%w: held total for %s is %d, recount %d", ErrInvariant, asset, sum, recount[asset])
		}
	}
	sort.Strings(assets)
	for _, id := range assets {
		if err := s.CheckConservation(id); err != nil {
			return err
		}
	}
	sort.Strings(unbondingKeys)
	var unbonding uint64
	for _, k := range unbondingKeys {
		entry, err := s.unbondingAt(k)
		if err != nil {
			return err
		}
		unbonding += entry.Amount
	}
	return s.checkStakePools(stake, unbonding)
}
