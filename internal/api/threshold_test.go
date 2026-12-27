package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
)

// submitShielded signs, submits, and commits one shielded transaction.
func submitShielded(t *testing.T, n *node.Node, signer *protocol.KeyPair, typ string, payload map[string]any) {
	t.Helper()
	var account ledger.AccountInfo
	_ = n.View(func(st *ledger.State) error {
		account, _ = st.Account(signer.Address)
		return nil
	})
	now := uint64(time.Now().Unix())
	tx := protocol.Tx{
		Version: 1, Network: testNetwork, Chain: "arne-devnet-1", Type: typ, Signer: signer.Address,
		Nonce: account.Nonce, CreatedAt: now, ExpiresAt: now + 3600,
		FeeAsset: protocol.NativeAsset(testNetwork), MaxFee: protocol.DefaultMaxFee(typ, payload), Payload: payload,
	}
	if err := tx.Sign(signer); err != nil {
		t.Fatal(err)
	}
	raw, _ := protocol.Encode(tx.ToCBOR())
	if _, err := n.SubmitTx(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ProduceBlock(now + 1); err != nil {
		t.Fatal(err)
	}
	if r, ok := n.Receipt(mustTxHash(t, tx)); !ok || !r.Success {
		t.Fatalf("%s: %+v", typ, r)
	}
}

func mustTxHash(t *testing.T, tx protocol.Tx) string {
	t.Helper()
	h, err := tx.Hash()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestThresholdVerifyEndpoint(t *testing.T) {
	n, funder := newTestNode(t, 0)
	e := New(n, Config{})
	native := protocol.NativeAsset(testNetwork)
	spend, err := shielded.NewSpendKey(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	var notes []shielded.Note
	var cms []string
	for _, amount := range []uint64{4_000, 3_500} {
		note := shielded.Note{Asset: native, Amount: amount, Owner: spend.Owner()}
		_, _ = rand.Read(note.Rcm[:])
		out, err := shielded.BuildOutput(note, spend.IncomingKey().Public(), nil, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		submitShielded(t, n, funder, protocol.TxShield, map[string]any{
			"asset": native, "amount": amount,
			"outputs": []any{map[string]any{
				"cm": out.CM[:], "cv": out.CV[:], "owner": out.Owner[:], "d": out.D, "proof": out.Proof, "enc": out.Enc,
			}},
			"net_r": shielded.NetBlinding(nil, []shielded.Note{note}),
		})
		notes = append(notes, note)
		cms = append(cms, out.CM.String())
	}

	claim := shielded.ThresholdClaim{Network: testNetwork, Direction: shielded.AtLeast, Bound: 7_000, Context: []byte("acme:n=1")}
	proof, err := shielded.ProveThreshold(spend, notes, claim, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	check := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/shielded/threshold/verify", bytes.NewReader(raw)))
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	request := func(cms []string, bound uint64, context string) map[string]any {
		return map[string]any{
			"commitments": cms, "direction": "at_least", "bound": bound,
			"context": context, "proof": hex.EncodeToString(proof),
		}
	}
	code, got := check(request(cms, 7_000, "acme:n=1"))
	if code != http.StatusOK || got["valid"] != true || got["asset"] != native {
		t.Fatalf("valid proof: %d %v", code, got)
	}
	if _, leaked := got["amount"]; leaked {
		t.Fatal("the response reveals an amount")
	}
	for name, body := range map[string]map[string]any{
		"higher bound":    request(cms, 8_000, "acme:n=1"),
		"other context":   request(cms, 7_000, "other:n=1"),
		"one note only":   request(cms[:1], 7_000, "acme:n=1"),
		"notes reordered": request([]string{cms[1], cms[0]}, 7_000, "acme:n=1"),
	} {
		if code, got := check(body); code != http.StatusOK || got["valid"] != false || got["reason"] == "" {
			t.Fatalf("%s: %d %v", name, code, got)
		}
	}
	other, _ := shielded.Note{Asset: native, Amount: 1, Owner: spend.Owner(), Rcm: [32]byte{1}}.Commitment()
	if code, _ := check(request([]string{cms[0], other.String()}, 7_000, "acme:n=1")); code != http.StatusNotFound {
		t.Fatalf("unknown note: %d", code)
	}
	extra := request(cms, 7_000, "acme:n=1")
	extra["amount"] = 7_500
	if code, _ := check(extra); code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", code)
	}

	// Once a note is spent the same proof no longer counts.
	cm, _ := notes[0].Commitment()
	spendProof, err := spend.SignSpend(cm, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nf := spend.Nullifier(cm)
	submitShielded(t, n, funder, protocol.TxUnshield, map[string]any{
		"asset": native, "amount": notes[0].Amount, "to": funder.Address,
		"inputs": []any{map[string]any{"cm": cm[:], "nf": nf[:], "proof": spendProof}},
		"net_r":  shielded.NetBlinding(notes[:1], nil),
	})
	if code, got := check(request(cms, 7_000, "acme:n=1")); code != http.StatusOK || got["valid"] != false {
		t.Fatalf("spent note: %d %v", code, got)
	}
}
