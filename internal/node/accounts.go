package node

import (
	"sort"

	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/protocol"
)

// TxRef places one transaction in the chain.
type TxRef struct {
	Height uint64
	Index  int
	Hash   string
}

// AccountTx is one entry of an account's history: the receipt plus where and
// when it landed.
type AccountTx struct {
	ledger.Receipt
	Index  int    `json:"index"`
	Time   uint64 `json:"time"`
	Signer string `json:"signer,omitempty"`
}

// indexBlock adds a block's transactions to the per-account history. An
// account is involved when it signed the transaction (which covers failed
// transactions: they pay a fee but emit no events) or when an event names it.
// Blocks arrive in height order, so each list stays sorted oldest first.
func (n *Node) indexBlock(b ledger.Block) {
	for i, hash := range b.TxHashes {
		seen := map[string]bool{}
		add := func(addr string) {
			if addr == "" || seen[addr] {
				return
			}
			seen[addr] = true
			n.accounts[addr] = append(n.accounts[addr], TxRef{Height: b.Height, Index: i, Hash: hash})
		}
		add(signerOf(b, i))
		if i < len(b.Receipts) {
			for _, event := range b.Receipts[i].Events {
				// Attribute order is not stable across encodings; sort so the
				// index is the same however the block was loaded.
				keys := make([]string, 0, len(event.Attrs))
				for key := range event.Attrs {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				for _, key := range keys {
					if isAddress(event.Attrs[key]) {
						add(event.Attrs[key])
					}
				}
			}
		}
	}
}

// unindexBefore drops history entries for pruned blocks. Lists are oldest
// first, so this trims a prefix.
func (n *Node) unindexBefore(before uint64) {
	for addr, refs := range n.accounts {
		cut := sort.Search(len(refs), func(i int) bool { return refs[i].Height >= before })
		if cut == len(refs) {
			delete(n.accounts, addr)
		} else if cut > 0 {
			n.accounts[addr] = append([]TxRef(nil), refs[cut:]...)
		}
	}
}

func signerOf(b ledger.Block, i int) string {
	if i >= len(b.Txs) {
		return ""
	}
	m, err := protocol.DecodeMap(b.Txs[i])
	if err != nil {
		return ""
	}
	tx, err := protocol.TxFromCBOR(m)
	if err != nil {
		return ""
	}
	return tx.Signer
}

func isAddress(value string) bool {
	_, _, err := protocol.DecodeAddress(value)
	return err == nil
}

// AccountTxs returns an account's transactions newest first. A non-zero
// cursor is the position of the last entry already returned, as
// (height, index); the next cursor is set when older entries remain.
func (n *Node) AccountTxs(address string, limit int, cursor *TxRef) ([]AccountTx, *TxRef) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	refs := n.accounts[address]
	end := len(refs)
	if cursor != nil {
		end = sort.Search(len(refs), func(i int) bool {
			r := refs[i]
			return r.Height > cursor.Height || r.Height == cursor.Height && r.Index >= cursor.Index
		})
	}
	out := make([]AccountTx, 0, min(limit, end))
	i := end - 1
	for ; i >= 0 && len(out) < limit; i-- {
		ref := refs[i]
		b, ok := n.blocks[ref.Height]
		if !ok || ref.Index >= len(b.Receipts) {
			continue
		}
		out = append(out, AccountTx{
			Receipt: b.Receipts[ref.Index], Index: ref.Index, Time: b.Time,
			Signer: signerOf(b, ref.Index),
		})
	}
	if i < 0 || len(out) == 0 {
		return out, nil
	}
	last := refs[i+1]
	return out, &TxRef{Height: last.Height, Index: last.Index}
}

// InitValidators records the genesis validator set from InitChain and
// persists it before the first block. On a restart before block 1 CometBFT
// calls InitChain again with the same set, which changes nothing.
func (n *Node) InitValidators(keys []ledger.ConsensusKey) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.state.SetGenesisValidators(keys); err != nil {
		return err
	}
	if err := n.store.SaveState(0, n.state.Snapshot()); err != nil {
		n.halted = "storage failure: " + err.Error()
		return err
	}
	n.state.ClearChanges()
	return nil
}
