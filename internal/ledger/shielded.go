package ledger

import (
	"encoding/hex"
	"fmt"

	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
)

// MaxShieldedItems bounds inputs, and separately outputs, per transaction so
// one proof set cannot dominate a block. Wallets use it to plan note selection.
const MaxShieldedItems = 8

// poolStore adapts the journaled state to the shielded pool's Store interface,
// so a failed transaction rolls the pool back with everything else.
type poolStore struct{ s *State }

func (p poolStore) Get(key string) ([]byte, bool) { return p.s.get(key) }
func (p poolStore) Set(key string, value []byte)  { p.s.set(key, value) }
func (p poolStore) Keys() []string                { return p.s.tree.Keys() }

// ShieldedPool returns the pool view backed by this state.
func (s *State) ShieldedPool() *shielded.Pool { return shielded.NewPool(poolStore{s}) }

// ShieldedReserve is the public reserve held by the pool for one asset.
type ShieldedReserve struct {
	Asset  string `json:"asset"`
	Amount uint64 `json:"amount"`
}

// ShieldedReserve returns the pool's reserve for one asset.
func (s *State) ShieldedReserve(asset string) uint64 {
	return s.getUint(fmt.Sprintf(kPool, PoolShielded, asset))
}

// ShieldedNote is one stored note as a wallet sees it. The amount is not here:
// only the sealed envelope holds it.
type ShieldedNote struct {
	Commitment    string `json:"commitment"`
	Asset         string `json:"asset"`
	Owner         string `json:"owner"`
	CV            string `json:"cv"`
	D             string `json:"d"`
	Enc           string `json:"enc"`
	Spent         bool   `json:"spent"`
	NullifierBase string `json:"nullifier_base"`
}

// ShieldedNotes pages the notes addressed to one owner key. after is the last
// commitment of the previous page; the returned cursor is empty on the last
// page.
func (s *State) ShieldedNotes(owner shielded.Point, after string, limit int) ([]ShieldedNote, string) {
	prefix := "shielded/owner/" + owner.String() + "/"
	out := []ShieldedNote{}
	cursor := ""
	pool := s.ShieldedPool()
	for _, k := range s.keysWithPrefix(prefix) {
		if len(k) <= len(prefix) || k[:len(prefix)] != prefix {
			continue
		}
		cmHex := k[len(prefix):]
		if after != "" && cmHex <= after {
			continue
		}
		raw, err := hex.DecodeString(cmHex)
		if err != nil {
			continue
		}
		cm, err := shielded.ParsePoint(raw)
		if err != nil {
			continue
		}
		rec, ok := pool.Note(cm)
		if !ok {
			continue
		}
		out = append(out, ShieldedNote{
			Commitment: cm.String(), Asset: rec.Asset, Owner: rec.Owner.String(),
			CV: rec.CV.String(), D: hex.EncodeToString(rec.D),
			Enc: hex.EncodeToString(rec.Enc), Spent: pool.SpentNote(cm),
			NullifierBase: shielded.NullifierBase(cm).String(),
		})
		if len(out) == limit {
			cursor = cmHex
			break
		}
	}
	return out, cursor
}

// ShieldedReserves lists the pool's per-asset reserves.
func (s *State) ShieldedReserves() []ShieldedReserve {
	out := []ShieldedReserve{}
	prefix := fmt.Sprintf("pool/%s/", PoolShielded)
	for _, k := range s.keysWithPrefix(prefix) {
		if len(k) <= len(prefix) || k[:len(prefix)] != prefix {
			continue
		}
		out = append(out, ShieldedReserve{Asset: k[len(prefix):], Amount: s.getUint(k)})
	}
	sortReserves(out)
	return out
}

func sortReserves(r []ShieldedReserve) {
	for i := 1; i < len(r); i++ {
		for j := i; j > 0 && r[j].Asset < r[j-1].Asset; j-- {
			r[j], r[j-1] = r[j-1], r[j]
		}
	}
}

type spendInput struct {
	cm    shielded.Point
	nf    shielded.Point
	proof []byte
}

