package ledger

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
)

// TestShieldedTransferMetadataMinimized checks the boundary the API exposes:
// a private transfer carries the asset and output counts, never the hidden
// amount. Shield and unshield are public legs and are allowed to show it.
func TestShieldedTransferMetadataMinimized(t *testing.T) {
	f := newFixture(t)
	native := protocol.NativeAsset(testNet)
	alice := testSpendKey(t, 1)
	bob := testSpendKey(t, 2)

	const hidden = uint64(987654321)
	note := shielded.Note{Asset: native, Amount: hidden, Owner: alice.Owner(), Rcm: [32]byte{1}}
	out := testOutput(t, note, alice.IncomingKey().Public(), testRand(3))
	if r := f.apply(t, f.tx(t, f.alice, protocol.TxShield, map[string]any{
		"asset": native, "amount": hidden,
		"outputs": []any{outPayload(out)},
		"net_r":   shielded.NetBlinding(nil, []shielded.Note{note}),
	}, 0)); !r.Success {
		t.Fatalf("shield: %s %s", r.Code, r.Error)
	}

	bobNote := shielded.Note{Asset: native, Amount: hidden, Owner: bob.Owner(), Rcm: [32]byte{2}}
	bobOut := testOutput(t, bobNote, bob.IncomingKey().Public(), testRand(4))
	cm, nf, proof := makeSpendInput(t, alice, note)
	tx := f.tx(t, f.alice, protocol.TxShieldedTransfer, map[string]any{
		"asset": native, "inputs": []any{inPayload(cm, nf, proof)},
		"outputs": []any{outPayload(bobOut)},
		"net_r":   shielded.NetBlinding([]shielded.Note{note}, []shielded.Note{bobNote}),
	}, 1)
	if _, ok := tx.Payload["amount"]; ok {
		t.Fatal("shielded transfer payload carries an amount")
	}
	r := f.apply(t, tx)
	if !r.Success {
		t.Fatalf("transfer: %s %s", r.Code, r.Error)
	}

	var event *Event
	for i := range r.Events {
		if r.Events[i].Type == "shielded_transfer" {
			event = &r.Events[i]
		}
	}
	if event == nil {
		t.Fatal("no shielded_transfer event")
	}
	// Only admission and ordering context survives; the hidden amount and the
	// note plaintext never reach the receipt the API returns.
	want := map[string]bool{"asset": true, "inputs": true, "outputs": true}
	if len(event.Attrs) != len(want) {
		t.Fatalf("event attrs = %v", event.Attrs)
	}
	for key := range event.Attrs {
		if !want[key] {
			t.Fatalf("event exposes %q: %v", key, event.Attrs)
		}
	}

	body, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "987654321") {
		t.Fatalf("receipt leaks hidden amount: %s", body)
	}
}
