package tests

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"testing"

	"github.com/anorebel/coin/internal/shielded"
	"github.com/anorebel/coin/internal/smt"
)

func vectorStream(prefix string) io.Reader {
	var buf bytes.Buffer
	var ctr [8]byte
	for i := uint64(0); buf.Len() < 128*1024; i++ {
		binary.BigEndian.PutUint64(ctr[:], i)
		h := sha256.New()
		h.Write([]byte(prefix))
		h.Write(ctr[:])
		buf.Write(h.Sum(nil))
	}
	return &buf
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustPoint(t *testing.T, s string) shielded.Point {
	t.Helper()
	p, err := shielded.ParsePoint(mustHex(t, s))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestShieldedVector replays the shared shielded vectors through the Go
// implementation. The Python suite replays the same file, so a mismatch in any
// encoding or group operation shows up on one side.
func TestShieldedVector(t *testing.T) {
	var f struct {
		OwnerSeed   string `json:"owner_seed"`
		OtherSeed   string `json:"other_seed"`
		AuditorSeed string `json:"auditor_seed"`
		Version     int    `json:"version"`
		RangeBits   int    `json:"range_bits"`
		Generators  struct {
			H     string `json:"h"`
			Asset string `json:"asset"`
			Owner string `json:"owner"`
		} `json:"generators"`
		Notes []struct {
			Asset      string `json:"asset"`
			Amount     uint64 `json:"amount"`
			Owner      string `json:"owner"`
			Rcm        string `json:"rcm"`
			Commitment string `json:"commitment"`
		} `json:"notes"`
		Values []struct {
			Amount     uint64 `json:"amount"`
			RNG        string `json:"rng"`
			Commitment string `json:"commitment"`
			Proof      string `json:"proof"`
			Blinding   string `json:"blinding"`
		} `json:"values"`
		Bindings []struct {
			Index    int    `json:"index"`
			RNG      string `json:"rng"`
			CV       string `json:"cv"`
			Proof    string `json:"proof"`
			D        string `json:"d"`
			Blinding string `json:"blinding"`
		} `json:"bindings"`
		Nullifiers []struct {
			Commitment string `json:"commitment"`
			Nullifier  string `json:"nullifier"`
		} `json:"nullifiers"`
		SpendProofs []struct {
			Commitment string `json:"commitment"`
			RNG        string `json:"rng"`
			Proof      string `json:"proof"`
		} `json:"spend_proofs"`
		Recipient string `json:"recipient"`
		Auditor   string `json:"auditor"`
		Sealed    struct {
			Envelope string `json:"envelope"`
		} `json:"sealed"`
		Outputs []struct {
			Index int    `json:"index"`
			RNG   string `json:"rng"`
			CM    string `json:"cm"`
			CV    string `json:"cv"`
			Owner string `json:"owner"`
			D     string `json:"d"`
			Proof string `json:"proof"`
			Enc   string `json:"enc"`
		} `json:"outputs"`
		Balance struct {
			Shield struct {
				PublicIn uint64 `json:"public_in"`
				NetR     string `json:"net_r"`
			} `json:"shield"`
			Unshield struct {
				PublicOut uint64 `json:"public_out"`
				NetR      string `json:"net_r"`
			} `json:"unshield"`
		} `json:"balance"`
		Pool struct {
			Inserts []struct {
				Asset string `json:"asset"`
				Index int    `json:"index"`
			} `json:"inserts"`
			Spends []struct {
				Case  string `json:"case"`
				Error string `json:"error"`
			} `json:"spends"`
		} `json:"pool"`
	}
	load(t, "shielded.json", &f)

	if f.Version != shielded.Version || f.RangeBits != shielded.RangeBits {
		t.Fatalf("version %d/%d, range %d", f.Version, shielded.RangeBits, f.RangeBits)
	}
	h, asset, owner := shielded.Generators()
	if hex.EncodeToString(h) != f.Generators.H ||
		hex.EncodeToString(asset) != f.Generators.Asset ||
		hex.EncodeToString(owner) != f.Generators.Owner {
		t.Fatal("generators differ")
	}

	notes := make([]shielded.Note, len(f.Notes))
	for i, n := range f.Notes {
		note := shielded.Note{Asset: n.Asset, Amount: n.Amount, Owner: mustPoint(t, n.Owner)}
		copy(note.Rcm[:], mustHex(t, n.Rcm))
		notes[i] = note
		cm, err := note.Commitment()
		if err != nil {
			t.Fatal(err)
		}
		if cm.String() != n.Commitment {
			t.Fatalf("commitment for %s/%d differs", n.Asset, n.Amount)
		}
	}

	for _, v := range f.Values {
		value, err := shielded.CommitValue(v.Amount, vectorStream(v.RNG))
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(value.Commitment) != v.Commitment ||
			hex.EncodeToString(value.Proof) != v.Proof ||
			hex.EncodeToString(value.Blinding) != v.Blinding {
			t.Fatalf("value %d differs", v.Amount)
		}
		if err := shielded.VerifyValue(shielded.Value{
			Commitment: mustHex(t, v.Commitment), Proof: mustHex(t, v.Proof), Blinding: mustHex(t, v.Blinding),
		}); err != nil {
			t.Fatalf("value %d: %v", v.Amount, err)
		}
	}

	for _, b := range f.Bindings {
		note := notes[b.Index]
		value, err := note.ValueCommitment(vectorStream(b.RNG))
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(value.Commitment) != b.CV ||
			hex.EncodeToString(value.Proof) != b.Proof ||
			hex.EncodeToString(value.Blinding) != b.Blinding {
			t.Fatalf("binding %d differs", b.Index)
		}
		cm, err := note.Commitment()
		if err != nil {
			t.Fatal(err)
		}
		cv, err := shielded.ParsePoint(value.Commitment)
		if err != nil {
			t.Fatal(err)
		}
		d, err := note.BlindingDifference(value)
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(d) != b.D {
			t.Fatalf("binding %d: d differs", b.Index)
		}
		if err := shielded.VerifyBinding(cm, cv, note.Asset, note.Owner, d); err != nil {
			t.Fatalf("binding %d: %v", b.Index, err)
		}
		if err := shielded.VerifyBinding(cm, cv, "usdc:mainnet", note.Owner, d); err == nil {
			t.Fatalf("binding %d: wrong asset accepted", b.Index)
		}
	}

	spend, err := shielded.NewSpendKey(mustHex(t, f.OwnerSeed))
	if err != nil {
		t.Fatal(err)
	}
	other, err := shielded.NewSpendKey(mustHex(t, f.OtherSeed))
	if err != nil {
		t.Fatal(err)
	}
	ownerPoint := spend.Owner()
	if ownerPoint.String() != f.Notes[0].Owner {
		t.Fatal("owner key differs")
	}
	for _, nf := range f.Nullifiers {
		cm := mustPoint(t, nf.Commitment)
		if spend.Nullifier(cm).String() != nf.Nullifier {
			t.Fatal("nullifier differs")
		}
	}
	for _, p := range f.SpendProofs {
		cm := mustPoint(t, p.Commitment)
		proof, err := spend.SignSpend(cm, vectorStream(p.RNG))
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(proof) != p.Proof {
			t.Fatalf("spend proof for %s differs", p.Commitment)
		}
		if err := shielded.VerifyNullifierProof(spend.Owner(), cm, spend.Nullifier(cm), proof); err != nil {
			t.Fatal(err)
		}
		if err := shielded.VerifyNullifierProof(spend.Owner(), cm, other.Nullifier(cm), proof); err == nil {
			t.Fatal("nullifier proof accepted for a foreign nullifier")
		}
		forged, err := other.SignSpend(cm, vectorStream(p.RNG))
		if err != nil {
			t.Fatal(err)
		}
		if err := shielded.VerifyNullifierProof(spend.Owner(), cm, spend.Nullifier(cm), forged); err == nil {
			t.Fatal("forged spend accepted")
		}
	}

	if hex.EncodeToString(spend.IncomingKey().LegacyPublic()) != f.Recipient {
		t.Fatal("recipient key differs")
	}
	auditor, err := shielded.NewAuditorKey(mustHex(t, f.AuditorSeed))
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(auditor.LegacyPublic()) != f.Auditor {
		t.Fatal("auditor key differs")
	}
	envelope := mustHex(t, f.Sealed.Envelope)
	note, err := spend.IncomingKey().Open(envelope)
	if err != nil {
		t.Fatal(err)
	}
	want := f.Notes[1]
	if note.Asset != want.Asset || note.Amount != want.Amount || hex.EncodeToString(note.Rcm[:]) != want.Rcm {
		t.Fatalf("opened note = %+v", note)
	}
	audit, err := auditor.Open(envelope)
	if err != nil || audit.Asset != want.Asset || audit.Amount != want.Amount {
		t.Fatalf("audit = %+v, %v", audit, err)
	}

	outputs := make([]shielded.Output, len(f.Outputs))
	for i, o := range f.Outputs {
		out := shielded.Output{
			CM: mustPoint(t, o.CM), CV: mustPoint(t, o.CV), Owner: mustPoint(t, o.Owner),
			D: mustHex(t, o.D), Proof: mustHex(t, o.Proof), Enc: mustHex(t, o.Enc),
		}
		outputs[i] = out
		built, err := shielded.BuildOutput(notes[i], spend.IncomingKey().LegacyPublic(), nil, vectorStream(o.RNG))
		if err != nil {
			t.Fatal(err)
		}
		if built.CM != out.CM || built.CV != out.CV || hex.EncodeToString(built.Proof) != o.Proof {
			t.Fatalf("output %d differs", i)
		}
	}

	shieldCVs := []shielded.Point{outputs[0].CV, outputs[1].CV}
	if err := shielded.VerifyBalance(nil, shieldCVs, f.Balance.Shield.PublicIn, 0, mustHex(t, f.Balance.Shield.NetR)); err != nil {
		t.Fatalf("shield balance: %v", err)
	}
	if err := shielded.VerifyBalance(nil, shieldCVs, f.Balance.Shield.PublicIn-1, 0, mustHex(t, f.Balance.Shield.NetR)); err == nil {
		t.Fatal("shield balance accepted a short input")
	}
	if err := shielded.VerifyBalance([]shielded.Point{outputs[1].CV}, nil, 0, f.Balance.Unshield.PublicOut, mustHex(t, f.Balance.Unshield.NetR)); err != nil {
		t.Fatalf("unshield balance: %v", err)
	}
	if err := shielded.VerifyBalance([]shielded.Point{outputs[1].CV}, nil, 0, f.Balance.Unshield.PublicOut+1, mustHex(t, f.Balance.Unshield.NetR)); err == nil {
		t.Fatal("unshield balance accepted a long output")
	}

	pool := shielded.NewPool(smt.New())
	for _, c := range shielded.GenesisCircuits() {
		if err := pool.InstallCircuit(c); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range f.Pool.Inserts {
		if err := pool.Insert(item.Asset, outputs[item.Index]); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]string{}
	for _, c := range f.Pool.Spends {
		cases[c.Case] = c.Error
	}
	nf0 := spend.Nullifier(outputs[0].CM)
	proof0, err := spend.SignSpend(outputs[0].CM, vectorStream("arne-shielded-spend-0"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Spend(f.Notes[0].Asset, outputs[0].CM, nf0, proof0); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Spend(f.Notes[0].Asset, outputs[0].CM, nf0, proof0); err == nil || cases["replay"] == "" {
		t.Fatal("replay accepted")
	}
	nf1 := spend.Nullifier(outputs[1].CM)
	if _, err := pool.Spend("usdc:mainnet", outputs[1].CM, nf1, proof0); err == nil || cases["cross_asset"] == "" {
		t.Fatal("cross-asset spend accepted")
	}
	forged, err := other.SignSpend(outputs[1].CM, vectorStream("arne-shielded-spend-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Spend(f.Notes[1].Asset, outputs[1].CM, nf1, forged); err == nil || cases["forged"] == "" {
		t.Fatal("forged spend accepted")
	}
}
