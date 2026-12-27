package consensus

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/storage"
)

const testNet = "arne:devnet"

func newApp(t *testing.T) (*App, *protocol.KeyPair) {
	t.Helper()
	funder, _, err := protocol.NewKeyPair(testNet)
	if err != nil {
		t.Fatal(err)
	}
	faucet, _, err := protocol.NewKeyPair(testNet)
	if err != nil {
		t.Fatal(err)
	}
	genesis := node.DevnetGenesis(testNet, 1_700_000_000, funder, faucet)
	n, err := node.New(node.Config{
		Network: genesis.Network, Chain: genesis.Chain, Params: genesis.Params,
		Devnet: true,
	}, genesis, storage.NewMemory())
	if err != nil {
		t.Fatal(err)
	}
	return NewApp(n, genesis.Network, genesis.Chain, 500), funder
}

func encodeTx(t *testing.T, kp *protocol.KeyPair, to string) []byte {
	t.Helper()
	now := uint64(time.Now().Unix())
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: testNet, Chain: "arne-devnet-1",
		Type: protocol.TxTransfer, Signer: kp.Address, Nonce: 0,
		CreatedAt: now, ExpiresAt: now + 3_600,
		FeeAsset: protocol.NativeAsset(testNet), MaxFee: 10_000,
		Payload: map[string]any{
			"asset": protocol.NativeAsset(testNet), "to": to, "amount": uint64(1_000_000),
		},
	}
	if err := tx.Sign(kp); err != nil {
		t.Fatal(err)
	}
	raw, err := protocol.Encode(tx.ToCBOR())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestABCIBlockLifecycle drives the app through the ABCI calls CometBFT makes
