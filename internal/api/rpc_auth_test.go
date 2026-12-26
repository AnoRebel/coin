package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/workspace"
)

type rpcTestError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

type rpcTestResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *rpcTestError   `json:"error"`
}

func signedTransfer(t *testing.T, signer *protocol.KeyPair, nonce uint64) (protocol.Tx, string) {
	t.Helper()
	now := uint64(time.Now().Unix())
	native := protocol.NativeAsset(testNetwork)
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: testNetwork, Chain: "arne-devnet-1",
		Type: protocol.TxTransfer, Signer: signer.Address, Nonce: nonce,
		CreatedAt: now, ExpiresAt: now + 3600, FeeAsset: native, MaxFee: 10_000,
		Payload: map[string]any{"asset": native, "to": signer.Address, "amount": uint64(1)},
	}
	if err := tx.Sign(signer); err != nil {
		t.Fatal(err)
	}
	raw, err := protocol.Encode(tx.ToCBOR())
	if err != nil {
		t.Fatal(err)
	}
	return tx, base64.StdEncoding.EncodeToString(raw)
}

func rpcBody(t *testing.T, method string, params any) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func postRPC(t *testing.T, handler http.Handler, body []byte, token string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func rpcErrorOf(t *testing.T, body []byte) *rpcTestError {
	t.Helper()
	var response rpcTestResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if response.Error == nil {
		t.Fatalf("expected JSON-RPC error, got %s", body)
	}
	return response.Error
}

func TestRPCSubmitAuthorization(t *testing.T) {
	t.Run("anonymous", func(t *testing.T) {
		n, signer := newTestNode(t, 0)
		e := New(n, Config{APIKeys: map[string][]string{"read-key": {"read"}, "write-key": {"write"}}})
		_, raw := signedTransfer(t, signer, 0)
		before := n.Status().Mempool
		w := postRPC(t, e, rpcBody(t, "arne_sendRawTransaction", map[string]any{"tx": raw}), "")
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d %s", w.Code, w.Body)
		}
		rerr := rpcErrorOf(t, w.Body.Bytes())
		if rerr.Code != -32001 || rerr.Data != "UNAUTHORIZED" {
			t.Fatalf("error = %+v", rerr)
		}
		if n.Status().Mempool != before {
			t.Fatalf("mempool changed")
		}
	})

	t.Run("read-only key", func(t *testing.T) {
		n, signer := newTestNode(t, 0)
		e := New(n, Config{APIKeys: map[string][]string{"read-key": {"read"}, "write-key": {"write"}}})
		_, raw := signedTransfer(t, signer, 0)
		w := postRPC(t, e, rpcBody(t, "arne_sendRawTransaction", map[string]any{"tx": raw}), "read-key")
		rerr := rpcErrorOf(t, w.Body.Bytes())
		if rerr.Code != -32001 || rerr.Data != "FORBIDDEN" {
			t.Fatalf("error = %+v", rerr)
		}
		if n.Status().Mempool != 0 {
			t.Fatalf("mempool = %d", n.Status().Mempool)
		}
	})

	t.Run("write key", func(t *testing.T) {
		n, signer := newTestNode(t, 0)
		e := New(n, Config{APIKeys: map[string][]string{"read-key": {"read"}, "write-key": {"write"}}})
		tx, raw := signedTransfer(t, signer, 0)
		hash, err := tx.Hash()
		if err != nil {
			t.Fatal(err)
		}
		w := postRPC(t, e, rpcBody(t, "arne_sendRawTransaction", map[string]any{"tx": raw}), "write-key")
		var response rpcTestResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Error != nil || string(response.Result) != `"`+hash+`"` {
			t.Fatalf("response = %s", w.Body)
		}
		if n.Status().Mempool != 1 {
			t.Fatalf("mempool = %d", n.Status().Mempool)
		}
	})

	t.Run("workspace role without payment write", func(t *testing.T) {
		n, signer := newTestNode(t, 0)
		ws := newWorkspace(t)
		e := New(n, Config{Workspace: ws})
		_, raw := signedTransfer(t, signer, 0)
		w := postRPC(t, e, rpcBody(t, "arne_sendRawTransaction", map[string]any{"tx": raw}), "key-dave")
		rerr := rpcErrorOf(t, w.Body.Bytes())
		if rerr.Code != -32001 || rerr.Data != "FORBIDDEN" {
			t.Fatalf("error = %+v", rerr)
		}
		if n.Status().Mempool != 0 {
			t.Fatalf("mempool = %d", n.Status().Mempool)
		}
		denied := false
		for _, entry := range ws.Entries(0, 100) {
			if entry.Actor == "dave" && entry.Action == workspace.ActionPaymentWrite &&
				entry.Target == "/rpc" && entry.Result == "denied" {
				denied = true
			}
		}
		if !denied {
			t.Fatalf("denial not audited: %+v", ws.Entries(0, 100))
		}
	})

	t.Run("permitted workspace member audited", func(t *testing.T) {
		n, signer := newTestNode(t, 0)
		ws := newWorkspace(t)
		e := New(n, Config{Workspace: ws})
		tx, raw := signedTransfer(t, signer, 0)
		hash, _ := tx.Hash()
		w := postRPC(t, e, rpcBody(t, "arne_sendRawTransaction", map[string]any{"tx": raw}), "key-bob")
		var response rpcTestResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Error != nil || string(response.Result) != `"`+hash+`"` {
			t.Fatalf("response = %s", w.Body)
		}
		accepted := false
		for _, entry := range ws.Entries(0, 100) {
			if entry.Actor == "bob" && entry.Action == workspace.ActionPaymentWrite &&
				entry.Target == hash && entry.Result == "accepted" {
				accepted = true
			}
		}
		if !accepted {
			t.Fatalf("acceptance not audited: %+v", ws.Entries(0, 100))
		}
	})

	t.Run("mixed anonymous batch", func(t *testing.T) {
		n, signer := newTestNode(t, 0)
		e := New(n, Config{APIKeys: map[string][]string{"write-key": {"write"}}})
		_, raw := signedTransfer(t, signer, 0)
		batch, err := json.Marshal([]any{
			map[string]any{"jsonrpc": "2.0", "id": 1, "method": "arne_blockNumber", "params": map[string]any{}},
			map[string]any{"jsonrpc": "2.0", "id": 2, "method": "arne_sendRawTransaction", "params": map[string]any{"tx": raw}},
		})
		if err != nil {
			t.Fatal(err)
		}
		w := postRPC(t, e, batch, "")
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d %s", w.Code, w.Body)
		}
		var responses []rpcTestResponse
		if err := json.Unmarshal(w.Body.Bytes(), &responses); err != nil {
			t.Fatal(err)
		}
		if len(responses) != 2 || responses[0].Error != nil || string(responses[0].Result) != "0" {
			t.Fatalf("responses = %s", w.Body)
		}
		if responses[1].Error == nil || responses[1].Error.Code != -32001 ||
			responses[1].Error.Data != "UNAUTHORIZED" {
			t.Fatalf("write response = %s", w.Body)
		}
		if n.Status().Mempool != 0 {
			t.Fatalf("mempool = %d", n.Status().Mempool)
		}
	})

	t.Run("anonymous notification", func(t *testing.T) {
		n, signer := newTestNode(t, 0)
		e := New(n, Config{APIKeys: map[string][]string{"write-key": {"write"}}})
		_, raw := signedTransfer(t, signer, 0)
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "method": "arne_sendRawTransaction",
			"params": map[string]any{"tx": raw},
		})
		if err != nil {
			t.Fatal(err)
		}
		w := postRPC(t, e, body, "")
		if w.Code != http.StatusNoContent {
			t.Fatalf("status = %d %s", w.Code, w.Body)
		}
		if n.Status().Mempool != 0 {
			t.Fatalf("mempool = %d", n.Status().Mempool)
		}
	})

	t.Run("open devnet", func(t *testing.T) {
		n, signer := newTestNode(t, 0)
		e := New(n, Config{Devnet: true})
		_, raw := signedTransfer(t, signer, 0)
		w := postRPC(t, e, rpcBody(t, "arne_sendRawTransaction", map[string]any{"tx": raw}), "")
		var response rpcTestResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Error != nil {
			t.Fatalf("response = %s", w.Body)
		}
		if n.Status().Mempool != 1 {
			t.Fatalf("mempool = %d", n.Status().Mempool)
		}
	})
}

