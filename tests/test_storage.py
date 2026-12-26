"""On-disk schema versioning and migrations for the Python FileStore."""

from __future__ import annotations

import hashlib
import importlib.util
import json
from pathlib import Path

import pytest
from arne import cbor, ledger, node, types
from arne.api import ApiConfig, create_app
from arne.keys import keypair_from_mnemonic
from fastapi.testclient import TestClient


def _store(tmp_path) -> node.FileStore:
    return node.FileStore(tmp_path / "data")


def test_fresh_store_migrates_to_current_and_is_idempotent(tmp_path) -> None:
    store = _store(tmp_path)
    assert store.schema_version() == node.SCHEMA_VERSION
    store.save_block(
        ledger.Block(height=1, time=1, proposer="", prev_root="", state_root="", tx_root="")
    )
    store.close()

    reopened = _store(tmp_path)
    assert reopened.schema_version() == node.SCHEMA_VERSION
    assert reopened.block(1) is not None


def test_status_read_does_not_migrate(tmp_path) -> None:
    data = tmp_path / "data"
    (data / "blocks").mkdir(parents=True)
    assert node.read_schema_version(data) == 0
    store = node.FileStore(data, auto_migrate=False)
    assert store.schema_version() == 0
    store.migrate()
    assert node.read_schema_version(data) == node.SCHEMA_VERSION


def test_rollback_to_zero_and_reopen_remigrates(tmp_path) -> None:
    store = _store(tmp_path)
    store.migrate(0)
    assert store.schema_version() == 0
    store.migrate(0)  # second rollback is a no-op
    store.close()
    opened = _store(tmp_path)
    assert opened.schema_version() == node.SCHEMA_VERSION


def test_second_process_cannot_share_the_data_dir(tmp_path) -> None:
    store = _store(tmp_path)
    with pytest.raises(ledger.InvariantError):
        _store(tmp_path)
    store.close()
    reopened = _store(tmp_path)
    assert reopened.schema_version() == node.SCHEMA_VERSION
    reopened.close()


def test_newer_schema_is_refused(tmp_path) -> None:
    data = tmp_path / "data"
    (data / "blocks").mkdir(parents=True)
    (data / "schema.json").write_text(json.dumps({"version": node.SCHEMA_VERSION + 1}))
    with pytest.raises(ledger.InvariantError):
        node.FileStore(data)


def test_unsupported_target_is_refused(tmp_path) -> None:
    store = _store(tmp_path)
    with pytest.raises(ValueError):
        store.migrate(node.SCHEMA_VERSION + 1)


def test_failing_step_leaves_version_unchanged(tmp_path, monkeypatch) -> None:
    store = _store(tmp_path)
    store.migrate(0)
    monkeypatch.setitem(
        node._MIGRATIONS,
        1,
        ("boom", lambda: (_ for _ in ()).throw(RuntimeError("boom")), lambda: None),
    )
    with pytest.raises(RuntimeError):
        store.migrate(1)
    assert store.schema_version() == 0


def test_missing_step_is_refused(tmp_path, monkeypatch) -> None:
    store = _store(tmp_path)
    store.migrate(0)
    monkeypatch.delitem(node._MIGRATIONS, 1)
    with pytest.raises(ValueError):
        store.migrate(1)
    assert store.schema_version() == 0


def _block(height: int) -> ledger.Block:
    return ledger.Block(height=height, time=height, proposer="p", prev_root="",
                        state_root="", tx_root="", tx_hashes=[], receipts=[])


def test_state_log_replays_changes_and_deletes(tmp_path) -> None:
    store = _store(tmp_path)
    store.save_state(0, {"a": b"1", "b": b"2"})
    store.save_commit(_block(1), {"b": b"9", "c": b"3"})
    store.save_commit(_block(2), {"a": None})
    store.close()
    reopened = _store(tmp_path)
    assert reopened.load_state() == ({"b": b"9", "c": b"3"}, 2)
    reopened.close()


