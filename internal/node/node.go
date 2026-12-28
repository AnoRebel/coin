// Package node wires the ledger, mempool, block production, and persistence.
package node

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/smt"
	"github.com/anorebel/coin/internal/storage"
	"github.com/anorebel/coin/internal/webhook"
)

// Config configures a node.
type Config struct {
	Network       string
	Chain         string
	Params        ledger.Params
	Proposer      string
	MaxBlockTxs   int
	BlockInterval time.Duration
	Faucet        *protocol.KeyPair
	FaucetAmount  uint64
	Devnet        bool
	// KeepBlocks keeps the newest N blocks and prunes older ones; 0 archives
	// all blocks.
	KeepBlocks uint64
	// Webhooks delivers signed transaction notifications to these URLs.
	Webhooks []string
	// WebhookSeed is the 32-byte Ed25519 seed used to sign webhook bodies.
	WebhookSeed []byte
	// BlockSink receives committed blocks. Submit must not block; a nil sink
	// disables indexing.
	BlockSink BlockSink
}

// BlockSink is an optional, non-consensus consumer of committed blocks.
type BlockSink interface {
	Submit(ledger.Block)
}

// Event is a broadcast block notification.
type Event struct {
	Type     string          `json:"type"`
	Height   uint64          `json:"height"`
	Time     uint64          `json:"time"`
	Hash     string          `json:"hash"`
	Proposer string          `json:"proposer,omitempty"`
	TxHashes []string        `json:"tx_hashes,omitempty"`
	Receipt  *ledger.Receipt `json:"receipt,omitempty"`
	Index    int             `json:"index,omitempty"`
}

// Stream maps an event to the subscription stream that carries it.
func (e Event) Stream() string {
	switch e.Type {
	case "transaction":
		return "transactions"
	case "message":
		return "messages"
	default:
		return "blocks"
	}
}

// Node is a single-process ARNE node. Consensus is pluggable; this service owns
// deterministic block production and all query surfaces.
type Node struct {
	mu       sync.RWMutex
	cfg      Config
	state    *ledger.State
	store    storage.Store
	mempool  map[string]protocol.Tx
	receipts map[string]ledger.Receipt
	// proofs limits shielded transactions from peers, apiProofs those from the API.
	proofs    ProofGate
	apiProofs sync.Mutex
	blocks    map[uint64]ledger.Block
	// accounts lists, per address, the retained transactions that involve
	// it, oldest first. Like receipts it is rebuilt from blocks on start.
	accounts map[string][]TxRef
	subs     map[chan Event]struct{}
	webhooks *webhook.Dispatcher
	halted   string

	// submit and mempoolSize let an external consensus engine own block
	// production and the mempool (see internal/consensus).
	submit      func(raw []byte) error
	consensus   bool
	mempoolSize func() int
	reject      func(reason string)
	pending     *ledger.Block
}

// SetRejectReporter receives a metric callback whenever a transaction is
// rejected before entering the mempool.
func (n *Node) SetRejectReporter(fn func(reason string)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.reject = fn
}

// New opens or initializes a node.
func New(cfg Config, genesis ledger.Genesis, store storage.Store) (*Node, error) {
	if cfg.MaxBlockTxs <= 0 {
		cfg.MaxBlockTxs = 500
	}
	n := &Node{
		cfg: cfg, store: store,
		mempool:  map[string]protocol.Tx{},
		receipts: map[string]ledger.Receipt{},
		blocks:   map[uint64]ledger.Block{},
		accounts: map[string][]TxRef{},
		subs:     map[chan Event]struct{}{},
	}
	snap, height, ok, err := store.LoadState()
	if err != nil {
		return nil, err
	}
	if ok && height > 0 {
		s, err := ledger.StateFromSnapshot(cfg.Network, cfg.Chain, cfg.Params, snap)
		if err != nil {
			return nil, err
		}
		n.state = s
		if err := n.loadBlocks(); err != nil {
			return nil, err
		}
		n.checkStoredRoot(height)
		if err := n.startWebhooks(); err != nil {
			return nil, err
		}
		return n, nil
	}
	if last, ok, err := store.LastBlock(); err != nil {
		return nil, err
	} else if ok {
		return nil, fmt.Errorf("refusing to initialize genesis: last stored block %d (root %s)", last.Height, last.StateRoot)
	}
	s, err := ledger.NewGenesis(genesis)
	if err != nil {
		return nil, err
	}
	n.state = s
	if err := store.SaveState(0, s.Snapshot()); err != nil {
		return nil, err
	}
	s.ClearChanges()
	if err := n.startWebhooks(); err != nil {
		return nil, err
	}
	return n, nil
}

