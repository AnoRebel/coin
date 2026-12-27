package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestConsensusNodeRefusesToProduceBlocks(t *testing.T) {
	n, _ := newTestNode(t, 0)
	n.UseConsensus()
	e := New(n, Config{Devnet: true})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/blocks/produce", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "CONSENSUS") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if st := n.Status(); st.Halted != "" || st.Height != 0 {
		t.Fatalf("status %+v", st)
	}
}

func TestSimulateNeedsAWriteKey(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{APIKeys: map[string][]string{"reader-key-0001": {"read"}}})
	for token, want := range map[string]int{"": http.StatusUnauthorized, "reader-key-0001": http.StatusForbidden} {
		r := httptest.NewRequest(http.MethodPost, "/v1/transactions/simulate", strings.NewReader("\xa0"))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("key %q: %d %s", token, w.Code, w.Body)
		}
	}
}

func TestRPCBatchesAreBoundedAndCharged(t *testing.T) {
	n, _ := newTestNode(t, 0)
	s, e := newServer(n, Config{Devnet: true})
	frozen := time.Now()
	s.lim = newLimiter(1, 5)
	s.lim.now = func() time.Time { return frozen }
	call := `{"jsonrpc":"2.0","id":1,"method":"arne_blockNumber"}`
	batch := func(size int) string {
		return "[" + strings.TrimSuffix(strings.Repeat(call+",", size), ",") + "]"
	}
	if w := postRPC(t, e, []byte(batch(maxRPCBatch+1)), ""); !strings.Contains(w.Body.String(), "batch above") {
		t.Fatalf("large batch: %s", w.Body)
	}
	var out []rpcTestResponse
	if err := json.Unmarshal(postRPC(t, e, []byte(batch(10)), "").Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, r := range out {
		if r.Error != nil {
			refused++
		}
	}
	// Five tokens: one for the refused batch, one for this request, three calls.
	if len(out) != 10 || refused != 6 {
		t.Fatalf("%d answers, %d refused", len(out), refused)
	}
}

func TestOneCallerCannotUseUpSharedCapacity(t *testing.T) {
	var streams streamSlots
	var release func()
	for range maxStreamsPerCaller {
		var err error
		if release, err = streams.open("a"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := streams.open("a"); err == nil {
		t.Fatal("no limit on one caller's streams")
	}
	if _, err := streams.open("b"); err != nil {
		t.Fatalf("another caller was refused: %v", err)
	}
	release()
	if _, err := streams.open("a"); err != nil {
		t.Fatalf("closed stream kept its slot: %v", err)
	}

	var writes writeCache
	now := time.Now()
	for i := range idempotencyQuota + 1 {
		_, _, err := writes.reserve([32]byte{1, byte(i), byte(i >> 8)}, [32]byte{}, "a", now)
		if (err != nil) != (i == idempotencyQuota) {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	if _, _, err := writes.reserve([32]byte{2}, [32]byte{}, "b", now); err != nil {
		t.Fatalf("another caller was refused: %v", err)
	}
}
