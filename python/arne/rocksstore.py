"""RocksDB store for the Python node.

Uses the same key schema as internal/storage: ``b`` + 8-byte big-endian height
for blocks, ``meta/last`` for the latest height, one ``k/<key>`` entry per state
key with ``meta/state_height``, and ``meta/schema`` for the schema version.
Schema 1 kept the whole state in ``state/current``; opening such a store splits
it. Block records are a SHA-256 checksum followed by canonical JSON, so
corruption is detected on read; damaged state entries show up as a state root
that differs from the last block's.
"""

from __future__ import annotations

import base64
import hashlib
import json
from pathlib import Path

from rocksdict import Options, Rdict, WriteBatch, WriteOptions

from . import ledger
from .node import SCHEMA_VERSION

KEY_LAST = b"meta/last"
KEY_STATE = b"state/current"  # schema 1 only
KEY_STATE_HEIGHT = b"meta/state_height"
KEY_SCHEMA = b"meta/schema"
STATE_PREFIX = b"k/"
STATE_END = b"k0"  # first key after the k/ range


def _checksum(payload: bytes) -> bytes:
    return hashlib.sha256(payload).digest()


def _encode(payload: dict) -> bytes:
    body = json.dumps(payload, sort_keys=True, separators=(",", ":")).encode()
    return _checksum(body) + body


def _decode(data: bytes) -> dict:
    if len(data) < 32 or _checksum(data[32:]) != data[:32]:
        raise ledger.InvariantError("storage: corrupt record")
    return json.loads(data[32:])


def block_key(height: int) -> bytes:
    return b"b" + height.to_bytes(8, "big")


class RocksStore:
    """Atomic RocksDB store. A commit writes block, height, and state together."""

    def __init__(self, directory: str | Path) -> None:
        path = Path(directory)
        path.mkdir(parents=True, exist_ok=True)
        options = Options()
        options.create_if_missing(True)
        self.db = Rdict(str(path), options)
        self._sync = WriteOptions()
        self._sync.sync = True
        self._open_schema()

    def _open_schema(self) -> None:
        raw = self.db.get(KEY_SCHEMA)
        version = int(raw) if raw is not None else 0
        if version > SCHEMA_VERSION:
            raise ledger.InvariantError(
                f"storage schema {version} is newer than this binary ({SCHEMA_VERSION})"
            )
        if raw is None:
            self.db.put(KEY_SCHEMA, str(SCHEMA_VERSION).encode(), write_opt=self._sync)
        elif version == 1:
            self._split_state()

    def _split_state(self) -> None:
        """Schema 1 -> 2: expand the one state record into per-key entries."""
        batch = WriteBatch()
        raw = self.db.get(KEY_STATE)
        if raw is not None:
            record = _decode(raw)
            for key, value in record["state"].items():
                batch.put(STATE_PREFIX + key.encode(), base64.b64decode(value))
            batch.put(KEY_STATE_HEIGHT, json.dumps(record["height"]).encode())
            batch.delete(KEY_STATE)
        batch.put(KEY_SCHEMA, str(SCHEMA_VERSION).encode())
        self.db.write(batch, self._sync)

    def schema_version(self) -> int:
        raw = self.db.get(KEY_SCHEMA)
        return int(raw) if raw is not None else 0

    def _block_record(self, block: ledger.Block) -> dict:
        return {
            "height": block.height, "time": block.time, "proposer": block.proposer,
            "prev_root": block.prev_root, "state_root": block.state_root,
            "tx_root": block.tx_root, "tx_hashes": block.tx_hashes,
            "receipts": [r.to_dict() for r in block.receipts],
        }

    @staticmethod
    def _put_changes(batch: WriteBatch, height: int, changes: dict[str, bytes | None]) -> None:
        for key, value in changes.items():
            if value is None:
                batch.delete(STATE_PREFIX + key.encode())
            else:
                batch.put(STATE_PREFIX + key.encode(), bytes(value))
        batch.put(KEY_STATE_HEIGHT, json.dumps(height).encode())

    def _put_block(self, batch: WriteBatch, block: ledger.Block) -> None:
        batch.put(block_key(block.height), _encode(self._block_record(block)))

    def save_block(self, block: ledger.Block) -> None:
        batch = WriteBatch()
        self._put_block(batch, block)
        batch.put(KEY_LAST, json.dumps(block.height).encode())
        self.db.write(batch, self._sync)

    def save_state(self, height: int, snapshot: dict[str, bytes]) -> None:
        """Replace the whole state in one batch."""
        batch = WriteBatch()
        batch.delete_range(STATE_PREFIX, STATE_END)
        self._put_changes(batch, height, dict(snapshot))
        self.db.write(batch, self._sync)

    def save_commit(self, block: ledger.Block, changes: dict[str, bytes | None]) -> None:
        """Write the block, last height, and the state keys the block changed
        in one batch."""
        batch = WriteBatch()
        self._put_block(batch, block)
        batch.put(KEY_LAST, json.dumps(block.height).encode())
        self._put_changes(batch, block.height, changes)
        self.db.write(batch, self._sync)

    def block(self, height: int) -> ledger.Block | None:
        raw = self.db.get(block_key(height))
        if raw is None:
            return None
        record = _decode(raw)
        return ledger.Block(
            height=record["height"], time=record["time"], proposer=record["proposer"],
            prev_root=record["prev_root"], state_root=record["state_root"],
            tx_root=record["tx_root"], tx_hashes=record["tx_hashes"],
            receipts=[
                ledger.Receipt(
                    hash=r["hash"], height=r["height"], success=r["success"],
                    fee=r.get("fee", 0), fee_asset=r.get("fee_asset", ""),
                    code=r.get("code", ""), error=r.get("error", ""),
                    events=r.get("events", []),
                )
                for r in record["receipts"]
            ],
        )

    def last_block(self) -> ledger.Block | None:
        raw = self.db.get(KEY_LAST)
        return self.block(json.loads(raw)) if raw is not None else None

    def load_state(self) -> tuple[dict[str, bytes], int] | None:
        raw = self.db.get(KEY_STATE_HEIGHT)
        if raw is None:
            return None
        state: dict[str, bytes] = {}
        it = self.db.iter()
        it.seek(STATE_PREFIX)
        while it.valid() and it.key().startswith(STATE_PREFIX):
            state[it.key()[len(STATE_PREFIX):].decode()] = bytes(it.value())
            it.next()
        return state, json.loads(raw)

    def close(self) -> None:
        self.db.close()