func (n *Node) startWebhooks() error {
	if len(n.cfg.Webhooks) == 0 {
		return nil
	}
	signer, err := webhook.NewSigner(n.cfg.WebhookSeed)
	if err != nil {
		return err
	}
	d, err := webhook.New(webhook.Config{Endpoints: n.cfg.Webhooks, Signer: signer})
	if err != nil {
		return err
	}
	d.Start()
	n.webhooks = d
	return nil
}

// WebhookPublicKey returns the key receivers pin, or empty when disabled.
func (n *Node) WebhookPublicKey() string {
	if n.webhooks == nil {
		return ""
	}
	return n.webhooks.PublicKey()
}

// CloseWebhooks drains queued deliveries. Call after the API server stops.
func (n *Node) CloseWebhooks() {
	if n.webhooks != nil {
		n.webhooks.Close()
	}
}

func (n *Node) loadBlocks() error {
	height := n.state.Height()
	for h := uint64(1); h <= height; h++ {
		b, ok, err := n.store.Block(h)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		n.blocks[h] = b
		for i, hash := range b.TxHashes {
			if i < len(b.Receipts) {
				n.keepReceipt(hash, b.Receipts[i])
			}
		}
		n.indexBlock(b)
	}
	return nil
}

// keepReceipt indexes a receipt by hash. A proposer can put an executed
// transaction in a later block, where it fails on its used nonce; that failure
// must not hide the payment that was made, or the charged failure.
func (n *Node) keepReceipt(hash string, r ledger.Receipt) {
	if old, ok := n.receipts[hash]; ok && (old.Success || old.Fee > 0) && !r.Success && r.Fee == 0 {
		return
	}
	n.receipts[hash] = r
}

// checkStoredRoot halts when the persisted last block does not match the state
// that was loaded. A mismatch means the data directory was corrupted or a
// divergent snapshot was restored; continuing would silently fork.
func (n *Node) checkStoredRoot(height uint64) {
	last, ok, err := n.store.LastBlock()
	if err != nil {
		n.halted = "storage failure: " + err.Error()
		return
	}
	if !ok {
		n.halted = fmt.Sprintf("state-root divergence: state height %d has no stored block", height)
		return
	}
	root := n.state.Root()
	if last.Height != height || last.StateRoot != hex.EncodeToString(root[:]) {
		n.halted = fmt.Sprintf(
			"state-root divergence: block %d root %s, state %d root %s",
			last.Height, last.StateRoot, height, hex.EncodeToString(root[:]),
		)
	}
}

// View runs fn while holding the node's read lock, so every value read inside
// comes from one committed state. fn must not call another Node method, write
// a response, or do heavy cryptography.
func (n *Node) View(fn func(*ledger.State) error) error {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return fn(n.state)
}

// Status is the node status read model.
type Status struct {
	Network   string `json:"network"`
	Chain     string `json:"chain"`
	Height    uint64 `json:"height"`
	StateRoot string `json:"state_root"`
	Time      uint64 `json:"time"`
	Mempool   int    `json:"mempool"`
	Halted    string `json:"halted,omitempty"`
	Devnet    bool   `json:"devnet"`
	Protocol  string `json:"protocol_version"`
	// Suites lists the signature suites accounts may use.
	Suites []string `json:"signature_suites"`
}

// RetainedBlocks returns how many blocks are held in storage.
func (n *Node) RetainedBlocks() int {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return len(n.blocks)
}

// Status returns a snapshot of node state.
func (n *Node) Status() Status {
	n.mu.RLock()
	defer n.mu.RUnlock()
	root := n.state.Root()
	mempool := len(n.mempool)
	if n.mempoolSize != nil {
		mempool = n.mempoolSize()
	}
	return Status{
		Network: n.cfg.Network, Chain: n.cfg.Chain, Height: n.state.Height(),
		StateRoot: hex.EncodeToString(root[:]), Time: n.state.BlockTime(),
		Mempool: mempool, Halted: n.halted, Devnet: n.cfg.Devnet,
		Protocol: protocol.ProtocolVersion, Suites: n.state.SignatureSuites(),
	}
}

