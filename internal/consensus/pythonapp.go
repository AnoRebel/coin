package consensus

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/ed25519"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
)

// PythonApp runs the Python parity node as the ABCI application.
//
// CometBFT owns consensus and networking. This adapter forwards each ABCI call
// over a line-delimited JSON pipe to `python -m arne.abci`, which executes the
// Python ledger and returns its app hash. A Go validator and a Python validator
// on the same chain therefore agree on every finalized block, or consensus
// stops because their app hashes differ.
type PythonApp struct {
	*abci.BaseApplication

	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *bufio.Reader
	network string
	chain   string
	proofs  node.ProofGate
}

// pyResponse carries every ABCI response shape; unused fields stay zero.
type pyResponse struct {
	Error     string       `json:"error"`
	Height    int64        `json:"height"`
	AppHash   string       `json:"app_hash"`
	Code      uint32       `json:"code"`
	Codespace string       `json:"codespace"`
	Log       string       `json:"log"`
	Info      string       `json:"info"`
	Txs       []string     `json:"txs"`
	Status    string       `json:"status"`
	Value     string       `json:"value"`
	TxResults []pyTxResult `json:"tx_results"`
	// ValidatorUpdates are the block's consensus key rotations.
	ValidatorUpdates []pyValidatorUpdate `json:"validator_updates"`
}

type pyValidatorUpdate struct {
	PubKey string `json:"pub_key"`
	Power  int64  `json:"power"`
}

type pyTxResult struct {
	Code      uint32 `json:"code"`
	Codespace string `json:"codespace"`
	Log       string `json:"log"`
	Info      string `json:"info"`
}

// NewPythonApp starts the Python app process. command is run through the
// shell, so operators can pass flags and environment assignments.
func NewPythonApp(command, network, chain string) (*PythonApp, error) {
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Stderr = os.Stderr
	// Its own process group, so Close can stop the shell and everything it
	// started (uv, then python) rather than orphaning them.
	ownGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("python abci: %w", err)
	}
	return &PythonApp{
		BaseApplication: abci.NewBaseApplication(),
		cmd:             cmd,
		stdin:           stdin,
		stdout:          bufio.NewReaderSize(stdout, 1<<20),
		network:         network,
		chain:           chain,
	}, nil
}

// Close stops the child process.
func (a *PythonApp) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cmd == nil || a.cmd.Process == nil {
		return nil
	}
	// End of input is the bridge's shutdown signal; give the app a moment
	// to finish its last write, then stop whatever is left of the group.
	_ = a.stdin.Close()
	done := make(chan struct{})
	go func() {
		_ = a.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	killGroup(a.cmd)
	<-done
	a.cmd = nil
	return nil
}

func (a *PythonApp) call(request any) (pyResponse, error) {
	var response pyResponse
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cmd == nil {
		return response, errors.New("python abci: process is closed")
	}
	body, err := json.Marshal(request)
	if err != nil {
		return response, err
	}
	if _, err := a.stdin.Write(append(body, '\n')); err != nil {
		return response, fmt.Errorf("python abci: write: %w", err)
	}
	line, err := a.stdout.ReadBytes('\n')
	if err != nil {
		return response, fmt.Errorf("python abci: read: %w", err)
	}
	if err := json.Unmarshal(line, &response); err != nil {
		return response, fmt.Errorf("python abci: bad response %q: %w", line, err)
	}
	if response.Error != "" {
		return response, errors.New(response.Error)
	}
	return response, nil
}

// Info reports the last committed height and app hash.
func (a *PythonApp) Info(context.Context, *abci.InfoRequest) (*abci.InfoResponse, error) {
	response, err := a.call(map[string]any{"method": "info"})
	if err != nil {
		return nil, err
	}
	hash, err := hex.DecodeString(response.AppHash)
	if err != nil {
		return nil, fmt.Errorf("python abci: app hash: %w", err)
	}
	return &abci.InfoResponse{
		Data: "arne/1", Version: "0.4.4", AppVersion: 1,
		LastBlockHeight: response.Height, LastBlockAppHash: hash,
	}, nil
}