func payloadBytes(m map[string]any, key string) ([]byte, error) {
	v, ok := m[key]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrMissingField, key)
	}
	b, ok := v.([]byte)
	if !ok {
		return nil, txErr(CodeInvalidPayload, "%s must be bytes", key)
	}
	return b, nil
}

func payloadPoint(m map[string]any, key string) (shielded.Point, error) {
	b, err := payloadBytes(m, key)
	if err != nil {
		return shielded.Point{}, err
	}
	p, err := shielded.ParsePoint(b)
	if err != nil {
		return shielded.Point{}, txErr(CodeInvalidPayload, "%s: %v", key, err)
	}
	return p, nil
}

func payloadMaps(m map[string]any, key string, max int) ([]map[string]any, error) {
	raw, ok := m[key]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrMissingField, key)
	}
	list, ok := raw.([]any)
	if !ok || len(list) == 0 || len(list) > max {
		return nil, txErr(CodeInvalidPayload, "%s must be 1-%d items", key, max)
	}
	out := make([]map[string]any, len(list))
	for i, item := range list {
		item, ok := item.(map[string]any)
		if !ok {
			return nil, txErr(CodeInvalidPayload, "%s[%d] must be an object", key, i)
		}
		out[i] = item
	}
	return out, nil
}

func payloadOutputs(m map[string]any) ([]shielded.Output, error) {
	items, err := payloadMaps(m, "outputs", MaxShieldedItems)
	if err != nil {
		return nil, err
	}
	out := make([]shielded.Output, len(items))
	for i, item := range items {
		cm, err := payloadPoint(item, "cm")
		if err != nil {
			return nil, err
		}
		cv, err := payloadPoint(item, "cv")
		if err != nil {
			return nil, err
		}
		owner, err := payloadPoint(item, "owner")
		if err != nil {
			return nil, err
		}
		d, err := payloadBytes(item, "d")
		if err != nil {
			return nil, err
		}
		proof, err := payloadBytes(item, "proof")
		if err != nil {
			return nil, err
		}
		enc, err := payloadBytes(item, "enc")
		if err != nil {
			return nil, err
		}
		out[i] = shielded.Output{CM: cm, CV: cv, Owner: owner, D: d, Proof: proof, Enc: enc}
	}
	return out, nil
}

func payloadInputs(m map[string]any) ([]spendInput, error) {
	items, err := payloadMaps(m, "inputs", MaxShieldedItems)
	if err != nil {
		return nil, err
	}
	out := make([]spendInput, len(items))
	for i, item := range items {
		cm, err := payloadPoint(item, "cm")
		if err != nil {
			return nil, err
		}
		nf, err := payloadPoint(item, "nf")
		if err != nil {
			return nil, err
		}
		proof, err := payloadBytes(item, "proof")
		if err != nil {
			return nil, err
		}
		out[i] = spendInput{cm: cm, nf: nf, proof: proof}
	}
	return out, nil
}

func outputsToPoints(out []shielded.Output) []shielded.Point {
	pts := make([]shielded.Point, len(out))
	for i, o := range out {
		pts[i] = o.CV
	}
	return pts
}

// spendInputs authorizes every input and returns their value commitments.
func (s *State) spendInputs(asset string, inputs []spendInput) ([]shielded.Point, error) {
	pool := s.ShieldedPool()
	pts := make([]shielded.Point, len(inputs))
	for i, in := range inputs {
		rec, err := pool.Spend(asset, in.cm, in.nf, in.proof)
		if err != nil {
			return nil, txErr(CodeInvalidPayload, "input %d: %v", i, err)
		}
		pts[i] = rec.CV
	}
	return pts, nil
}

// WarmProofs verifies the range proofs a transaction carries and remembers the
// results. It reads no state, so it needs no lock.
func WarmProofs(tx protocol.Tx) bool {
	outputs, err := payloadOutputs(tx.Payload)
	if err != nil {
		return true
	}
	for _, out := range outputs {
		if shielded.WarmRange(out) != nil {
			return false
		}
	}
	return true
}