// BlockTime returns the time of the latest block.
func (n *Node) BlockTime() uint64 {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state.BlockTime()
}

// Root returns the raw state root, for consensus engines that need the app hash.
func (n *Node) Root() []byte {
	n.mu.RLock()
	defer n.mu.RUnlock()
	root := n.state.Root()
	out := make([]byte, len(root))
	copy(out, root[:])
	return out
}

// SetBlockSink sets an optional, non-consensus consumer of committed blocks.
func (n *Node) SetBlockSink(sink BlockSink) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cfg.BlockSink = sink
}

// ErrConsensus means a consensus engine owns block production. A block made
// outside it would break the validator at the next height.
var ErrConsensus = errors.New("consensus produces blocks on this node")

// UseConsensus hands block production to an external engine for good.
func (n *Node) UseConsensus() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.consensus = true
}

// SetBroadcast routes submitted transactions to an external consensus engine.
// When unset, the node keeps its own mempool and ProduceBlock builds blocks.
func (n *Node) SetBroadcast(fn func(raw []byte) error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.submit = fn
}

// SetMempoolSize reports the external mempool size in /v1/status.
func (n *Node) SetMempoolSize(fn func() int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.mempoolSize = fn
}

// Balance reads an account balance under the node lock.
func (n *Node) Balance(address, asset string) uint64 {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state.Balance(address, asset)
}

// SubmitTx validates a raw canonical transaction and adds it to the mempool.
// In consensus mode it is and forwarded to the external engine instead.
func (n *Node) SubmitTx(raw []byte) (string, error) {
	m, err := protocol.DecodeMap(raw)
	if err != nil {
		n.reportReject("INVALID_SCHEMA")
		return "", fmt.Errorf("%w: decode: %v", protocol.ErrValidation, err)
	}
	tx, err := protocol.TxFromCBOR(m)
	if err != nil {
		n.reportReject(rejectionReason(err))
		return "", err
	}
	hash, err := tx.Hash()
	if err != nil {
		n.reportReject("INVALID_SCHEMA")
		return "", err
	}
	if err := n.warmSubmitted(tx); err != nil {
		n.reportReject(rejectionReason(err))
		return "", err
	}
	n.mu.Lock()
	if n.halted != "" {
		n.mu.Unlock()
		n.reportReject("HALTED")
		return "", errors.New("node is halted: " + n.halted)
	}
	now := uint64(time.Now().Unix())
	if err := n.state.CheckTx(tx, now); err != nil {
		n.mu.Unlock()
		n.reportReject(rejectionReason(err))
		return "", err
	}
	if n.submit != nil {
		submit := n.submit
		n.mu.Unlock()
		if err := submit(raw); err != nil {
			n.reportReject("SUBMIT_FAILED")
			return "", err
		}
		return hash, nil
	}
	if _, exists := n.mempool[hash]; exists {
		n.mu.Unlock()
		return hash, nil
	}
	// One live transaction per signer+nonce; the higher priority fee wins.
	for h, other := range n.mempool {
		if other.Signer == tx.Signer && other.Nonce == tx.Nonce {
			if other.PriorityFee >= tx.PriorityFee {
				n.mu.Unlock()
				n.reportReject(string(ledger.CodeMempoolConflict))
				return "", &ledger.Error{Code: ledger.CodeMempoolConflict, Message: "pending transaction at this nonce has equal or higher priority fee"}
			}
			delete(n.mempool, h)
		}
	}
	if len(n.mempool) >= 10_000 {
		n.mu.Unlock()
		n.reportReject("MEMPOOL_FULL")
		return "", errors.New("mempool full")
	}
	n.mempool[hash] = tx
	n.mu.Unlock()
	return hash, nil
}

// reportReject emits the rejection callback without holding the node lock.
func (n *Node) reportReject(reason string) {
	n.mu.RLock()
	fn := n.reject
	n.mu.RUnlock()
	if fn != nil {
		fn(reason)
	}
}