// InitChain verifies the chain id and returns the genesis app hash.
func (a *PythonApp) InitChain(_ context.Context, req *abci.InitChainRequest) (*abci.InitChainResponse, error) {
	validators := make([]map[string]any, 0, len(req.Validators))
	for _, v := range req.Validators {
		if v.PubKeyType == ed25519.KeyType {
			validators = append(validators, map[string]any{"pub_key": hex.EncodeToString(v.PubKeyBytes), "power": v.Power})
		}
	}
	response, err := a.call(map[string]any{
		"method": "init_chain", "chain_id": req.ChainId, "validators": validators,
	})
	if err != nil {
		return nil, err
	}
	hash, err := hex.DecodeString(response.AppHash)
	if err != nil {
		return nil, fmt.Errorf("python abci: app hash: %w", err)
	}
	return &abci.InitChainResponse{AppHash: hash}, nil
}

// errPipe marks a check that the Python app did not answer.
var errPipe = errors.New("python abci: no answer")

// enterProofs turns away shielded transactions here, outside the pipe: Python
// needs seconds for a proof and answers nothing else meanwhile. Anything
// malformed is left for the app to name.
func (a *PythonApp) enterProofs(raw []byte) (done func(error), err error) {
	done = func(error) {}
	m, err := protocol.DecodeMap(raw)
	if err != nil {
		return done, nil
	}
	tx, err := protocol.TxFromCBOR(m)
	if err != nil || !protocol.IsShielded(tx.Type) || tx.Validate() != nil || tx.Verify() != nil {
		return done, nil
	}
	// The cheap checks; a recheck runs only those.
	precheck := func() error {
		cheap, err := a.call(map[string]any{"method": "check_tx", "tx": hex.EncodeToString(raw), "recheck": true})
		if err == nil && cheap.Code != 0 {
			err = &ledger.Error{Code: ledger.Code(cheap.Info), Message: cheap.Log}
		}
		return err
	}
	if err := precheck(); err != nil {
		return nil, err
	}
	hash, err := tx.Hash()
	if err != nil {
		return done, nil
	}
	leave, err := a.proofs.Enter(tx.Signer, hash)
	if err != nil {
		return nil, err
	}
	done = func(err error) {
		if errors.Is(err, errPipe) {
			leave(node.ProofDropped)
			return
		}
		leave(node.ProofOutcome(err, precheck()))
	}
	if !ledger.WarmProofs(tx) {
		err := errors.New("invalid range proof")
		done(err)
		return nil, err
	}
	return done, nil
}

// CheckTx admits a transaction to the mempool.
func (a *PythonApp) CheckTx(_ context.Context, req *abci.CheckTxRequest) (*abci.CheckTxResponse, error) {
	recheck := req.Type == abci.CHECK_TX_TYPE_RECHECK
	done := func(error) {}
	if !recheck {
		var err error
		if done, err = a.enterProofs(req.Tx); err != nil {
			return &abci.CheckTxResponse{Code: 1, Codespace: "arne", Log: err.Error()}, nil
		}
	}
	response, err := a.call(map[string]any{
		"method": "check_tx", "tx": hex.EncodeToString(req.Tx), "recheck": recheck,
	})
	if err != nil {
		done(errPipe)
		return nil, err
	}
	if response.Code != 0 {
		done(errors.New(response.Log))
	} else {
		done(nil)
	}
	if recheck && response.Code == 0 {
		if m, err := protocol.DecodeMap(req.Tx); err == nil {
			if tx, err := protocol.TxFromCBOR(m); err == nil && protocol.IsShielded(tx.Type) {
				a.proofs.Kept(tx.Signer)
			}
		}
	}
	return &abci.CheckTxResponse{
		Code: response.Code, Codespace: response.Codespace,
		Log: response.Log, Info: response.Info,
	}, nil
}

