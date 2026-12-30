// Package consensus adapts the ARNE node to CometBFT's ABCI 2.0 application
// interface. CometBFT owns the validator set, networking, and finality; this
// package owns transaction validation, ordering, and state.
package consensus

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/ed25519"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/telemetry"
)

// App is the ABCI application. It is safe for concurrent use; the node holds
// the lock and CometBFT serializes consensus calls.
type App struct {
	*abci.BaseApplication
	node    *node.Node
	network string
	chain   string
	maxTxs  int
	// Tracer records one span per ABCI call. Never nil after NewApp.
	Tracer oteltrace.Tracer
}

// NewApp wraps a node. maxTxs bounds a proposal; zero uses the node default.
func NewApp(n *node.Node, network, chain string, maxTxs int) *App {
	if maxTxs <= 0 {
		maxTxs = 500
	}
	n.UseConsensus()
	return &App{
		BaseApplication: abci.NewBaseApplication(), node: n,
		network: network, chain: chain, maxTxs: maxTxs,
		Tracer: telemetry.Default().Tracer("arne/consensus"),
	}
}

func (a *App) start(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, oteltrace.Span) {
	return a.Tracer.Start(ctx, name,
		oteltrace.WithSpanKind(oteltrace.SpanKindInternal),
		oteltrace.WithAttributes(attrs...))
}

// Info reports the last committed height and app hash.
func (a *App) Info(ctx context.Context, _ *abci.InfoRequest) (*abci.InfoResponse, error) {
	_, span := a.start(ctx, "abci.info")
	defer span.End()
	st := a.node.Status()
	span.SetAttributes(attribute.Int64("abci.height", int64(st.Height)))
	return &abci.InfoResponse{
		Data:             "arne/1",
		Version:          "0.4.3",
		AppVersion:       1,
		LastBlockHeight:  int64(st.Height),
		LastBlockAppHash: a.node.Root(),
	}, nil
}