def test_torn_log_tail_and_uncommitted_block_are_ignored(tmp_path) -> None:
    store = _store(tmp_path)
    store.save_state(0, {"a": b"1"})
    store.save_commit(_block(1), {"a": b"2"})
    # A change line whose block file was never written (crash before the
    # commit point), then half a line.
    store.save_commit(_block(2), {"a": b"3"})
    (tmp_path / "data" / "blocks" / f"{2:020d}.json").unlink()
    with open(tmp_path / "data" / "state.log", "ab") as handle:
        handle.write(b"deadbeef {\"height\": 3")
    store.close()
    reopened = _store(tmp_path)
    assert reopened.load_state() == ({"a": b"2"}, 1)
    reopened.close()


def test_state_log_compacts(tmp_path, monkeypatch) -> None:
    monkeypatch.setattr(node, "LOG_COMPACT_EVERY", 3)
    store = _store(tmp_path)
    store.save_state(0, {})
    for height in range(1, 5):
        store.save_commit(_block(height), {f"k{height}": b"x"})
    lines = (tmp_path / "data" / "state.log").read_bytes().count(b"\n")
    assert lines == 1  # compacted after block 3, then block 4 appended
    assert store.load_state() == ({f"k{h}": b"x" for h in range(1, 5)}, 4)
    store.close()


def test_rollback_to_schema_1_folds_the_log(tmp_path) -> None:
    store = _store(tmp_path)
    store.save_state(0, {"a": b"1"})
    store.save_commit(_block(1), {"a": b"2", "b": b"3"})
    store.migrate(1)
    assert not (tmp_path / "data" / "state.log").exists()
    assert store.load_state() == ({"a": b"2", "b": b"3"}, 1)
    store.close()


def test_block_keeps_raw_transactions_in_the_go_record_shape(tmp_path) -> None:
    store = _store(tmp_path)
    block = _block(1)
    block.tx_hashes = ["aa"]
    block.txs = [b"\x01\x02\xff"]
    store.save_state(0, {})
    store.save_commit(block, {})
    record = json.loads((tmp_path / "data" / "blocks" / f"{1:020d}.json").read_text())
    # Go encodes []byte as standard base64.
    assert record["txs"] == ["AQL/"]
    assert set(record) == {"height", "time", "proposer", "prev_root", "state_root",
                           "tx_root", "tx_hashes", "txs", "receipts"}
    assert store.block(1).txs == [b"\x01\x02\xff"]
    store.close()


NETWORK = "arne:devnet"
MNEMONIC = (
    "abandon abandon abandon abandon abandon abandon abandon abandon "
    "abandon abandon abandon about"
)


def _config_keys():
    funder = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 0, NETWORK)
    faucet = keypair_from_mnemonic(MNEMONIC, "", 0, 0, 1, NETWORK)
    genesis = node.devnet_genesis(NETWORK, 1_700_000_000, funder, faucet)
    cfg = node.Config(
        network=NETWORK, chain=genesis.chain, params=ledger.default_params(),
        proposer=funder.address, faucet=faucet, devnet=True,
    )
    return cfg, genesis, funder


def _open_node(tmp_path, backend="file"):
    cfg, genesis, funder = _config_keys()
    if backend == "rocks":
        from arne.rocksstore import RocksStore

        store = RocksStore(tmp_path / "db")
    else:
        store = node.FileStore(tmp_path / "data")
    return node.Node.open(cfg, genesis, store), cfg, genesis, funder


def _reopen(tmp_path, cfg, genesis, backend="file"):
    if backend == "rocks":
        from arne.rocksstore import RocksStore

        store = RocksStore(tmp_path / "db")
    else:
        store = node.FileStore(tmp_path / "data")
    return node.Node.open(cfg, genesis, store)


def _compact_file_store(opened: node.Node) -> None:
    loaded = opened.store.load_state()
    assert loaded is not None
    opened.store.save_state(loaded[1], loaded[0])


