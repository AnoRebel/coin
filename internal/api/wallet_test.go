package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
)

func TestWalletPageServesLocalSigningShell(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})
	code, body := get(t, e, "/wallet")
	if code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	page := string(body)
	for _, want := range []string{
		`<script type="module" nonce="`, `from "/wallet/wallet.js"`, `from "/explorer/live.js"`,
		`/v1/events?stream=transactions`, `id="send-form"`,
		`id="history"`, `id="staking-card"`, `id="words"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	// The page must not reach another origin or post a form: the only write it
	// makes is a signed transaction to the node that served it.
	if strings.Contains(page, "http://") || strings.Contains(page, "https://") {
		t.Error("wallet page references an absolute URL")
	}
	if regexp.MustCompile(`<form[^>]*action=`).MatchString(page) {
		t.Error("wallet page posts a form")
	}

	registered := registeredPrefixes(e)
	for _, match := range regexp.MustCompile(`"/v1/[a-z/]+`).FindAllString(page+string(walletJS), -1) {
		path := strings.TrimSuffix(strings.Trim(match, `"`), "/")
		if !registered[path] {
			t.Errorf("wallet calls %s, which is not a registered route", path)
		}
	}
}

func TestWalletScriptAndWordlist(t *testing.T) {
	n, _ := newTestNode(t, 0)
	e := New(n, Config{})

	recorder := httptest.NewRecorder()
	e.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/wallet/wallet.js", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("script status = %d", recorder.Code)
	}
	if ct := recorder.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("script content type = %q", ct)
	}
	script := recorder.Body.String()
	for _, want := range []string{"export function encode", "ed25519 seed", "arne-sig-v1", "encodeAddress"} {
		if !strings.Contains(script, want) {
			t.Errorf("script is missing %q", want)
		}
	}
	if strings.Contains(script, "http://") || strings.Contains(script, "https://") {
		t.Error("script references an absolute URL")
	}

	code, body := get(t, e, "/wallet/wordlist.txt")
	if code != http.StatusOK {
		t.Fatalf("wordlist status = %d", code)
	}
	words := strings.Fields(string(body))
	if len(words) != 2048 || words[0] != "abandon" || words[2047] != "zoo" {
		t.Fatalf("wordlist has %d words, first %q, last %q", len(words), words[0], words[len(words)-1])
	}
}

func TestStakingRead(t *testing.T) {
	n, funder := newTestNode(t, 0)
	e := New(n, Config{})

	code, body := get(t, e, "/v1/staking/accounts/"+funder.Address)
	if code != http.StatusOK {
		t.Fatalf("empty stake: %d %s", code, body)
	}
	var view stakeView
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatal(err)
	}
	if view.Stake != 0 || view.Address != funder.Address || len(view.Unbonding) != 0 {
		t.Fatalf("empty stake = %+v", view)
	}

	bondTx(t, n, funder, protocol.TxBond, 5_000_000_000)
	code, body = get(t, e, "/v1/staking/accounts/"+funder.Address)
	if code != http.StatusOK {
		t.Fatalf("bonded stake: %d %s", code, body)
	}
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatal(err)
	}
	if view.Stake != 5_000_000_000 {
		t.Fatalf("stake = %d", view.Stake)
	}
}

// bondTx submits one staking transaction and commits a block.
func bondTx(t *testing.T, n *node.Node, kp *protocol.KeyPair, typ string, amount uint64) {
	t.Helper()
	now := uint64(time.Now().Unix())
	var info ledger.AccountInfo
	_ = n.View(func(st *ledger.State) error {
		info, _ = st.Account(kp.Address)
		return nil
	})
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: testNetwork, Chain: "arne-devnet-1",
		Type: typ, Signer: kp.Address, Nonce: info.Nonce,
		CreatedAt: now, ExpiresAt: now + 3600,
		FeeAsset: protocol.NativeAsset(testNetwork), MaxFee: 10_000,
		Payload: map[string]any{"amount": amount},
	}
	if err := tx.Sign(kp); err != nil {
		t.Fatal(err)
	}
	raw, err := protocol.Encode(tx.ToCBOR())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.SubmitTx(raw); err != nil {
		t.Fatalf("%s rejected: %v", typ, err)
	}
	if _, err := n.ProduceBlock(now); err != nil {
		t.Fatal(err)
	}
}
