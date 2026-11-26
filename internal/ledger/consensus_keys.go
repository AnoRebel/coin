package ledger

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"

	"github.com/anorebel/coin/internal/protocol"
)

// Consensus keys are the CometBFT validator keys. The ledger learns the
// genesis set at InitChain and changes it only through rotate_consensus_key,
// which swaps one validator's key for a new one with the same voting power.
//
// State keys, per hex-encoded Ed25519 public key:
//
//	consensus_key/<pub>/power  voting power; 0 marks a retired key
//	consensus_key/<pub>/since  height the key became active (0 for genesis)
//
// A retired key keeps its entry forever, so no key is ever reused. That makes
// a rotation impossible to replay: its new key already exists.

const (
	kConsensusPower = "consensus_key/%s/power"
	kConsensusSince = "consensus_key/%s/since"
	rotationDomain  = "arne-rotate-consensus-key-v1"
)

// ConsensusKey is one entry of the validator set.
type ConsensusKey struct {
	PubKey []byte
	Power  int64
}

// ValidatorUpdate is a change CometBFT applies to the validator set two
// heights after the block that produced it. Power 0 removes the key.
type ValidatorUpdate struct {
	PubKey []byte
	Power  int64
}

// SetGenesisValidators records the genesis validator set. It is called once,
// from InitChain, before the first block; calling it again with the same set
// changes nothing. Only Ed25519 keys can be rotated, so others are skipped.
func (s *State) SetGenesisValidators(keys []ConsensusKey) error {
	if s.Height() != 0 {
		return fmt.Errorf("%w: genesis validators after height 0", ErrInvariant)
	}
	for _, k := range keys {
		if len(k.PubKey) != ed25519.PublicKeySize || k.Power <= 0 {
			continue
		}
		pub := hex.EncodeToString(k.PubKey)
		s.setUint(fmt.Sprintf(kConsensusPower, pub), uint64(k.Power))
		s.setUint(fmt.Sprintf(kConsensusSince, pub), 0)
	}
	return nil
}

// ConsensusPower returns a key's voting power and whether the key was ever
// part of the set.
func (s *State) ConsensusPower(pub []byte) (int64, bool) {
	raw, ok := s.get(fmt.Sprintf(kConsensusPower, hex.EncodeToString(pub)))
	if !ok {
		return 0, false
	}
	return int64(decodeUint(raw)), true
}

// RotationMessage is what both the old and the new consensus key sign. It
// binds the chain, so a rotation cannot be replayed on another network.
func RotationMessage(chain string, oldPub, newPub []byte) ([]byte, error) {
	return protocol.Encode(map[string]any{
		"domain": rotationDomain, "chain": chain, "old": oldPub, "new": newPub,
	})
}

func (s *State) execRotateConsensusKey(tx protocol.Tx, r *Receipt) error {
	oldPub, err := payloadBytes(tx.Payload, "old")
	if err != nil {
		return err
	}
	newPub, err := payloadBytes(tx.Payload, "new")
	if err != nil {
		return err
	}
	oldSig, err := payloadBytes(tx.Payload, "old_sig")
	if err != nil {
		return err
	}
	newSig, err := payloadBytes(tx.Payload, "new_sig")
	if err != nil {
		return err
	}
	if len(tx.Payload) != 4 {
		return txErr(CodeInvalidPayload, "payload must be {old, new, old_sig, new_sig}")
	}
	if len(oldPub) != ed25519.PublicKeySize || len(newPub) != ed25519.PublicKeySize {
		return txErr(CodeInvalidPayload, "consensus keys must be 32-byte Ed25519 public keys")
	}
	power, known := s.ConsensusPower(oldPub)
	if !known || power == 0 {
		return txErr(CodeUnauthorized, "old key is not an active validator key")
	}
	if _, used := s.ConsensusPower(newPub); used {
		return txErr(CodeInvalidPayload, "new key was already used; consensus keys are never reused")
	}
	oldHex := hex.EncodeToString(oldPub)
	if since := s.getUint(fmt.Sprintf(kConsensusSince, oldHex)); since != 0 && since == s.Height() {
		// Two rotations of one validator in a block would send CometBFT
		// conflicting updates for the middle key.
		return txErr(CodeInvalidPayload, "this key became active in this block; rotate it in a later block")
	}
	msg, err := RotationMessage(s.Chain, oldPub, newPub)
	if err != nil {
		return err
	}
	if !ed25519.Verify(oldPub, msg, oldSig) {
		return txErr(CodeUnauthorized, "old key signature does not verify")
	}
	if !ed25519.Verify(newPub, msg, newSig) {
		return txErr(CodeUnauthorized, "new key signature does not verify")
	}
	newHex := hex.EncodeToString(newPub)
	s.setUint(fmt.Sprintf(kConsensusPower, oldHex), 0)
	s.setUint(fmt.Sprintf(kConsensusPower, newHex), uint64(power))
	s.setUint(fmt.Sprintf(kConsensusSince, newHex), s.Height())
	r.Events = append(r.Events, Event{Type: "rotate_consensus_key", Attrs: map[string]string{
		"old": oldHex, "new": newHex, "power": strconv.FormatInt(power, 10),
	}})
	return nil
}

// ValidatorUpdates derives a block's validator-set changes from its
// successful rotations, in transaction order: each retires the old key and
// adds the new one with the same power. A failed rotation leaves no event, and
// the rules above keep keys unique within a block.
func ValidatorUpdates(receipts []Receipt) []ValidatorUpdate {
	var out []ValidatorUpdate
	for _, r := range receipts {
		if !r.Success {
			continue
		}
		for _, e := range r.Events {
			if e.Type != "rotate_consensus_key" {
				continue
			}
			oldPub, err1 := hex.DecodeString(e.Attrs["old"])
			newPub, err2 := hex.DecodeString(e.Attrs["new"])
			power, err3 := strconv.ParseInt(e.Attrs["power"], 10, 64)
			if err1 != nil || err2 != nil || err3 != nil {
				continue
			}
			out = append(out, ValidatorUpdate{PubKey: oldPub, Power: 0}, ValidatorUpdate{PubKey: newPub, Power: power})
		}
	}
	return out
}

// ConsensusKeys lists the active validator keys, sorted by key.
func (s *State) ConsensusKeys() []ConsensusKey {
	var out []ConsensusKey
	for _, k := range s.keysWithPrefix("consensus_key/") {
		if len(k) != len("consensus_key/")+64+len("/power") || k[len(k)-6:] != "/power" {
			continue
		}
		raw, _ := s.get(k)
		power := int64(decodeUint(raw))
		if power == 0 {
			continue
		}
		pub, err := hex.DecodeString(k[len("consensus_key/") : len("consensus_key/")+64])
		if err != nil {
			continue
		}
		out = append(out, ConsensusKey{PubKey: pub, Power: power})
	}
	sort.Slice(out, func(i, j int) bool { return hex.EncodeToString(out[i].PubKey) < hex.EncodeToString(out[j].PubKey) })
	return out
}