def _tamper_file_state(tmp_path) -> None:
    path = tmp_path / "data" / "state.json"
    raw = path.read_bytes()
    doc = json.loads(raw[32:])
    balance_key = next(k for k in doc["state"] if k.startswith("balance/"))
    value = doc["state"][balance_key]
    doc["state"][balance_key] = value[:-2] + ("00" if value[-2:] != "00" else "01")
    body = json.dumps(doc, sort_keys=True, separators=(",", ":")).encode()
    path.write_bytes(hashlib.sha256(body).digest() + body)


def _tamper_rocks_state(tmp_path) -> None:
    from arne.rocksstore import STATE_PREFIX, RocksStore

    store = RocksStore(tmp_path / "db")
    keys = [
        k for k in store.db.keys()
        if isinstance(k, bytes) and k.startswith(STATE_PREFIX + b"balance/")
    ]
    assert keys
    value = bytes(store.db.get(keys[0]) or b"")
    store.db.put(keys[0], value[:-1] + bytes([(value[-1] if value else 0) ^ 1]))
    store.close()


@pytest.mark.parametrize(
    "backend",
    [
        "file",
        pytest.param(
            "rocks",
            marks=pytest.mark.skipif(
                importlib.util.find_spec("rocksdict") is None,
                reason="rocksdict not installed",
            ),
        ),
    ],
)
def test_changed_state_value_halts(tmp_path, backend) -> None:
    opened, cfg, genesis, _ = _open_node(tmp_path, backend)
    opened.produce_block(1_700_000_001)
    if backend == "file":
        _compact_file_store(opened)
    opened.store.close()
    if backend == "file":
        _tamper_file_state(tmp_path)
    else:
        _tamper_rocks_state(tmp_path)
    again = _reopen(tmp_path, cfg, genesis, backend)
    assert "state-root divergence" in again.halted
    again.store.close()


def test_corrupt_middle_state_log_line_halts(tmp_path) -> None:
    opened, cfg, genesis, _ = _open_node(tmp_path)
    for height in range(1, 4):
        opened.produce_block(1_700_000_000 + height)
    opened.store.close()
    log = tmp_path / "data" / "state.log"
    lines = log.read_bytes().splitlines()
    assert len(lines) >= 3
    _, _, body = lines[1].partition(b" ")
    lines[1] = b"0" * 64 + b" " + body
    log.write_bytes(b"\n".join(lines) + b"\n")
    again = _reopen(tmp_path, cfg, genesis)
    assert "state-root divergence" in again.halted
    again.store.close()


def test_missing_last_block_halts(tmp_path) -> None:
    opened, cfg, genesis, _ = _open_node(tmp_path)
    opened.produce_block(1_700_000_001)
    opened.produce_block(1_700_000_002)
    _compact_file_store(opened)
    opened.store.close()
    (tmp_path / "data" / "blocks" / f"{2:020d}.json").unlink()
    again = _reopen(tmp_path, cfg, genesis)
    assert "state-root divergence" in again.halted
    again.store.close()


def test_torn_final_append_does_not_halt(tmp_path) -> None:
    opened, cfg, genesis, _ = _open_node(tmp_path)
    opened.produce_block(1_700_000_001)
    opened.produce_block(1_700_000_002)
    opened.store.close()
    with open(tmp_path / "data" / "state.log", "ab") as handle:
        handle.write(b"deadbeef {\"height\": 3")
    again = _reopen(tmp_path, cfg, genesis)
    assert again.halted == ""
    assert again.status()["height"] == 2
    again.produce_block(1_700_000_003)
    again.store.close()
    third = _reopen(tmp_path, cfg, genesis)
    assert third.halted == ""
    assert third.status()["height"] == 3
    third.store.close()


def test_trim_runs_once_per_open_store(tmp_path, monkeypatch) -> None:
    store = _store(tmp_path)
    store.save_state(0, {})
    store.save_commit(_block(1), {"a": b"1"})
    store.close()
    reopened = _store(tmp_path)
    reopened.load_state()
    calls: list[int] = []
    original = reopened._trim_log
    monkeypatch.setattr(reopened, "_trim_log", lambda: calls.append(1) or original())
    reopened.save_commit(_block(2), {"a": b"2"})
    reopened.save_commit(_block(3), {"a": b"3"})
    assert calls == [1]
    reopened.close()