// rejectionReason names why a transaction failed to enter the mempool.
func rejectionReason(err error) string {
	switch {
	case errors.Is(err, protocol.ErrSignature):
		return "BAD_SIGNATURE"
	case errors.Is(err, protocol.ErrNetwork):
		return "WRONG_NETWORK"
	case errors.Is(err, protocol.ErrVersion), errors.Is(err, protocol.ErrValidation),
		errors.Is(err, protocol.ErrCBOR), errors.Is(err, protocol.ErrNonCanon),
		errors.Is(err, protocol.ErrCBORType), errors.Is(err, protocol.ErrCBORLimits):
		return "INVALID_SCHEMA"
	}
	if code := ledger.CodeOf(err); code != "" {
		return string(code)
	}
	return "REJECTED"
}

// DecodeTx decodes and checks the network/chain binding without touching state.
func (n *Node) DecodeTx(raw []byte) (protocol.Tx, error) {
	m, err := protocol.DecodeMap(raw)
	if err != nil {
		return protocol.Tx{}, err
	}
	tx, err := protocol.TxFromCBOR(m)
	if err != nil {
		return protocol.Tx{}, err
	}
	if tx.Network != n.cfg.Network || tx.Chain != n.cfg.Chain {
		return tx, fmt.Errorf("%w: expected %s/%s", protocol.ErrValidation, n.cfg.Network, n.cfg.Chain)
	}
	return tx, nil
}

// CheckRaw decodes and validates a transaction against current state. It is the
// app-side CheckTx used by an external consensus engine. A recheck runs after
// every block for every pending transaction, while the next block waits, so a
// shielded one gets only the cheap checks then: it passed the others before, and
// building and executing a block repeats them all.
func (n *Node) CheckRaw(raw []byte, recheck bool) (tx protocol.Tx, err error) {
	tx, err = n.DecodeTx(raw)
	if err != nil {
		return tx, err
	}
	if protocol.IsShielded(tx.Type) {
		if recheck {
			if err := n.PrecheckShielded(tx); err != nil {
				return tx, err
			}
			n.proofs.Kept(tx.Signer)
			return tx, nil
		}
		if signed(tx) {
			if err := n.PrecheckShielded(tx); err != nil {
				return tx, err
			}
			hash, err := tx.Hash()
			if err != nil {
				return tx, err
			}
			done, err := n.proofs.Enter(tx.Signer, hash)
			if err != nil {
				return tx, err
			}
			ledger.WarmProofs(tx)
			err = n.checkTx(tx)
			done(ProofOutcome(err, n.PrecheckShielded(tx)))
			return tx, err
		}
	}
	return tx, n.checkTx(tx)
}

func (n *Node) checkTx(tx protocol.Tx) error {
	// CheckTx writes to state and rolls back, so it needs the write lock.
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.halted != "" {
		return errors.New("node is halted: " + n.halted)
	}
	return n.state.CheckTx(tx, uint64(time.Now().Unix()))
}

// Replays reports whether a proposed block reuses a nonce, of an executed
// transaction or within the block. An honest proposer never does. The repeat
// would fail without a fee and could pass for the outcome of the original.
func (n *Node) Replays(txs []protocol.Tx) bool {
	n.mu.RLock()
	defer n.mu.RUnlock()
	last := map[string]uint64{}
	for _, tx := range txs {
		if nonce, ok := last[tx.Signer]; ok && tx.Nonce <= nonce || tx.Nonce < n.state.Nonce(tx.Signer) {
			return true
		}
		last[tx.Signer] = tx.Nonce
	}
	return false
}