// PrecheckShielded is the part of CheckTx that costs almost nothing: expiry,
// nonce, funds, unspent notes, and new outputs. It verifies no signature or proof, so passing
// it admits nothing new. It decides whether a shielded transaction is worth
// proof checking, and whether one that was admitted before is still worth keeping.
func (s *State) PrecheckShielded(tx protocol.Tx, now uint64) error {
	if tx.ExpiresAt != 0 && now > tx.ExpiresAt {
		return txErr(CodeExpired, "expired at %d", tx.ExpiresAt)
	}
	cur := s.Nonce(tx.Signer)
	// Only the next nonce: one further ahead may never be included, and would
	// hold one of the few places for pending shielded transactions for free.
	if tx.Nonce != cur {
		return txErr(CodeBadNonce, "a shielded transaction needs the next nonce %d, got %d; wait for earlier transactions first", cur, tx.Nonce)
	}
	fee, ok := protocol.Fee(s.Params.BaseFee, tx.PriorityFee, tx.Type, tx.Payload)
	if !ok || tx.MaxFee < fee {
		return txErr(CodeFeeTooLow, "fee %d above max_fee %d", fee, tx.MaxFee)
	}
	if s.Balance(tx.Signer, tx.FeeAsset) < fee {
		return txErr(CodeInsufficientFunds, "insufficient %s balance", tx.FeeAsset)
	}
	pool := s.ShieldedPool()
	if _, ok := tx.Payload["outputs"]; ok {
		outputs, err := payloadMaps(tx.Payload, "outputs", MaxShieldedItems)
		if err != nil {
			return err
		}
		for i, output := range outputs {
			cm, err := payloadBytes(output, "cm")
			if err != nil {
				return err
			}
			if len(cm) != len(shielded.Point{}) {
				return txErr(CodeInvalidPayload, "output %d: point length", i)
			}
			if _, ok := pool.Note(shielded.Point(cm)); ok {
				return txErr(CodeInvalidPayload, "output %d: note already exists", i)
			}
		}
	}
	if tx.Type == protocol.TxShield {
		asset, _ := tx.Payload["asset"].(string)
		amount, _ := tx.Payload["amount"].(uint64)
		if s.Balance(tx.Signer, asset) < amount {
			return txErr(CodeInsufficientFunds, "insufficient %s balance", asset)
		}
		return nil
	}
	inputs, err := payloadMaps(tx.Payload, "inputs", MaxShieldedItems)
	if err != nil {
		return err
	}
	for i, input := range inputs {
		cm, err := payloadBytes(input, "cm")
		if err != nil {
			return err
		}
		nf, err := payloadBytes(input, "nf")
		if err != nil {
			return err
		}
		if len(cm) != len(shielded.Point{}) || len(nf) != len(shielded.Point{}) {
			return txErr(CodeInvalidPayload, "input %d: point length", i)
		}
		if _, ok := pool.Note(shielded.Point(cm)); !ok {
			return txErr(CodeInvalidPayload, "input %d: %v", i, shielded.ErrUnknown)
		}
		if pool.SpentNote(shielded.Point(cm)) || pool.Spent(shielded.Point(nf)) {
			return txErr(CodeInvalidPayload, "input %d: %v", i, shielded.ErrDoubleUse)
		}
	}
	return nil
}

func (s *State) insertOutputs(asset string, outputs []shielded.Output) error {
	pool := s.ShieldedPool()
	for i, out := range outputs {
		if err := pool.Insert(asset, out); err != nil {
			return txErr(CodeInvalidPayload, "output %d: %v", i, err)
		}
	}
	return nil
}

