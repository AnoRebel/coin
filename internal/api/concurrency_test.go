package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/protocol"
)

// TestConcurrentAPIReads exercises every state-reading REST route and RPC read
// while transactions are checked, simulated, and produced into blocks. Run
// with -race.
func TestConcurrentAPIReads(t *testing.T) {
	n, signer := newTestNode(t, 0)
	e := New(n, Config{})
	native := protocol.NativeAsset(testNetwork)
	now := uint64(time.Now().Unix())
	addr := signer.Address

	rpc := func(method string, params map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
		})
		r := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	checkRPC := func(method string, params map[string]any) string {
		w := rpc(method, params)
		if w.Code != http.StatusOK {
			return method + " returned " + w.Result().Status
		}
		var resp struct {
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			return method + " invalid JSON: " + err.Error()
		}
		if len(resp.Error) > 0 && string(resp.Error) != "null" {
			return method + " returned error: " + string(resp.Error)
		}
		if len(resp.Result) == 0 || string(resp.Result) == "null" {
			return method + " returned no result"
		}
		return ""
	}
	thresholdBody, _ := json.Marshal(map[string]any{
		"commitments": []string{blsG1Generator},
		"direction":   "at_least", "bound": uint64(0), "context": "", "proof": "",
	})
	verifyThreshold := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/v1/shielded/threshold/verify", bytes.NewReader(thresholdBody))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w
	}
	type routeCase struct {
		path   string
		status int
	}
	zero32 := strings.Repeat("0", 32)
	routes := []routeCase{
		{"/v1/assets", http.StatusOK},
		{"/v1/assets/" + native, http.StatusOK},
		{"/v1/accounts/" + addr, http.StatusOK},
		{"/v1/accounts/" + addr + "/proof", http.StatusOK},
		{"/v1/accounts/" + addr + "/transactions", http.StatusOK},
		{"/v1/supply/" + native, http.StatusOK},
		{"/v1/shielded/reserves", http.StatusOK},
		{"/v1/shielded/circuits", http.StatusOK},
		{"/v1/shielded/circuits/2", http.StatusOK},
		{"/v1/shielded/policy", http.StatusOK},
		{"/v1/shielded/notes?owner=" + blsG1Generator, http.StatusOK},
		{"/v1/shielded/notes/" + blsG1Generator, http.StatusNotFound},
		{"/v1/governance/params", http.StatusOK},
		{"/v1/governance/proposals", http.StatusOK},
		{"/v1/governance/proposals/" + zero32, http.StatusNotFound},
		{"/v1/staking/accounts/" + addr, http.StatusOK},
		{"/v1/allowances/" + addr + "/" + addr + "/" + native, http.StatusOK},
		{"/v1/escrows/esc_" + zero32, http.StatusNotFound},
		{"/v1/intents/" + zero32, http.StatusNotFound},
		{"/v1/transfers/" + strings.Repeat("0", 64), http.StatusNotFound},
		{"/v1/subscriptions/" + zero32, http.StatusNotFound},
		{"/v1/proofs/balance/" + addr + "/" + native, http.StatusOK},
		{"/v1/blocks", http.StatusOK},
		{"/v1/status", http.StatusOK},
	}

	var wg sync.WaitGroup
	errs := make(chan string, 32)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				for _, route := range routes {
					w := get(route.path)
					if w.Code != route.status {
						errs <- route.path + " returned " + w.Result().Status
						return
					}
				}
				if w := verifyThreshold(); w.Code != http.StatusNotFound {
					errs <- "threshold verify returned " + w.Result().Status
					return
				}
				for _, method := range []string{"arne_blockNumber", "arne_listAssets"} {
					if msg := checkRPC(method, map[string]any{}); msg != "" {
						errs <- msg
						return
					}
				}
				if msg := checkRPC("arne_getBalance", map[string]any{"address": addr, "asset": native}); msg != "" {
					errs <- msg
					return
				}
				if msg := checkRPC("arne_getAccount", map[string]any{"address": addr}); msg != "" {
					errs <- msg
					return
				}
				if msg := checkRPC("arne_getProof", map[string]any{"key": "account/" + addr + "/nonce"}); msg != "" {
					errs <- msg
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := uint64(0); i < 40; i++ {
			tx := protocol.Tx{
				Version: protocol.CurrentTxVersion, Network: testNetwork, Chain: "arne-devnet-1",
				Type: protocol.TxTransfer, Signer: signer.Address, Nonce: i,
				CreatedAt: now, ExpiresAt: now + 3600,
				FeeAsset: native, MaxFee: 10_000,
				Payload: map[string]any{"asset": native, "to": signer.Address, "amount": uint64(1)},
			}
			if err := tx.Sign(signer); err != nil {
				errs <- err.Error()
				return
			}
			raw, err := protocol.Encode(tx.ToCBOR())
			if err != nil {
				errs <- err.Error()
				return
			}
			if _, err := n.Simulate(raw); err != nil {
				errs <- err.Error()
				return
			}
			if _, err := n.CheckRaw(raw, false); err != nil {
				errs <- err.Error()
				return
			}
			if _, err := n.SubmitTx(raw); err != nil {
				errs <- err.Error()
				return
			}
			if _, err := n.ProduceBlock(now + i + 1); err != nil {
				errs <- err.Error()
				return
			}
		}
	}()
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
}