// PrepareProposal orders and filters the mempool transactions.
func (a *PythonApp) PrepareProposal(_ context.Context, req *abci.PrepareProposalRequest) (*abci.PrepareProposalResponse, error) {
	txs := make([]string, len(req.Txs))
	for i, raw := range req.Txs {
		txs[i] = hex.EncodeToString(raw)
	}
	response, err := a.call(map[string]any{
		"method": "prepare_proposal", "txs": txs, "max_tx_bytes": req.MaxTxBytes,
	})
	if err != nil {
		return nil, err
	}
	out := make([][]byte, len(response.Txs))
	for i, tx := range response.Txs {
		raw, err := hex.DecodeString(tx)
		if err != nil {
			return nil, fmt.Errorf("python abci: proposal tx: %w", err)
		}
		out[i] = raw
	}
	return &abci.PrepareProposalResponse{Txs: out}, nil
}

// ProcessProposal accepts a block whose transactions all decode for this
// network. Invalid transactions are allowed to fail during execution.
func (a *PythonApp) ProcessProposal(_ context.Context, req *abci.ProcessProposalRequest) (*abci.ProcessProposalResponse, error) {
	txs := make([]string, len(req.Txs))
	for i, raw := range req.Txs {
		txs[i] = hex.EncodeToString(raw)
	}
	response, err := a.call(map[string]any{
		"method": "process_proposal", "txs": txs,
	})
	if err != nil {
		return nil, err
	}
	status := abci.PROCESS_PROPOSAL_STATUS_REJECT
	if response.Status == "accept" {
		status = abci.PROCESS_PROPOSAL_STATUS_ACCEPT
	}
	return &abci.ProcessProposalResponse{Status: status}, nil
}

// FinalizeBlock executes the decided block and returns the new app hash.
func (a *PythonApp) FinalizeBlock(_ context.Context, req *abci.FinalizeBlockRequest) (*abci.FinalizeBlockResponse, error) {
	txs := make([]string, len(req.Txs))
	for i, raw := range req.Txs {
		txs[i] = hex.EncodeToString(raw)
	}
	response, err := a.call(map[string]any{
		"method": "finalize_block", "txs": txs,
		"height": req.Height, "time": req.Time.Unix(),
		"proposer": hex.EncodeToString(req.ProposerAddress),
	})
	if err != nil {
		return nil, err
	}
	hash, err := hex.DecodeString(response.AppHash)
	if err != nil {
		return nil, fmt.Errorf("python abci: app hash: %w", err)
	}
	results := make([]*abci.ExecTxResult, len(response.TxResults))
	for i, result := range response.TxResults {
		results[i] = &abci.ExecTxResult{
			Code: result.Code, Codespace: result.Codespace,
			Log: result.Log, Info: result.Info,
		}
	}
	updates := make([]abci.ValidatorUpdate, len(response.ValidatorUpdates))
	for i, u := range response.ValidatorUpdates {
		pub, err := hex.DecodeString(u.PubKey)
		if err != nil {
			return nil, fmt.Errorf("python abci: validator update: %w", err)
		}
		updates[i] = abci.ValidatorUpdate{Power: u.Power, PubKeyType: ed25519.KeyType, PubKeyBytes: pub}
	}
	return &abci.FinalizeBlockResponse{TxResults: results, AppHash: hash, ValidatorUpdates: updates}, nil
}

// Commit persists the block staged by FinalizeBlock.
func (a *PythonApp) Commit(context.Context, *abci.CommitRequest) (*abci.CommitResponse, error) {
	if _, err := a.call(map[string]any{"method": "commit"}); err != nil {
		return nil, err
	}
	a.proofs.Committed()
	return &abci.CommitResponse{}, nil
}

// Query serves read-only app queries.
func (a *PythonApp) Query(_ context.Context, req *abci.QueryRequest) (*abci.QueryResponse, error) {
	response, err := a.call(map[string]any{
		"method": "query", "path": req.Path, "data": hex.EncodeToString(req.Data),
	})
	if err != nil {
		return nil, err
	}
	value, err := hex.DecodeString(response.Value)
	if err != nil {
		return nil, fmt.Errorf("python abci: query value: %w", err)
	}
	return &abci.QueryResponse{
		Code: response.Code, Log: response.Log,
		Value: value, Height: response.Height,
	}, nil
}