// for one block and checks that state advances exactly once.
func TestABCIBlockLifecycle(t *testing.T) {
	ctx := context.Background()
	app, funder := newApp(t)
	to, _, err := protocol.NewKeyPair(testNet)
	if err != nil {
		t.Fatal(err)
	}
	raw := encodeTx(t, funder, to.Address)

	info, err := app.Info(ctx, &abci.InfoRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if info.LastBlockHeight != 0 {
		t.Fatalf("height = %d", info.LastBlockHeight)
	}

	if res, _ := app.CheckTx(ctx, &abci.CheckTxRequest{Tx: raw}); res.Code != 0 {
		t.Fatalf("check failed: %s", res.Log)
	}
	if res, _ := app.CheckTx(ctx, &abci.CheckTxRequest{Tx: []byte{0xff}}); res.Code == 0 {
		t.Fatal("garbage transaction accepted")
	}

	prop, err := app.PrepareProposal(ctx, &abci.PrepareProposalRequest{
		MaxTxBytes: 1 << 20, Txs: [][]byte{raw},
	})
	if err != nil || len(prop.Txs) != 1 {
		t.Fatalf("proposal = %d txs, err %v", len(prop.Txs), err)
	}
	if res, _ := app.ProcessProposal(ctx, &abci.ProcessProposalRequest{Txs: prop.Txs}); res.Status != abci.PROCESS_PROPOSAL_STATUS_ACCEPT {
		t.Fatalf("proposal rejected: %v", res.Status)
	}
	if res, _ := app.ProcessProposal(ctx, &abci.ProcessProposalRequest{Txs: [][]byte{{0xff}}}); res.Status != abci.PROCESS_PROPOSAL_STATUS_REJECT {
		t.Fatal("malformed proposal accepted")
	}

	final, err := app.FinalizeBlock(ctx, &abci.FinalizeBlockRequest{
		Txs: prop.Txs, Height: 1, Time: time.Now(),
		ProposerAddress: []byte{1, 2, 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(final.TxResults) != 1 || final.TxResults[0].Code != 0 {
		t.Fatalf("results = %+v", final.TxResults)
	}
	if len(final.AppHash) != 32 {
		t.Fatalf("app hash = %x", final.AppHash)
	}

	if _, err := app.Commit(ctx, &abci.CommitRequest{}); err != nil {
		t.Fatal(err)
	}
	info, err = app.Info(ctx, &abci.InfoRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if info.LastBlockHeight != 1 {
		t.Fatalf("height = %d", info.LastBlockHeight)
	}
	if hex.EncodeToString(info.LastBlockAppHash) != hex.EncodeToString(final.AppHash) {
		t.Fatalf("committed hash %x != finalized %x", info.LastBlockAppHash, final.AppHash)
	}
	var bal uint64
	if err := app.node.View(func(st *ledger.State) error {
		bal = st.Balance(to.Address, protocol.NativeAsset(testNet))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if bal != 1_000_000 {
		t.Fatalf("recipient balance = %d", bal)
	}
	data, _ := json.Marshal(map[string]string{"address": to.Address, "asset": protocol.NativeAsset(testNet)})
	q, err := app.Query(ctx, &abci.QueryRequest{Path: "/balance", Data: data})
	if err != nil || q.Code != 0 || !strings.Contains(string(q.Value), "1000000") {
		t.Fatalf("query = %+v, err %v", q, err)
	}
	if q, _ := app.Query(ctx, &abci.QueryRequest{Path: "/nope"}); q.Code == 0 {
		t.Fatal("unknown query path accepted")
	}

	// A second block at the same height must be refused, not silently applied.
	if _, err := app.FinalizeBlock(ctx, &abci.FinalizeBlockRequest{Height: 1, Time: time.Now()}); err == nil {
		t.Fatal("duplicate height accepted")
	}
}

func TestInitChainRejectsWrongChain(t *testing.T) {
	app, _ := newApp(t)
	_, err := app.InitChain(context.Background(), &abci.InitChainRequest{ChainId: "other-1"})
	if err == nil {
		t.Fatal("mismatched chain id accepted")
	}
	if _, err := app.InitChain(context.Background(), &abci.InitChainRequest{ChainId: "arne-devnet-1"}); err != nil {
		t.Fatal(err)
	}
}

// TestABCISpans checks that every ABCI call the node handles emits a span and
// that rejections and paths are visible on it.
func TestABCISpans(t *testing.T) {
	app, _ := newApp(t)
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	app.Tracer = provider.Tracer("test")
	ctx := context.Background()

	if _, err := app.Info(ctx, &abci.InfoRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.CheckTx(ctx, &abci.CheckTxRequest{Tx: []byte("not a transaction")}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Query(ctx, &abci.QueryRequest{Path: "/status"}); err != nil {
		t.Fatal(err)
	}

	spans := recorder.Ended()
	want := []string{"abci.info", "abci.check_tx", "abci.query"}
	if len(spans) != len(want) {
		t.Fatalf("recorded %d spans, want %d", len(spans), len(want))
	}
	for i, span := range spans {
		if span.Name() != want[i] {
			t.Fatalf("span %d = %q, want %q", i, span.Name(), want[i])
		}
	}
	attrs := map[string]string{}
	for _, attr := range spans[2].Attributes() {
		attrs[string(attr.Key)] = attr.Value.Emit()
	}
	if attrs["abci.query.path"] != "/status" {
		t.Fatalf("query path attribute = %q", attrs["abci.query.path"])
	}
	rejected := false
	for _, attr := range spans[1].Attributes() {
		if string(attr.Key) == "abci.rejected" && attr.Value.AsBool() {
			rejected = true
		}
	}
	if !rejected {
		t.Fatal("rejected transaction span does not carry abci.rejected=true")
	}
}

// TestProposalProofLimit refuses a block that asks for more proof checking than
// a node can finish in time.
func TestProposalProofLimit(t *testing.T) {
	app, funder := newApp(t)
	encode := func(outputs int, nonce uint64) []byte {
		tx := protocol.Tx{
			Version: 1, Nonce: nonce, Network: testNet, Chain: app.node.Status().Chain, Type: protocol.TxShield,
			Signer: funder.Address, CreatedAt: 1, FeeAsset: protocol.NativeAsset(testNet),
			Payload: map[string]any{"outputs": make([]any, outputs)},
		}
		for i := range outputs {
			tx.Payload["outputs"].([]any)[i] = map[string]any{}
		}
		if err := tx.Sign(funder); err != nil {
			t.Fatal(err)
		}
		raw, err := protocol.Encode(tx.ToCBOR())
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	block := func(half int) abci.ProcessProposalStatus {
		res, _ := app.ProcessProposal(context.Background(), &abci.ProcessProposalRequest{Txs: [][]byte{encode(half, 0), encode(half, 1)}})
		return res.Status
	}
	if got := block(protocol.MaxBlockShieldedOutputs / 2); got != abci.PROCESS_PROPOSAL_STATUS_ACCEPT {
		t.Fatalf("block at the limit: %v", got)
	}
	if got := block(protocol.MaxBlockShieldedOutputs/2 + 1); got != abci.PROCESS_PROPOSAL_STATUS_REJECT {
		t.Fatalf("block above the limit: %v", got)
	}
	var load protocol.ShieldedLoad
	spend := func(n int) map[string]any { return map[string]any{"inputs": make([]any, n)} }
	if !load.Add(protocol.TxUnshield, spend(protocol.MaxBlockShieldedInputs)) || load.Add(protocol.TxUnshield, spend(1)) {
		t.Fatal("spend limit")
	}
}

// TestProposalMayNotRepeatATransaction covers a proposer that includes a
// transaction twice, in one block or again after it ran.
func TestProposalMayNotRepeatATransaction(t *testing.T) {
	app, funder := newApp(t)
	ctx := context.Background()
	raw := encodeTx(t, funder, funder.Address)
	status := func(txs ...[]byte) abci.ProcessProposalStatus {
		res, _ := app.ProcessProposal(ctx, &abci.ProcessProposalRequest{Txs: txs})
		return res.Status
	}
	if status(raw) != abci.PROCESS_PROPOSAL_STATUS_ACCEPT {
		t.Fatal("an ordinary block was rejected")
	}
	if status(raw, raw) != abci.PROCESS_PROPOSAL_STATUS_REJECT {
		t.Fatal("accepted a transaction twice in one block")
	}
	if _, err := app.FinalizeBlock(ctx, &abci.FinalizeBlockRequest{Height: 1, Time: time.Now(), Txs: [][]byte{raw}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Commit(ctx, &abci.CommitRequest{}); err != nil {
		t.Fatal(err)
	}
	if status(raw) != abci.PROCESS_PROPOSAL_STATUS_REJECT {
		t.Fatal("accepted an executed transaction again")
	}
}