func (s *State) execShield(tx protocol.Tx, r *Receipt) error {
	asset, err := payloadString(tx.Payload, "asset")
	if err != nil {
		return err
	}
	amount, err := payloadUint(tx.Payload, "amount")
	if err != nil {
		return err
	}
	if amount == 0 {
		return txErr(CodeInvalidPayload, "amount must be positive")
	}
	if err := s.requireAsset(asset); err != nil {
		return err
	}
	if err := s.checkShieldedPolicy(tx, r.Height, asset, amount, "shield"); err != nil {
		return err
	}
	outputs, err := payloadOutputs(tx.Payload)
	if err != nil {
		return err
	}
	netR, err := payloadBytes(tx.Payload, "net_r")
	if err != nil {
		return err
	}
	if err := shielded.VerifyBalance(nil, outputsToPoints(outputs), amount, 0, netR); err != nil {
		return txErr(CodeInvalidPayload, "%v", err)
	}
	// Take the funds before checking range proofs, which are slow.
	if err := s.subBalance(tx.Signer, asset, amount); err != nil {
		return err
	}
	s.addPool(PoolShielded, asset, amount)
	if err := s.insertOutputs(asset, outputs); err != nil {
		return err
	}
	r.Events = append(r.Events, Event{Type: "shield", Attrs: map[string]string{
		"from": tx.Signer, "asset": asset, "amount": fmt.Sprint(amount),
		"outputs": fmt.Sprint(len(outputs)),
	}})
	return nil
}

func (s *State) execShieldedTransfer(tx protocol.Tx, r *Receipt) error {
	asset, err := payloadString(tx.Payload, "asset")
	if err != nil {
		return err
	}
	if err := s.requireAsset(asset); err != nil {
		return err
	}
	if err := s.checkShieldedPolicy(tx, r.Height, asset, 0, "shielded_transfer"); err != nil {
		return err
	}
	inputs, err := payloadInputs(tx.Payload)
	if err != nil {
		return err
	}
	outputs, err := payloadOutputs(tx.Payload)
	if err != nil {
		return err
	}
	netR, err := payloadBytes(tx.Payload, "net_r")
	if err != nil {
		return err
	}
	inCVs, err := s.spendInputs(asset, inputs)
	if err != nil {
		return err
	}
	if err := shielded.VerifyBalance(inCVs, outputsToPoints(outputs), 0, 0, netR); err != nil {
		return txErr(CodeInvalidPayload, "%v", err)
	}
	if err := s.insertOutputs(asset, outputs); err != nil {
		return err
	}
	r.Events = append(r.Events, Event{Type: "shielded_transfer", Attrs: map[string]string{
		"asset": asset, "inputs": fmt.Sprint(len(inputs)), "outputs": fmt.Sprint(len(outputs)),
	}})
	return nil
}

func (s *State) execUnshield(tx protocol.Tx, r *Receipt) error {
	asset, err := payloadString(tx.Payload, "asset")
	if err != nil {
		return err
	}
	amount, err := payloadUint(tx.Payload, "amount")
	if err != nil {
		return err
	}
	if amount == 0 {
		return txErr(CodeInvalidPayload, "amount must be positive")
	}
	to, err := payloadString(tx.Payload, "to")
	if err != nil {
		return err
	}
	if err := s.requireAsset(asset); err != nil {
		return err
	}
	if err := s.requireAddress(to); err != nil {
		return err
	}
	if err := s.checkShieldedPolicy(tx, r.Height, asset, amount, "unshield"); err != nil {
		return err
	}
	inputs, err := payloadInputs(tx.Payload)
	if err != nil {
		return err
	}
	netR, err := payloadBytes(tx.Payload, "net_r")
	if err != nil {
		return err
	}
	var outputs []shielded.Output
	if _, ok := tx.Payload["outputs"]; ok {
		outputs, err = payloadOutputs(tx.Payload)
		if err != nil {
			return err
		}
	}
	inCVs, err := s.spendInputs(asset, inputs)
	if err != nil {
		return err
	}
	if err := shielded.VerifyBalance(inCVs, outputsToPoints(outputs), 0, amount, netR); err != nil {
		return txErr(CodeInvalidPayload, "%v", err)
	}
	if len(outputs) > 0 {
		if err := s.insertOutputs(asset, outputs); err != nil {
			return err
		}
	}
	if err := s.subPool(PoolShielded, asset, amount); err != nil {
		return err
	}
	s.ensureAccount(to)
	s.addBalance(to, asset, amount)
	r.Events = append(r.Events, Event{Type: "unshield", Attrs: map[string]string{
		"to": to, "asset": asset, "amount": fmt.Sprint(amount),
		"inputs": fmt.Sprint(len(inputs)), "change": fmt.Sprint(len(outputs)),
	}})
	return nil
}