def test_uncommitted_log_line_is_not_replayed_later(tmp_path) -> None:
    opened, cfg, genesis, _ = _open_node(tmp_path)
    opened.produce_block(1_700_000_001)
    opened.produce_block(1_700_000_002)
    opened.store.close()
    (tmp_path / "data" / "blocks" / f"{2:020d}.json").unlink()
    again = _reopen(tmp_path, cfg, genesis)
    assert again.halted == ""
    assert again.status()["height"] == 1
    again.produce_block(1_700_000_003)
    root = again.status()["state_root"]
    again.store.close()
    third = _reopen(tmp_path, cfg, genesis)
    assert third.halted == ""
    assert third.status()["height"] == 2
    assert third.status()["state_root"] == root
    third.store.close()


def test_commit_storage_error_halts_and_refuses_retry(tmp_path, monkeypatch) -> None:
    opened, cfg, _, _ = _open_node(tmp_path)
    opened.finalize_txs([], 1, 1_700_000_001, cfg.proposer)

    def fail_commit(*_args, **_kwargs):
        raise ValueError("corrupt block file")

    monkeypatch.setattr(opened.store, "save_commit", fail_commit)
    with pytest.raises(ValueError, match="corrupt block file"):
        opened.commit_block()
    assert "storage failure" in opened.halted
    with pytest.raises(ledger.InvariantError, match="node is halted"):
        opened.commit_block()
    opened.store.close()


def _directory_bytes(root: Path) -> dict[str, bytes]:
    return {
        str(path.relative_to(root)): path.read_bytes()
        for path in sorted(root.rglob("*"))
        if path.is_file()
    }


def test_halted_node_health_and_write_refusal(tmp_path) -> None:
    opened, cfg, genesis, funder = _open_node(tmp_path)
    opened.produce_block(1_700_000_001)
    _compact_file_store(opened)
    opened.store.close()
    _tamper_file_state(tmp_path)
    halted = _reopen(tmp_path, cfg, genesis)
    assert halted.halted
    before = _directory_bytes(tmp_path / "data")
    client = TestClient(create_app(halted, ApiConfig(devnet=True)))
    health = client.get("/v1/health")
    assert health.status_code == 503
    assert health.json()["status"] == "halted"
    now = 1_700_000_000
    raw_tx = types.Tx(
        version=1, network=NETWORK, chain=genesis.chain, tx_type=types.TX_TRANSFER,
        signer=funder.address, nonce=0, created_at=now, expires_at=now + 3600,
        fee_asset="arce:devnet", max_fee=10_000,
        payload={"asset": "arce:devnet", "to": funder.address, "amount": 1},
    )
    raw_tx.sign(funder)
    with pytest.raises(ledger.InvariantError):
        halted.submit_tx(cbor.encode(raw_tx.to_cbor()))
    with pytest.raises(ledger.InvariantError):
        halted.produce_block(1_700_000_002)
    assert _directory_bytes(tmp_path / "data") == before
    halted.store.close()


def test_genesis_refuses_existing_chain(tmp_path) -> None:
    cfg, genesis, funder = _config_keys()
    data = tmp_path / "data"
    store = node.FileStore(data)
    state = ledger.new_genesis(genesis)
    store.save_state(0, state.snapshot())
    for height in range(1, 6):
        store.save_commit(
            ledger.Block(
                height=height, time=1_700_000_000 + height, proposer="p",
                prev_root="", state_root=f"{height:064x}", tx_root="",
            ),
            {"test/key": bytes([height])},
        )
    store.close()
    log = data / "state.log"
    lines = log.read_bytes().splitlines()
    _, _, body = lines[0].partition(b" ")
    lines[0] = b"0" * 64 + b" " + body
    log.write_bytes(b"\n".join(lines) + b"\n")
    before = _directory_bytes(data)
    reopened = node.FileStore(data)
    with pytest.raises(ledger.InvariantError) as caught:
        node.Node.open(cfg, genesis, reopened)
    assert "block 5" in str(caught.value)
    assert _directory_bytes(data) == before
    reopened.close()