// PrepareTxs decodes, filters, and canonically orders candidate transactions
// for a proposal. It never includes more than maxTxs or maxBytes.
func (n *Node) PrepareTxs(raws [][]byte, maxTxs, maxBytes int) [][]byte {
	// A write lock: simulation applies transactions and rolls them back, so it
	// must not overlap readers or another simulation.
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.halted != "" || len(raws) == 0 {
		return nil
	}
	txs := make([]protocol.Tx, 0, len(raws))
	byHash := make(map[string][]byte, len(raws))
	for _, raw := range raws {
		m, err := protocol.DecodeMap(raw)
		if err != nil {
			continue
		}
		tx, err := protocol.TxFromCBOR(m)
		if err != nil || tx.Network != n.cfg.Network || tx.Chain != n.cfg.Chain {
			continue
		}
		h, err := tx.Hash()
		if err != nil {
			continue
		}
		txs = append(txs, tx)
		byHash[h] = raw
	}
	ordered := ledger.OrderTxs(txs)
	expected := map[string]uint64{}
	next := func(signer string) uint64 {
		if v, ok := expected[signer]; ok {
			return v
		}
		return n.state.Nonce(signer)
	}
	now := uint64(time.Now().Unix())
	height := n.state.Height() + 1
	out := make([][]byte, 0, len(ordered))
	size := 0
	var load protocol.ShieldedLoad
	// Plan on top of the transactions already chosen, then undo the plan.
	n.state.Begin()
	defer n.state.Rollback()
	for _, tx := range ordered {
		if len(out) >= maxTxs {
			break
		}
		if tx.Nonce != next(tx.Signer) {
			continue
		}
		h, err := tx.Hash()
		if err != nil {
			continue
		}
		raw := byHash[h]
		if maxBytes > 0 && size+len(raw) > maxBytes {
			continue
		}
		grown := load
		if !grown.Add(tx.Type, tx.Payload) {
			continue
		}
		// Skip a note that an earlier transaction spends before checking proofs.
		if protocol.IsShielded(tx.Type) && n.state.PrecheckShielded(tx, now) != nil {
			continue
		}
		if !n.state.TryTx(tx, now, height) {
			continue
		}
		load = grown
		out = append(out, raw)
		size += len(raw)
		expected[tx.Signer] = tx.Nonce + 1
	}
	return out
}

// FinalizeTxs applies decided transactions in the given order and stages the
// block. CommitBlock persists it.
func (n *Node) FinalizeTxs(raws [][]byte, height, now uint64, proposer string) (ledger.Block, []ledger.Receipt, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.halted != "" {
		return ledger.Block{}, nil, errors.New("node is halted: " + n.halted)
	}
	txs := make([]protocol.Tx, 0, len(raws))
	for _, raw := range raws {
		m, err := protocol.DecodeMap(raw)
		if err != nil {
			return ledger.Block{}, nil, fmt.Errorf("decided tx: %w", err)
		}
		tx, err := protocol.TxFromCBOR(m)
		if err != nil {
			return ledger.Block{}, nil, fmt.Errorf("decided tx: %w", err)
		}
		txs = append(txs, tx)
	}
	block, receipts, err := n.state.ApplyOrderedBlock(txs, now, height, proposer)
	if err != nil {
		if errors.Is(err, ledger.ErrConservation) || errors.Is(err, ledger.ErrInvariant) {
			n.halted = err.Error()
		}
		return ledger.Block{}, nil, err
	}
	n.pending = &block
	return block, receipts, nil
}

// CommitBlock persists the block staged by FinalizeTxs and broadcasts it.
func (n *Node) CommitBlock() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.halted != "" {
		return errors.New("node is halted: " + n.halted)
	}
	b := n.pending
	if b == nil {
		return nil
	}
	if err := n.store.SaveCommit(*b, n.state.Changes()); err != nil {
		n.halted = "storage failure: " + err.Error()
		return err
	}
	n.state.ClearChanges()
	n.proofs.Committed()
	n.prune()
	n.blocks[b.Height] = *b
	for i, h := range b.TxHashes {
		if i < len(b.Receipts) {
			n.keepReceipt(h, b.Receipts[i])
		}
	}
	n.indexBlock(*b)
	n.pending = nil
	n.submitBlock(*b)
	n.broadcast(Event{
		Type: "block", Height: b.Height, Time: b.Time,
		Hash: mustHash(*b), Proposer: b.Proposer, TxHashes: b.TxHashes,
	})
	n.dispatchReceipts(*b, b.Receipts)
	return nil
}

// submitBlock hands a committed block to the optional index sink. Submit must
// not block block production.
func (n *Node) submitBlock(b ledger.Block) {
	if n.cfg.BlockSink != nil {
		n.cfg.BlockSink.Submit(b)
	}
}

