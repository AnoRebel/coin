package tests

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"testing"

	"github.com/anorebel/coin/internal/shielded"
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

// TestShieldedVector replays the shared shielded vectors through the Go
// implementation. The Python suite replays the same file, so a mismatch in any
// encoding or group operation shows up on one side.
func TestShieldedVector(t *testing.T) {
	var f struct {
		OwnerSeed   string `json:"owner_seed"`
		AuditorSeed string `json:"auditor_seed"`
		Generators  struct {
			H     string `json:"h"`
			Asset string `json:"asset"`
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
		} `json:"values"`
		Nullifiers []struct {
			Commitment string `json:"commitment"`
			Nullifier  string `json:"nullifier"`
		} `json:"nullifiers"`
		Recipient string `json:"recipient"`
		Auditor   string `json:"auditor"`
		Sealed    struct {
			Envelope string `json:"envelope"`
		} `json:"sealed"`
		Pool struct {
			Insert []struct {
				Asset  string `json:"asset"`
				Amount uint64 `json:"amount"`
				Rcm    string `json:"rcm"`
			} `json:"insert"`
			Root   string `json:"root"`
			Spends []struct {
				Case  string `json:"case"`
				Error string `json:"error"`
			} `json:"spends"`
		} `json:"pool"`
	}
	load(t, "shielded.json", &f)

	h, asset := shielded.Generators()
	if hex.EncodeToString(h) != f.Generators.H || hex.EncodeToString(asset) != f.Generators.Asset {
		t.Fatal("generators differ")
	}
	owner := mustHex(t, f.Notes[0].Owner)
	for _, n := range f.Notes {
		note := shielded.Note{Asset: n.Asset, Amount: n.Amount, Owner: owner}
		copy(note.Rcm[:], mustHex(t, n.Rcm))
		cm, err := note.Commitment()
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(cm[:]) != n.Commitment {
			t.Fatalf("commitment for %s/%d differs", n.Asset, n.Amount)
		}
	}
	for _, v := range f.Values {
		value, err := shielded.CommitValue(v.Amount, vectorStream(v.RNG))
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(value.Commitment) != v.Commitment || hex.EncodeToString(value.Proof) != v.Proof {
			t.Fatalf("value %d differs", v.Amount)
		}
		if err := shielded.VerifyValue(shielded.Value{Commitment: mustHex(t, v.Commitment), Proof: mustHex(t, v.Proof)}); err != nil {
			t.Fatalf("value %d: %v", v.Amount, err)
		}
	}
	spend, err := shielded.NewSpendKey(mustHex(t, f.OwnerSeed))
	if err != nil {
		t.Fatal(err)
	}
	for _, nf := range f.Nullifiers {
		var cm [32]byte
		copy(cm[:], mustHex(t, nf.Commitment))
		got := spend.Nullifier(cm)
		if hex.EncodeToString(got[:]) != nf.Nullifier {
			t.Fatal("nullifier differs")
		}
	}
	if hex.EncodeToString(spend.IncomingKey().Public()) != f.Recipient {
		t.Fatal("recipient key differs")
	}
	auditor, err := shielded.NewAuditorKey(mustHex(t, f.AuditorSeed))
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(auditor.Public()) != f.Auditor {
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

	pool := shielded.NewPool()
	var commitments [][32]byte
	for _, item := range f.Pool.Insert {
		n := shielded.Note{Asset: item.Asset, Amount: item.Amount, Owner: spend.Owner()}
		copy(n.Rcm[:], mustHex(t, item.Rcm))
		cm, err := pool.Insert(n)
		if err != nil {
			t.Fatal(err)
		}
		commitments = append(commitments, cm)
	}
	root := pool.Root()
	if hex.EncodeToString(root[:]) != f.Pool.Root {
		t.Fatalf("pool root = %x", root)
	}
	nf := spend.Nullifier(commitments[0])
	if err := pool.Spend(commitments[0], nf, spend.SignSpend(nf, commitments[0])); err != nil {
		t.Fatal(err)
	}
	if err := pool.Spend(commitments[0], nf, spend.SignSpend(nf, commitments[0])); err == nil {
		t.Fatal("replay accepted")
	}
	other, err := shielded.NewSpendKey(bytes.Repeat([]byte{11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	nf2 := spend.Nullifier(commitments[1])
	if err := pool.Spend(commitments[1], nf2, other.SignSpend(nf2, commitments[1])); err == nil {
		t.Fatal("forged spend accepted")
	}
}