func TestRPCBatchRateLimit(t *testing.T) {
	n, signer := newTestNode(t, 0)
	s, e := newServer(n, Config{Devnet: true})
	frozen := time.Now()
	s.lim = newLimiter(1, 3)
	s.lim.now = func() time.Time { return frozen }
	now := uint64(frozen.Unix())
	native := protocol.NativeAsset(testNetwork)
	batch := make([]any, 0, 5)
	for nonce := uint64(0); nonce < 5; nonce++ {
		tx := protocol.Tx{
			Version: protocol.CurrentTxVersion, Network: testNetwork, Chain: "arne-devnet-1",
			Type: protocol.TxTransfer, Signer: signer.Address, Nonce: nonce,
			CreatedAt: now, ExpiresAt: now + 3600, FeeAsset: native, MaxFee: 10_000,
			Payload: map[string]any{"asset": native, "to": signer.Address, "amount": uint64(1)},
		}
		if err := tx.Sign(signer); err != nil {
			t.Fatal(err)
		}
		raw, err := protocol.Encode(tx.ToCBOR())
		if err != nil {
			t.Fatal(err)
		}
		batch = append(batch, map[string]any{
			"jsonrpc": "2.0", "id": nonce + 1, "method": "arne_sendRawTransaction",
			"params": map[string]any{"tx": base64.StdEncoding.EncodeToString(raw)},
		})
	}
	body, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	w := postRPC(t, e, body, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	var responses []rpcTestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &responses); err != nil {
		t.Fatal(err)
	}
	if len(responses) != 5 {
		t.Fatalf("responses = %d", len(responses))
	}
	for i := 0; i < 3; i++ {
		if responses[i].Error != nil {
			t.Fatalf("submission %d refused: %+v", i, responses[i].Error)
		}
	}
	for i := 3; i < 5; i++ {
		if responses[i].Error == nil || responses[i].Error.Code != -32001 ||
			responses[i].Error.Data != "RATE_LIMITED" {
			t.Fatalf("submission %d = %+v", i, responses[i].Error)
		}
	}
	if n.Status().Mempool != 3 {
		t.Fatalf("mempool = %d, want 3", n.Status().Mempool)
	}
}