// ProduceBlock finalizes a block. It returns the block (possibly empty).
func (n *Node) ProduceBlock(now uint64) (ledger.Block, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.consensus {
		return ledger.Block{}, ErrConsensus
	}
	if n.halted != "" {
		return ledger.Block{}, errors.New("node is halted: " + n.halted)
	}
	// Never back, even if the clock is: clients rely on a transaction being dead once
	// a block is past its expiry.
	now = max(now, n.state.BlockTime())
	selected := n.selectTxs()
	prevMempool := n.mempool
	// A failed tx keeps only its fee and nonce; ApplyTx rolls back the rest.
	block, receipts, err := n.state.ApplyBlock(selected, now, n.state.Height()+1, n.cfg.Proposer)
	if err != nil {
		if errors.Is(err, ledger.ErrConservation) || errors.Is(err, ledger.ErrInvariant) {
			n.halted = err.Error()
		}
		return ledger.Block{}, err
	}
	// Drop what the block settled or made unusable: anything with a receipt
	// (success or a charged failure), a nonce that is now used, or an expired
	// transaction. One that cannot succeed yet stays until it expires.
	done := make(map[string]bool, len(receipts))
	for _, r := range receipts {
		done[r.Hash] = true
	}
	nonces := map[string]uint64{}
	n.mempool = map[string]protocol.Tx{}
	for h, tx := range prevMempool {
		if done[h] || (tx.ExpiresAt != 0 && now > tx.ExpiresAt) {
			continue
		}
		next, ok := nonces[tx.Signer]
		if !ok {
			next = n.state.Nonce(tx.Signer)
			nonces[tx.Signer] = next
		}
		if tx.Nonce < next {
			continue
		}
		n.mempool[h] = tx
	}
	if err := n.store.SaveCommit(block, n.state.Changes()); err != nil {
		n.halted = "storage failure: " + err.Error()
		return ledger.Block{}, err
	}
	n.state.ClearChanges()
	n.prune()
	n.blocks[block.Height] = block
	for i, h := range block.TxHashes {
		if i < len(receipts) {
			n.keepReceipt(h, receipts[i])
		}
	}
	n.indexBlock(block)
	n.submitBlock(block)
	n.broadcast(Event{
		Type: "block", Height: block.Height, Time: block.Time,
		Hash: mustHash(block), Proposer: block.Proposer, TxHashes: block.TxHashes,
	})
	for index, receipt := range receipts {
		r := receipt
		n.broadcast(Event{
			Type: "transaction", Height: block.Height, Time: block.Time,
			Hash: receipt.Hash, Receipt: &r, Index: index,
		})
	}
	n.dispatchReceipts(block, receipts)
	return block, nil
}

// dispatchReceipts queues one signed webhook per transaction. Enqueue never
// blocks; a full queue drops events and receivers reconcile from the chain.
func (n *Node) dispatchReceipts(b ledger.Block, receipts []ledger.Receipt) {
	if n.webhooks == nil {
		return
	}
	hash := mustHash(b)
	for _, receipt := range receipts {
		n.webhooks.Enqueue("transaction", map[string]any{
			"block_height": b.Height, "block_hash": hash, "time": b.Time, "receipt": receipt,
		})
	}
}

// selectTxs picks executable transactions in canonical order.
func (n *Node) selectTxs() []protocol.Tx {
	all := make([]protocol.Tx, 0, len(n.mempool))
	for _, tx := range n.mempool {
		all = append(all, tx)
	}
	ordered := ledger.OrderTxs(all)
	expected := map[string]uint64{}
	next := func(signer string) uint64 {
		if v, ok := expected[signer]; ok {
			return v
		}
		return n.state.Nonce(signer)
	}
	out := make([]protocol.Tx, 0, len(ordered))
	now, height := uint64(time.Now().Unix()), n.state.Height()+1
	// Plan on top of the transactions already chosen, so a signer's next
	// transaction sees its earlier one, and one that would fail is left out.
	n.state.Begin()
	defer n.state.Rollback()
	for _, tx := range ordered {
		if len(out) >= n.cfg.MaxBlockTxs {
			break
		}
		if tx.Nonce != next(tx.Signer) {
			continue
		}
		if !n.state.TryTx(tx, now, height) {
			continue
		}
		out = append(out, tx)
		expected[tx.Signer] = tx.Nonce + 1
	}
	return out
}

func mustHash(b ledger.Block) string {
	h, err := b.Hash()
	if err != nil {
		return ""
	}
	return h
}

// prune drops blocks outside the configured retention window. The caller holds
// the node lock.
func (n *Node) prune() {
	if n.cfg.KeepBlocks == 0 {
		return
	}
	height := n.state.Height()
	if height <= n.cfg.KeepBlocks {
		return
	}
	before := height - n.cfg.KeepBlocks + 1
	if err := n.store.Prune(before); err != nil {
		n.halted = "prune failure: " + err.Error()
		return
	}
	for h, b := range n.blocks {
		if h >= before {
			continue
		}
		for _, hash := range b.TxHashes {
			delete(n.receipts, hash)
		}
		delete(n.blocks, h)
	}
	n.unindexBefore(before)
}

