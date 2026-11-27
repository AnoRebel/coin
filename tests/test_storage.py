"""On-disk schema versioning and migrations for the Python FileStore."""

from __future__ import annotations

import json

import pytest
from arne import ledger, node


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
