"""The benchmark corpus must stay valid as the ledger changes."""

from __future__ import annotations

from arne import bench, ledger


def test_signed_corpus_is_valid_and_bounded() -> None:
    txs = bench._signed(100)
    assert len(txs) == 100
    per_signer: dict[str, int] = {}
    for tx in txs:
        tx.validate()
        per_signer[tx.signer] = per_signer.get(tx.signer, 0) + 1
    assert max(per_signer.values()) <= 64

    state = ledger.new_genesis(bench._genesis(bench._key(bench.SIGNERS)))
    for tx in txs:
        assert state.check_tx(tx, tx.created_at) is None