// Block returns a block by height.
func (n *Node) Block(height uint64) (ledger.Block, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	b, ok := n.blocks[height]
	return b, ok
}

// LastBlock returns the newest committed block.
func (n *Node) LastBlock() (ledger.Block, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	b, ok := n.blocks[n.state.Height()]
	return b, ok
}

// OldestBlock returns the lowest retained block height, or 0 when none is kept.
func (n *Node) OldestBlock() uint64 {
	n.mu.RLock()
	defer n.mu.RUnlock()
	var oldest uint64
	for h := range n.blocks {
		if oldest == 0 || h < oldest {
			oldest = h
		}
	}
	return oldest
}

// Blocks returns blocks at or below from, newest first, up to limit.
func (n *Node) Blocks(limit int, before uint64) []ledger.Block {
	n.mu.RLock()
	defer n.mu.RUnlock()
	heights := make([]uint64, 0, len(n.blocks))
	for h := range n.blocks {
		if before == 0 || h < before {
			heights = append(heights, h)
		}
	}
	sort.Slice(heights, func(i, j int) bool { return heights[i] > heights[j] })
	if limit <= 0 || limit > len(heights) {
		limit = len(heights)
	}
	out := make([]ledger.Block, 0, limit)
	for _, h := range heights[:limit] {
		out = append(out, n.blocks[h])
	}
	return out
}

// ListBlocks returns one page of blocks and the next cursor. Cursor 0 starts
// at the newest block when descending or the oldest when ascending; a non-zero
// cursor is the last height already returned. proposer limits the page to one
// proposer and is applied before the page is taken.
func (n *Node) ListBlocks(limit int, cursor uint64, ascending bool, proposer string) ([]ledger.Block, uint64) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	heights := make([]uint64, 0, len(n.blocks))
	for h, b := range n.blocks {
		if cursor != 0 {
			if ascending && h <= cursor || !ascending && h >= cursor {
				continue
			}
		}
		if proposer != "" && b.Proposer != proposer {
			continue
		}
		heights = append(heights, h)
	}
	sort.Slice(heights, func(i, j int) bool {
		if ascending {
			return heights[i] < heights[j]
		}
		return heights[i] > heights[j]
	})
	next := uint64(0)
	if limit > 0 && len(heights) > limit {
		heights = heights[:limit]
		next = heights[len(heights)-1]
	}
	out := make([]ledger.Block, 0, len(heights))
	for _, h := range heights {
		out = append(out, n.blocks[h])
	}
	return out, next
}

// Receipt returns a transaction receipt.
func (n *Node) Receipt(hash string) (ledger.Receipt, bool) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	r, ok := n.receipts[hash]
	return r, ok
}

// Intent returns a payment intent.
func (n *Node) Intent(id string) (protocol.Intent, bool, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state.Intent(id)
}

// Subscription returns a recurring-payment authorization.
func (n *Node) Subscription(id string) (protocol.Subscription, bool, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state.Subscription(id)
}

// Transfer returns the index entry for a finalized transfer.
func (n *Node) Transfer(hash string) (protocol.Transfer, bool, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state.Transfer(hash)
}

// TransferMemo returns the memo a transfer or batch item carried: plain text or
// sealed bytes. Both are empty if it had none or its block was pruned.
func (n *Node) TransferMemo(ref string) (memo string, sealed []byte) {
	hash, item, batch := strings.Cut(ref, ":")
	n.mu.RLock()
	defer n.mu.RUnlock()
	block := n.blocks[n.receipts[hash].Height]
	i := slices.Index(block.TxHashes, hash)
	if i < 0 || i >= len(block.Txs) {
		return "", nil
	}
	m, err := protocol.DecodeMap(block.Txs[i])
	if err != nil {
		return "", nil
	}
	tx, err := protocol.TxFromCBOR(m)
	if err != nil {
		return "", nil
	}
	payload := tx.Payload
	if batch {
		items, _ := payload["items"].([]any)
		index, err := strconv.Atoi(item)
		if err != nil || index < 0 || index >= len(items) {
			return "", nil
		}
		payload, _ = items[index].(map[string]any)
	}
	memo, _ = payload["memo"].(string)
	sealed, _ = payload["memo_enc"].([]byte)
	return memo, sealed
}