// InitChain is called once for a fresh chain. The node already built genesis
// state from the same file, so there is nothing to do.
func (a *App) InitChain(ctx context.Context, req *abci.InitChainRequest) (*abci.InitChainResponse, error) {
	_, span := a.start(ctx, "abci.init_chain")
	defer span.End()
	if a.chain != "" && req.ChainId != "" && req.ChainId != a.chain {
		err := fmt.Errorf("genesis chain %q does not match node chain %q", req.ChainId, a.chain)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	keys := make([]ledger.ConsensusKey, 0, len(req.Validators))
	for _, v := range req.Validators {
		if v.PubKeyType == ed25519.KeyType {
			keys = append(keys, ledger.ConsensusKey{PubKey: v.PubKeyBytes, Power: v.Power})
		}
	}
	if err := a.node.InitValidators(keys); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	return &abci.InitChainResponse{AppHash: a.node.Root()}, nil
}

// validatorUpdates turns the block's key rotations into CometBFT updates.
func validatorUpdates(receipts []ledger.Receipt) []abci.ValidatorUpdate {
	var out []abci.ValidatorUpdate
	for _, u := range ledger.ValidatorUpdates(receipts) {
		out = append(out, abci.ValidatorUpdate{Power: u.Power, PubKeyType: ed25519.KeyType, PubKeyBytes: u.PubKey})
	}
	return out
}

// Query serves read-only app queries. Consensus does not use it; it lets an
// operator inspect state through CometBFT's /abci_query.
func (a *App) Query(ctx context.Context, req *abci.QueryRequest) (*abci.QueryResponse, error) {
	_, span := a.start(ctx, "abci.query", attribute.String("abci.query.path", req.Path))
	defer span.End()
	switch req.Path {
	case "/status":
		st := a.node.Status()
		b, err := json.Marshal(st)
		if err != nil {
			return &abci.QueryResponse{Code: 1, Log: err.Error()}, nil
		}
		return &abci.QueryResponse{Code: 0, Value: b, Height: int64(st.Height)}, nil
	case "/balance":
		var q struct{ Address, Asset string }
		if err := json.Unmarshal(req.Data, &q); err != nil {
			return &abci.QueryResponse{Code: 1, Log: "balance query wants JSON {address,asset}"}, nil
		}
		b, err := json.Marshal(map[string]uint64{"balance": a.node.Balance(q.Address, q.Asset)})
		if err != nil {
			return &abci.QueryResponse{Code: 1, Log: err.Error()}, nil
		}
		return &abci.QueryResponse{Code: 0, Value: b, Height: int64(a.node.Status().Height)}, nil
	default:
		return &abci.QueryResponse{Code: 1, Log: "unknown query path: " + req.Path}, nil
	}
}

// CheckTx admits a transaction to the mempool.
func (a *App) CheckTx(ctx context.Context, req *abci.CheckTxRequest) (*abci.CheckTxResponse, error) {
	_, span := a.start(ctx, "abci.check_tx")
	defer span.End()
	if _, err := a.node.CheckRaw(req.Tx, req.Type == abci.CHECK_TX_TYPE_RECHECK); err != nil {
		span.SetAttributes(attribute.Bool("abci.rejected", true))
		return &abci.CheckTxResponse{Code: 1, Codespace: "arne", Log: err.Error()}, nil
	}
	return &abci.CheckTxResponse{Codespace: "arne"}, nil
}

// PrepareProposal orders and filters the mempool transactions.
func (a *App) PrepareProposal(ctx context.Context, req *abci.PrepareProposalRequest) (*abci.PrepareProposalResponse, error) {
	_, span := a.start(ctx, "abci.prepare_proposal",
		attribute.Int("abci.tx_count", len(req.Txs)))
	defer span.End()
	txs := a.node.PrepareTxs(req.Txs, a.maxTxs, int(req.MaxTxBytes))
	return &abci.PrepareProposalResponse{Txs: txs}, nil
}

// ProcessProposal accepts a block whose transactions all decode for this
// network. Invalid transactions are allowed to fail during execution (they pay
// their fee and roll back the rest), so this only rejects malformed data and
// blocks that repeat a transaction or hold more shielded proofs than a node can
// verify in time.
func (a *App) ProcessProposal(ctx context.Context, req *abci.ProcessProposalRequest) (*abci.ProcessProposalResponse, error) {
	_, span := a.start(ctx, "abci.process_proposal",
		attribute.Int("abci.tx_count", len(req.Txs)))
	defer span.End()
	var load protocol.ShieldedLoad
	txs := make([]protocol.Tx, 0, len(req.Txs))
	for _, raw := range req.Txs {
		tx, err := a.node.DecodeTx(raw)
		if err != nil || !load.Add(tx.Type, tx.Payload) {
			span.SetAttributes(attribute.Bool("abci.rejected", true))
			return &abci.ProcessProposalResponse{Status: abci.PROCESS_PROPOSAL_STATUS_REJECT}, nil
		}
		txs = append(txs, tx)
	}
	if a.node.Replays(txs) {
		span.SetAttributes(attribute.Bool("abci.rejected", true))
		return &abci.ProcessProposalResponse{Status: abci.PROCESS_PROPOSAL_STATUS_REJECT}, nil
	}
	return &abci.ProcessProposalResponse{Status: abci.PROCESS_PROPOSAL_STATUS_ACCEPT}, nil
}

// FinalizeBlock executes the decided block and returns the new app hash.
func (a *App) FinalizeBlock(ctx context.Context, req *abci.FinalizeBlockRequest) (*abci.FinalizeBlockResponse, error) {
	_, span := a.start(ctx, "abci.finalize_block",
		attribute.Int64("abci.height", req.Height),
		attribute.Int("abci.tx_count", len(req.Txs)))
	defer span.End()
	proposer := hex.EncodeToString(req.ProposerAddress)
	_, receipts, err := a.node.FinalizeTxs(req.Txs, uint64(req.Height), uint64(req.Time.Unix()), proposer)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	results := make([]*abci.ExecTxResult, len(receipts))
	for i, r := range receipts {
		res := &abci.ExecTxResult{Codespace: "arne", Log: r.Error}
		if !r.Success {
			res.Code = 1
			res.Info = string(r.Code)
		}
		results[i] = res
	}
	return &abci.FinalizeBlockResponse{
		TxResults: results, AppHash: a.node.Root(), ValidatorUpdates: validatorUpdates(receipts),
	}, nil
}

// Commit persists the block and returns the app hash.
func (a *App) Commit(ctx context.Context, _ *abci.CommitRequest) (*abci.CommitResponse, error) {
	_, span := a.start(ctx, "abci.commit")
	defer span.End()
	if err := a.node.CommitBlock(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	return &abci.CommitResponse{}, nil
}
