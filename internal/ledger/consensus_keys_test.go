package ledger

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
)

func consensusKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

func rotation(t *testing.T, chain string, oldKey, newKey ed25519.PrivateKey) map[string]any {
	t.Helper()
	oldPub, newPub := oldKey.Public().(ed25519.PublicKey), newKey.Public().(ed25519.PublicKey)
	msg, err := RotationMessage(chain, oldPub, newPub)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"old": []byte(oldPub), "new": []byte(newPub),
		"old_sig": ed25519.Sign(oldKey, msg), "new_sig": ed25519.Sign(newKey, msg),
	}
}

func pubOf(k ed25519.PrivateKey) []byte { return []byte(k.Public().(ed25519.PublicKey)) }

func TestRotateConsensusKey(t *testing.T) {
	f := newFixture(t)
	a, b := consensusKey(t), consensusKey(t)
	if err := f.state.SetGenesisValidators([]ConsensusKey{{PubKey: pubOf(a), Power: 10}, {PubKey: pubOf(b), Power: 5}}); err != nil {
		t.Fatal(err)
	}
	f.state.SetHeight(3)
	a2 := consensusKey(t)
	r := f.apply(t, f.tx(t, f.carol, protocol.TxRotateConsensusKey, rotation(t, "arne-devnet-1", a, a2), 0))
	if !r.Success {
		t.Fatalf("rotation failed: %s %s", r.Code, r.Error)
	}
	if p, ok := f.state.ConsensusPower(pubOf(a)); !ok || p != 0 {
		t.Fatalf("old key power = %d, %v; want a retired entry", p, ok)
	}
	if p, _ := f.state.ConsensusPower(pubOf(a2)); p != 10 {
		t.Fatalf("new key power = %d", p)
	}
	updates := ValidatorUpdates([]Receipt{r})
	if len(updates) != 2 || !bytes.Equal(updates[0].PubKey, pubOf(a)) || updates[0].Power != 0 ||
		!bytes.Equal(updates[1].PubKey, pubOf(a2)) || updates[1].Power != 10 {
		t.Fatalf("updates = %+v", updates)
	}
	if keys := f.state.ConsensusKeys(); len(keys) != 2 {
		t.Fatalf("active keys = %d", len(keys))
	}

	refused := func(name string, payload map[string]any, code Code) {
		t.Helper()
		r := f.apply(t, f.tx(t, f.carol, protocol.TxRotateConsensusKey, payload, 0))
		if r.Success || r.Code != code {
			t.Fatalf("%s: success=%v code=%s (%s)", name, r.Success, r.Code, r.Error)
		}
		if len(ValidatorUpdates([]Receipt{r})) != 0 {
			t.Fatalf("%s: a refused rotation produced an update", name)
		}
	}
	// The new key cannot rotate again in the block it became active.
	refused("same block", rotation(t, "arne-devnet-1", a2, consensusKey(t)), CodeInvalidPayload)
	// Replaying the rotation: the new key already exists.
	refused("replay", rotation(t, "arne-devnet-1", a, a2), CodeUnauthorized)
	// A retired key cannot come back.
	f.state.SetHeight(4)
	refused("reuse a retired key", rotation(t, "arne-devnet-1", a2, a), CodeInvalidPayload)
	refused("reuse an active key", rotation(t, "arne-devnet-1", a2, b), CodeInvalidPayload)
	refused("unknown old key", rotation(t, "arne-devnet-1", consensusKey(t), consensusKey(t)), CodeUnauthorized)
	refused("signed for another chain", rotation(t, "arne-testnet-1", b, consensusKey(t)), CodeUnauthorized)
	missingNew := rotation(t, "arne-devnet-1", b, consensusKey(t))
	missingNew["new_sig"] = missingNew["old_sig"]
	refused("new key did not sign", missingNew, CodeUnauthorized)
	extra := rotation(t, "arne-devnet-1", b, consensusKey(t))
	extra["power"] = uint64(100)
	refused("extra field", extra, CodeInvalidPayload)
	short := rotation(t, "arne-devnet-1", b, consensusKey(t))
	short["new"] = []byte{1, 2, 3}
	refused("short key", short, CodeInvalidPayload)

	// One block later the new key rotates normally.
	a3 := consensusKey(t)
	if r := f.apply(t, f.tx(t, f.carol, protocol.TxRotateConsensusKey, rotation(t, "arne-devnet-1", a2, a3), 0)); !r.Success {
		t.Fatalf("second rotation: %s %s", r.Code, r.Error)
	}
	if err := f.state.CheckAll(); err != nil {
		t.Fatal(err)
	}
}

func TestGenesisValidatorsOnlyAtHeightZero(t *testing.T) {
	f := newFixture(t)
	f.state.SetHeight(1)
	if err := f.state.SetGenesisValidators([]ConsensusKey{{PubKey: pubOf(consensusKey(t)), Power: 1}}); err == nil {
		t.Fatal("genesis validators accepted after height 0")
	}
}