// Refunded returns the total refunded against a transfer.
func (n *Node) Refunded(hash string) uint64 {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state.Refunded(hash)
}

// signed reports whether a transaction is well-formed and its signature good.
// If not, the ledger names the problem before it looks at a proof.
func signed(tx protocol.Tx) bool { return tx.Validate() == nil && tx.Verify() == nil }

// PrecheckShielded runs the cheap checks of a shielded transaction.
func (n *Node) PrecheckShielded(tx protocol.Tx) error {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state.PrecheckShielded(tx, uint64(time.Now().Unix()))
}

// warmSubmitted verifies the range proofs of a shielded transaction from the
// node's own API, one at a time, before the node lock is taken. The slow part
// then never holds up consensus; the results are remembered and used again under
// the lock. It returns the error of a transaction that is not worth checking.
func (n *Node) warmSubmitted(tx protocol.Tx) error {
	if !protocol.IsShielded(tx.Type) || !signed(tx) {
		return nil
	}
	n.apiProofs.Lock()
	defer n.apiProofs.Unlock()
	if err := n.PrecheckShielded(tx); err != nil {
		return err
	}
	ledger.WarmProofs(tx)
	return nil
}

// Simulate dry-runs a transaction without touching state.
func (n *Node) Simulate(raw []byte) (ledger.Receipt, error) {
	m, err := protocol.DecodeMap(raw)
	if err != nil {
		return ledger.Receipt{}, err
	}
	tx, err := protocol.TxFromCBOR(m)
	if err != nil {
		return ledger.Receipt{}, err
	}
	// A failed precheck is left for the simulation to report as a receipt.
	_ = n.warmSubmitted(tx)
	// SimulateTx writes to state and rolls back, so it needs the write lock.
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.state.SimulateTx(tx, uint64(time.Now().Unix()), n.state.Height()+1), nil
}

// Subscribe returns an event channel and a cancel function.
func (n *Node) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	n.mu.Lock()
	n.subs[ch] = struct{}{}
	n.mu.Unlock()
	return ch, func() {
		n.mu.Lock()
		if _, ok := n.subs[ch]; ok {
			delete(n.subs, ch)
			close(ch)
		}
		n.mu.Unlock()
	}
}

func (n *Node) broadcast(e Event) {
	for ch := range n.subs {
		select {
		case ch <- e:
		default: // slow consumer: drop rather than block consensus
		}
	}
}

// Faucet sends devnet ARCE to an address from the node's faucet key.
func (n *Node) Faucet(addr string) (string, error) {
	if n.cfg.Faucet == nil || !n.cfg.Devnet {
		return "", errors.New("faucet is only available on devnet")
	}
	if err := protocol.ValidateAddress(addr, n.cfg.Network); err != nil {
		return "", err
	}
	n.mu.RLock()
	info, _ := n.state.Account(n.cfg.Faucet.Address)
	n.mu.RUnlock()
	amount := n.cfg.FaucetAmount
	if amount == 0 {
		amount = 10_000_000_000 // 100 ARCE
	}
	native := protocol.NativeAsset(n.cfg.Network)
	balance := info.Balances[native]
	if balance <= amount {
		return "", errors.New("faucet empty")
	}
	tx := protocol.Tx{
		Version: protocol.CurrentTxVersion, Network: n.cfg.Network, Chain: n.cfg.Chain,
		Type: protocol.TxTransfer, Signer: n.cfg.Faucet.Address, Nonce: info.Nonce,
		CreatedAt: uint64(time.Now().Unix()), ExpiresAt: uint64(time.Now().Unix()) + 3600,
		FeeAsset: native, MaxFee: n.cfg.Params.BaseFee,
		Payload: map[string]any{"asset": native, "to": addr, "amount": amount},
	}
	if err := tx.Sign(n.cfg.Faucet); err != nil {
		return "", err
	}
	enc, err := protocol.Encode(tx.ToCBOR())
	if err != nil {
		return "", err
	}
	return n.SubmitTx(enc)
}

// Proof returns a state proof for a namespaced key.
func (n *Node) Proof(key string) (smt.Proof, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.state.Tree().Prove(key), nil
}
