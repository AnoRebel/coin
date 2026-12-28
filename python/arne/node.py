"""Node service: mempool, block production, events, faucet, and persistence.

Mirrors internal/node and internal/storage. The Go node is canonical; this is the
Python parity implementation and must produce the same state roots for the same
transactions (verified by tests/test_vectors.py).
"""

from __future__ import annotations

import bisect
import contextlib
import fcntl
import hashlib
import json
import os
import threading
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from pathlib import Path
from queue import Full, Queue
from typing import Any, Protocol

from . import cbor, ledger, types
from . import webhook as webhook_codec
from .address import decode_address
from .keys import KeyPair

PROTOCOL_VERSION = "arne/1"
MEMPOOL_LIMIT = 10_000
SCHEMA_VERSION = 2
# version -> (name, up, down). Step 1 only records the on-disk version; the
# existing block and state files already use the v1 layout.
_MIGRATIONS: dict[int, tuple[str, Callable[[], None], Callable[[], None]]] = {
    1: ("baseline-version-marker", lambda: None, lambda: None),
    # Version 2 persists a block's changed keys instead of the whole state. A
    # schema 1 snapshot is already a valid version 2 store with an empty log.
    2: ("per-block-state-changes", lambda: None, lambda: None),
}

# FileStore folds state.log into a new snapshot after this many blocks.
LOG_COMPACT_EVERY = 256


def _apply_changes(state: dict[str, bytes], changes: dict[str, bytes | None]) -> None:
    for key, value in changes.items():
        if value is None:
            state.pop(key, None)
        else:
            state[key] = bytes(value)


def read_schema_version(directory: str | Path) -> int:
    """Return the stored schema version without opening or migrating the store."""
    path = Path(directory) / "schema.json"
    return int(json.loads(path.read_text())["version"]) if path.exists() else 0


class ConsensusError(Exception):
    """A consensus engine owns block production on this node."""


@dataclass
class Config:
    network: str
    chain: str
    params: ledger.Params
    proposer: str
    max_block_txs: int = 500
    faucet: KeyPair | None = None
    faucet_amount: int = 100 * 100_000_000  # 100 ARCE
    devnet: bool = False
    webhooks: list[str] = field(default_factory=list)
    webhook_seed: bytes | None = None


@dataclass
class Event:
    type: str
    height: int
    time: int
    hash: str
    tx_hashes: list[str] = field(default_factory=list)
    receipt: dict[str, Any] | None = None
    index: int = 0

    @property
    def stream(self) -> str:
        if self.type == "transaction":
            return "transactions"
        if self.type == "message":
            return "messages"
        return "blocks"

    def to_dict(self) -> dict:
        out: dict[str, Any] = {
            "type": self.type, "height": self.height, "time": self.time,
            "hash": self.hash, "tx_hashes": list(self.tx_hashes),
        }
        if self.receipt is not None:
            out["receipt"] = self.receipt
        if self.index:
            out["index"] = self.index
        return out


class Store(Protocol):
    def save_block(self, block: ledger.Block) -> None: ...
    def block(self, height: int) -> ledger.Block | None: ...
    def last_block(self) -> ledger.Block | None: ...
    def save_state(self, height: int, snapshot: dict[str, bytes]) -> None: ...
    def save_commit(self, block: ledger.Block, changes: dict[str, bytes | None]) -> None: ...
    def load_state(self) -> tuple[dict[str, bytes], int] | None: ...
    def close(self) -> None: ...


def _checksum(payload: bytes) -> bytes:
    return hashlib.sha256(payload).digest()


class MemoryStore:
    def __init__(self) -> None:
        self.blocks: dict[int, ledger.Block] = {}
        self.state: dict[str, bytes] | None = None
        self.height = 0

    def save_block(self, block: ledger.Block) -> None:
        self.blocks[block.height] = block

    def block(self, height: int) -> ledger.Block | None:
        return self.blocks.get(height)

    def last_block(self) -> ledger.Block | None:
        return self.blocks[max(self.blocks)] if self.blocks else None

    def save_state(self, height: int, snapshot: dict[str, bytes]) -> None:
        self.state = {k: bytes(v) for k, v in snapshot.items()}
        self.height = height

    def save_commit(self, block: ledger.Block, changes: dict[str, bytes | None]) -> None:
        self.blocks[block.height] = block
        if self.state is None:
            self.state = {}
        _apply_changes(self.state, changes)
        self.height = block.height

    def load_state(self) -> tuple[dict[str, bytes], int] | None:
        if self.state is None:
            return None
        return dict(self.state), self.height

    def close(self) -> None:
        return None


class FileStore:
    """Atomic file-backed store for single-node deployments.

    The directory is locked exclusively for the life of the store, so two
    processes cannot interleave writes and silently fork the chain.

    State is a snapshot (``state.json``) plus ``state.log``, one checksummed
    line of changed keys per block. The block file is the commit point: log
    lines newer than the last block are ignored, so a crash between the two
    never leaves state ahead of the chain. Every LOG_COMPACT_EVERY blocks the
    log is folded into a fresh snapshot.

    shortcut: one JSON file per block instead of an embedded KV engine;
    upgrade to RocksDB or Postgres when block volume or concurrent writers
    matter.
    """

    def __init__(self, directory: str | Path, *, auto_migrate: bool = True) -> None:
        self.root = Path(directory)
        (self.root / "blocks").mkdir(parents=True, exist_ok=True)
        self._lock_fd: int | None = self._lock()
        self._log_trimmed = False
        try:
            # Refuse a store written by a newer binary before reading it.
            if auto_migrate:
                self.migrate()
        except BaseException:
            self.close()
            raise

    def _lock(self) -> int:
        """Take an exclusive, non-blocking lock on the data directory."""
        fd = os.open(self.root / "LOCK", os.O_CREAT | os.O_RDWR | os.O_CLOEXEC, 0o600)
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except OSError as exc:
            os.close(fd)
            raise ledger.InvariantError(
                f"storage: {self.root} is in use by another process"
            ) from exc
        return fd

    def schema_version(self) -> int:
        return read_schema_version(self.root)

    def _write_schema(self, version: int) -> None:
        self._write(
            self.root / "schema.json",
            json.dumps({"version": version}, sort_keys=True, separators=(",", ":")).encode(),
        )

    def migrate(self, target: int = SCHEMA_VERSION) -> None:
        """Move one version step at a time; rerunning at the target is a no-op."""
        if not 0 <= target <= SCHEMA_VERSION:
            raise ValueError(f"unsupported schema target {target}")
        current = self.schema_version()
        if current > SCHEMA_VERSION:
            raise ledger.InvariantError(
                f"storage schema {current} is newer than this binary ({SCHEMA_VERSION})"
            )
        if current == target:
            return
        steps = range(current + 1, target + 1) if current < target else range(current, target, -1)
        for version in steps:
            if version not in _MIGRATIONS:
                raise ValueError(f"missing schema migration {version}")
            _, up, down = _MIGRATIONS[version]
            if version == 2 and current > target:
                down = self._fold_log
            up() if current < target else down()
            self._write_schema(version if current < target else version - 1)

    def _write(self, path: Path, payload: bytes) -> None:
        tmp = path.with_suffix(path.suffix + ".tmp")
        with open(tmp, "wb") as handle:
            handle.write(payload)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(tmp, path)
        # The rename itself must reach disk, or a crash can lose the new file.
        dir_fd = os.open(path.parent, os.O_RDONLY | os.O_CLOEXEC)
        try:
            os.fsync(dir_fd)
        finally:
            os.close(dir_fd)

    def save_block(self, block: ledger.Block) -> None:
        payload = json.dumps(block.to_record(), sort_keys=True, separators=(",", ":")).encode()
        self._write(self.root / "blocks" / f"{block.height:020d}.json", payload)

    def block(self, height: int) -> ledger.Block | None:
        path = self.root / "blocks" / f"{height:020d}.json"
        if not path.exists():
            return None
        return ledger.Block.from_record(json.loads(path.read_text()))

    def last_block(self) -> ledger.Block | None:
        files = sorted((self.root / "blocks").glob("*.json"))
        return self.block(int(files[-1].stem)) if files else None

    def save_state(self, height: int, snapshot: dict[str, bytes]) -> None:
        """Replace the whole state: a fresh snapshot and an empty log."""
        body = json.dumps(
            {"height": height, "state": {k: v.hex() for k, v in snapshot.items()}},
            sort_keys=True, separators=(",", ":"),
        ).encode()
        self._write(self.root / "state.json", _checksum(body) + body)
        self._write(self.root / "state.log", b"")
        self._log_lines = 0
        self._log_trimmed = True

    def _trim_log(self) -> int:
        """Drop torn or uncommitted trailing log lines before appending a new
        commit, so a crash tail cannot swallow the next block. Returns the
        number of lines kept."""
        path = self.root / "state.log"
        if not path.exists():
            return 0
        last = self.last_block()
        committed = last.height if last is not None else 0
        raw = path.read_bytes()
        kept: list[bytes] = []
        for line in raw.split(b"\n"):
            if not line:
                continue
            digest, sep, body = line.partition(b" ")
            if not sep or _checksum(body).hex().encode() != digest:
                break
            try:
                record = json.loads(body)
            except (ValueError, TypeError):
                break
            height = record.get("height") if isinstance(record, dict) else None
            if not isinstance(height, int) or height > committed:
                break
            kept.append(line)
        good = b"".join(line + b"\n" for line in kept)
        if good != raw:
            self._write(path, good)
        return len(kept)

    def save_commit(self, block: ledger.Block, changes: dict[str, bytes | None]) -> None:
        """Append the block's changed keys, then write the block, which commits
        both. Every LOG_COMPACT_EVERY blocks the log becomes a new snapshot."""
        if not self._log_trimmed:
            self._log_lines = self._trim_log()
            self._log_trimmed = True
        body = json.dumps(
            {"height": block.height,
             "changes": {k: (v.hex() if v is not None else None) for k, v in changes.items()}},
            sort_keys=True, separators=(",", ":"),
        ).encode()
        line = (_checksum(body).hex() + " ").encode() + body + b"\n"
        with open(self.root / "state.log", "ab") as handle:
            handle.write(line)
            handle.flush()
            os.fsync(handle.fileno())
        self.save_block(block)
        self._log_lines += 1
        if self._log_lines >= LOG_COMPACT_EVERY:
            loaded = self.load_state()
            if loaded is not None:
                self.save_state(loaded[1], loaded[0])

    def _read_log(self) -> list[tuple[int, dict[str, bytes | None]]]:
        path = self.root / "state.log"
        if not path.exists():
            return []
        records = []
        for raw in path.read_bytes().split(b"\n"):
            if not raw:
                continue
            digest, _, body = raw.partition(b" ")
            if _checksum(body).hex().encode() != digest:
                break  # a torn final append from a crash
            record = json.loads(body)
            records.append((
                record["height"],
                {k: (bytes.fromhex(v) if v is not None else None) for k, v in record["changes"].items()},
            ))
        return records

    def load_state(self) -> tuple[dict[str, bytes], int] | None:
        path = self.root / "state.json"
        if not path.exists():
            return None
        data = path.read_bytes()
        if len(data) < 32 or _checksum(data[32:]) != data[:32]:
            raise ledger.InvariantError("storage: corrupt state record")
        record = json.loads(data[32:])
        state = {k: bytes.fromhex(v) for k, v in record["state"].items()}
        height = record["height"]
        last = self.last_block()
        committed = last.height if last is not None else height
        records = self._read_log()
        self._log_lines = len(records)
        for record_height, changes in records:
            # Skip what the snapshot already holds and anything whose block
            # was never written.
            if height < record_height <= committed:
                _apply_changes(state, changes)
                height = record_height
        return state, height

    def _fold_log(self) -> None:
        """Schema 2 -> 1: fold the log into the snapshot."""
        loaded = self.load_state()
        if loaded is not None:
            body = json.dumps(
                {"height": loaded[1], "state": {k: v.hex() for k, v in loaded[0].items()}},
                sort_keys=True, separators=(",", ":"),
            ).encode()
            self._write(self.root / "state.json", _checksum(body) + body)
        (self.root / "state.log").unlink(missing_ok=True)

    def close(self) -> None:
        if self._lock_fd is not None:
            os.close(self._lock_fd)
            self._lock_fd = None


class Node:
    def __init__(self, cfg: Config, store: Store, state: ledger.State) -> None:
        self._lock = threading.RLock()
        self.cfg = cfg
        self.store = store
        self.state = state
        self.mempool: dict[str, types.Tx] = {}
        self.receipts: dict[str, ledger.Receipt] = {}
        self.blocks: dict[int, ledger.Block] = {}
        # Per address, the (height, index) of every retained transaction that
        # involves it, oldest first. Rebuilt from blocks on start.
        self.accounts: dict[str, list[tuple[int, int]]] = {}
        self._subscribers: list[Queue[Event]] = []
        self.halted = ""
        self._pending: ledger.Block | None = None
        # When consensus owns the mempool, submit forwards an admitted
        # transaction there instead of keeping it here (see arne.abci).
        self.submit: Callable[[bytes], None] | None = None
        # Set when an external engine owns block production.
        self.consensus = False
        # One range proof check at a time outside the lock.
        self._proof_slot = threading.Lock()
        self.webhook_dispatcher: webhook_codec.Dispatcher | None = None
        if cfg.webhooks:
            if cfg.webhook_seed is None:
                raise ValueError("webhooks require a 32-byte signing seed")
            self.webhook_dispatcher = webhook_codec.Dispatcher(webhook_codec.Config(
                endpoints=cfg.webhooks, signer=webhook_codec.Signer(cfg.webhook_seed),
            ))
            self.webhook_dispatcher.start()
        self._load_blocks()

    @classmethod
    def open(cls, cfg: Config, genesis: ledger.Genesis, store: Store) -> Node:
        loaded = store.load_state()
        if loaded and loaded[1] > 0:
            snapshot, height = loaded
            state = ledger.State.from_snapshot(cfg.network, cfg.chain, cfg.params, snapshot)
            node = cls(cfg, store, state)
            node._check_stored_root(height)
            return node
        last = store.last_block()
        if last is not None:
            raise ledger.InvariantError(
                f"refusing to initialize genesis: last stored block {last.height} "
                f"(root {last.state_root})"
            )
        state = ledger.new_genesis(genesis)
        store.save_state(0, state.snapshot())
        state.clear_changes()
        return cls(cfg, store, state)

    def _check_stored_root(self, height: int) -> None:
        """Halt when the persisted last block does not match the loaded state."""
        try:
            last = self.store.last_block()
        except Exception as exc:  # noqa: BLE001 - a storage failure halts the node
            self.halted = f"storage failure: {exc}"
            return
        if last is None:
            self.halted = (
                f"state-root divergence: state height {height} has no stored block"
            )
            return
        root = self.state.root()
        if last.height != height or last.state_root != root.hex():
            self.halted = (
                f"state-root divergence: block {last.height} root {last.state_root}, "
                f"state {height} root {root.hex()}"
            )

    def _keep_receipt(self, tx_hash: str, receipt: ledger.Receipt) -> None:
        """Index a receipt by hash. A proposer can put an executed transaction in a
        later block, where it fails on its used nonce; that failure must not hide
        the payment that was made, or the charged failure."""
        old = self.receipts.get(tx_hash)
        if old is None or receipt.success or receipt.fee or not (old.success or old.fee):
            self.receipts[tx_hash] = receipt

    def _load_blocks(self) -> None:
        for height in range(1, self.state.height() + 1):
            block = self.store.block(height)
            if block is None:
                continue
            self.blocks[height] = block
            for index, tx_hash in enumerate(block.tx_hashes):
                if index < len(block.receipts):
                    self._keep_receipt(tx_hash, block.receipts[index])
            self._index_block(block)

    # --- queries ---

    def view(self, fn: Callable[[ledger.State], Any]) -> Any:
        """Run fn while holding the node lock, so every value read inside
        comes from one committed state. fn must not call another Node method,
        write a response, or do heavy cryptography."""
        with self._lock:
            return fn(self.state)

    def status(self) -> dict:
        with self._lock:
            return {
                "network": self.cfg.network, "chain": self.cfg.chain,
                "height": self.state.height(), "state_root": self.state.root().hex(),
                "time": self.state.block_time(), "mempool": len(self.mempool),
                "halted": self.halted, "devnet": self.cfg.devnet,
                "protocol_version": PROTOCOL_VERSION,
                "signature_suites": self.state.signature_suites(),
            }

    def block(self, height: int) -> ledger.Block | None:
        with self._lock:
            return self.blocks.get(height)

    def blocks_page(self, limit: int = 50, before: int = 0) -> list[ledger.Block]:
        with self._lock:
            heights = sorted(
                (h for h in self.blocks if before == 0 or h < before), reverse=True
            )
            if limit <= 0:
                limit = len(heights)
            return [self.blocks[h] for h in heights[:limit]]

    def init_validators(self, keys: list[tuple[bytes, int]]) -> None:
        """Record the genesis validator set from InitChain and persist it
        before the first block (mirrors Node.InitValidators in Go)."""
        with self._lock:
            self.state.set_genesis_validators(keys)
            self.store.save_state(0, self.state.snapshot())
            self.state.clear_changes()

    def receipt(self, tx_hash: str) -> ledger.Receipt | None:
        with self._lock:
            return self.receipts.get(tx_hash)

    def transfer_memo(self, ref: str) -> tuple[str, bytes]:
        """The memo a transfer or batch item carried: plain text or sealed bytes.
        Both are empty if it had none or its block was pruned."""
        tx_hash, batch, item = ref.partition(":")
        with self._lock:
            receipt = self.receipts.get(tx_hash)
            block = self.blocks.get(receipt.height) if receipt else None
        if block is None or tx_hash not in block.tx_hashes:
            return "", b""
        try:
            index = block.tx_hashes.index(tx_hash)
            payload = types.Tx.from_cbor(cbor.decode_map(block.txs[index])).payload
            if batch:
                payload = payload["items"][int(item)]
        except (LookupError, TypeError, ValueError):
            return "", b""
        return payload.get("memo", ""), payload.get("memo_enc", b"")

    def _index_block(self, block: ledger.Block) -> None:
        """Add a block to the per-account history. An account is involved when
        it signed the transaction (failed ones emit no events but pay a fee) or
        when an event attribute names it."""
        for index, _ in enumerate(block.tx_hashes):
            involved = [_signer_of(block, index)]
            if index < len(block.receipts):
                for event in block.receipts[index].events or []:
                    attrs = event.get("attrs") or {}
                    involved.extend(attrs[key] for key in sorted(attrs))
            seen: set[str] = set()
            for addr in involved:
                if not addr or addr in seen or not _is_address(addr):
                    continue
                seen.add(addr)
                self.accounts.setdefault(addr, []).append((block.height, index))

    def account_txs(
        self, address: str, limit: int = 50, cursor: tuple[int, int] | None = None
    ) -> tuple[list[dict], tuple[int, int] | None]:
        """An account's transactions newest first, as receipt dicts with index,
        time, and signer. cursor is the (height, index) of the last entry
        already returned; the second value is the next cursor, or None."""
        with self._lock:
            refs = self.accounts.get(address, [])
            end = len(refs) if cursor is None else bisect.bisect_left(refs, cursor)
            out: list[dict] = []
            i = end - 1
            while i >= 0 and len(out) < limit:
                height, index = refs[i]
                i -= 1
                block = self.blocks.get(height)
                if block is None or index >= len(block.receipts):
                    continue
                entry = block.receipts[index].to_dict()
                entry.update(index=index, time=block.time)
                signer = _signer_of(block, index)
                if signer:
                    entry["signer"] = signer
                out.append(entry)
            if i < 0 or not out:
                return out, None
            return out, refs[i + 1]

    def proof(self, key: str):
        with self._lock:
            return self.state.tree.prove(key)

    # --- writes ---

    def submit_tx(self, raw: bytes) -> str:
        try:
            tx = types.Tx.from_cbor(cbor.decode_map(raw))
            tx_hash = tx.hash()
            tx.validate()
        except (cbor.CBORError, types.ValidationError, types.SignatureError) as exc:
            raise ledger.LedgerError(ledger.INVALID_SCHEMA, f"decode: {exc}") from exc
        with self._proof_slot:
            self._warm_proofs(tx)
        with self._lock:
            if self.halted:
                raise ledger.InvariantError(f"node is halted: {self.halted}")
            if tx_hash in self.mempool:
                return tx_hash
            now = int(time.time())
            self.state.check_tx(tx, now)
            for other_hash, other in list(self.mempool.items()):
                if other.signer == tx.signer and other.nonce == tx.nonce:
                    if other.priority_fee >= tx.priority_fee:
                        raise ledger.LedgerError(ledger.MEMPOOL_CONFLICT,
                                                 "pending transaction at this nonce has equal or higher priority fee")
                    del self.mempool[other_hash]
            if self.submit is None:
                if len(self.mempool) >= MEMPOOL_LIMIT:
                    raise ledger.LedgerError(ledger.LIMIT_EXCEEDED, "mempool full")
                self.mempool[tx_hash] = tx
                return tx_hash
        # Outside the lock: consensus calls back into check_tx on this node.
        self.submit(raw)
        return tx_hash

    def _warm_proofs(self, tx: types.Tx) -> None:
        """Verify a shielded transaction's range proofs before the node lock is taken.

        The slow part then never holds up consensus; the results are remembered
        and used again under the lock. Raises for a transaction that is not worth
        checking.
        """
        if tx.tx_type not in types.SHIELDED_TYPES:
            return
        try:
            tx.validate()
            tx.verify()
        except (types.ValidationError, types.SignatureError):
            return  # the ledger names the problem before it looks at a proof
        self._precheck(tx)
        ledger.warm_proofs(tx)

    def _precheck(self, tx: types.Tx) -> None:
        with self._lock:
            self.state.precheck_shielded(tx, int(time.time()))

    def simulate(self, raw: bytes) -> ledger.Receipt:
        try:
            tx = types.Tx.from_cbor(cbor.decode_map(raw))
        except (cbor.CBORError, types.ValidationError) as exc:
            raise ledger.LedgerError(ledger.INVALID_SCHEMA, f"decode: {exc}") from exc
        # A failed precheck is left for the simulation to report as a receipt.
        with contextlib.suppress(ledger.LedgerError), self._proof_slot:
            self._warm_proofs(tx)
        with self._lock:
            return self.state.simulate_tx(tx, int(time.time()), self.state.height() + 1)

    # --- ABCI app surface (mirrors internal/node) ---

    def decode_tx(self, raw: bytes) -> types.Tx:
        try:
            tx = types.Tx.from_cbor(cbor.decode_map(raw))
        except (cbor.CBORError, types.ValidationError) as exc:
            raise ledger.LedgerError(ledger.INVALID_SCHEMA, f"decode: {exc}") from exc
        if tx.network != self.cfg.network or tx.chain != self.cfg.chain:
            raise ledger.LedgerError(
                ledger.WRONG_NETWORK,
                f"expected {self.cfg.network}/{self.cfg.chain}",
            )
        return tx

    def check_raw(self, raw: bytes, recheck: bool = False) -> None:
        """The mempool check. A recheck runs after every block for every pending
        transaction, while the next block waits, so a shielded one gets only the
        cheap checks then: it passed the others before, and building and executing a
        block repeats them all. The Go bridge limits how many arrive."""
        tx = self.decode_tx(raw)
        if recheck and tx.tx_type in types.SHIELDED_TYPES:
            self._precheck(tx)
            return
        self._warm_proofs(tx)
        with self._lock:
            if self.halted:
                raise ledger.InvariantError(f"node is halted: {self.halted}")
            self.state.check_tx(tx, int(time.time()))

    def replays(self, txs: list[types.Tx]) -> bool:
        """Whether a proposed block reuses a nonce, of an executed transaction or
        within the block. An honest proposer never does. The repeat would fail
        without a fee and could pass for the outcome of the original."""
        with self._lock:
            following: dict[str, int] = {}
            for tx in txs:
                if tx.nonce < following.get(tx.signer, self.state.nonce(tx.signer)):
                    return True
                following[tx.signer] = tx.nonce + 1
            return False

    def prepare_txs(
        self, raws: list[bytes], max_txs: int = 500, max_bytes: int = 0
    ) -> list[bytes]:
        with self._lock:
            if self.halted or not raws:
                return []
            decoded: list[types.Tx] = []
            by_hash: dict[str, bytes] = {}
            for raw in raws:
                try:
                    tx = self.decode_tx(raw)
                except ledger.LedgerError:
                    continue
                decoded.append(tx)
                by_hash[tx.hash()] = raw
            ordered = ledger.order_txs(decoded)
            expected: dict[str, int] = {}

            def next_nonce(signer: str) -> int:
                if signer not in expected:
                    expected[signer] = self.state.nonce(signer)
                return expected[signer]

            now = int(time.time())
            height = self.state.height() + 1
            out: list[bytes] = []
            size = outputs = inputs = 0
            # Plan on top of the transactions already chosen, then undo it.
            self.state.begin()
            try:
                for tx in ordered:
                    if len(out) >= max_txs:
                        break
                    if tx.nonce != next_nonce(tx.signer):
                        continue
                    raw = by_hash[tx.hash()]
                    if max_bytes > 0 and size + len(raw) > max_bytes:
                        continue
                    proofs = types.shielded_outputs(tx.tx_type, tx.payload)
                    spends = types.shielded_inputs(tx.tx_type, tx.payload)
                    if (
                        outputs + proofs > types.MAX_BLOCK_SHIELDED_OUTPUTS
                        or inputs + spends > types.MAX_BLOCK_SHIELDED_INPUTS
                    ):
                        continue
                    # Skip a note that an earlier transaction spends before
                    # checking proofs.
                    if tx.tx_type in types.SHIELDED_TYPES:
                        try:
                            self.state.precheck_shielded(tx, now)
                        except ledger.LedgerError:
                            continue
                    if not self.state.try_tx(tx, now, height):
                        continue
                    outputs += proofs
                    inputs += spends
                    out.append(raw)
                    size += len(raw)
                    expected[tx.signer] = tx.nonce + 1
            finally:
                self.state.rollback()
            return out

    def finalize_txs(
        self, raws: list[bytes], height: int, now: int, proposer: str
    ) -> tuple[ledger.Block, list[ledger.Receipt]]:
        with self._lock:
            if self.halted:
                raise ledger.InvariantError(f"node is halted: {self.halted}")
            txs = [self.decode_tx(raw) for raw in raws]
            try:
                block, receipts = ledger.apply_ordered_block(
                    self.state, txs, now, height, proposer
                )
            except (ledger.ConservationError, ledger.InvariantError) as exc:
                self.halted = str(exc)
                raise
            self._pending = block
            return block, receipts

    def commit_block(self) -> None:
        with self._lock:
            if self.halted:
                raise ledger.InvariantError(f"node is halted: {self.halted}")
            block = self._pending
            if block is None:
                return
            try:
                self.store.save_commit(block, self.state.changes())
                self.state.clear_changes()
            except Exception as exc:
                self.halted = f"storage failure: {exc}"
                raise
            self.blocks[block.height] = block
            for index, tx_hash in enumerate(block.tx_hashes):
                if index < len(block.receipts):
                    self._keep_receipt(tx_hash, block.receipts[index])
            self._index_block(block)
            self._pending = None
            self._publish(block, block.receipts)

    def produce_block(self, now: int | None = None) -> ledger.Block:
        if self.consensus:
            raise ConsensusError("consensus produces blocks on this node")
        with self._lock:
            if self.halted:
                raise ledger.InvariantError(f"node is halted: {self.halted}")
            # Never back, even if the clock is: clients rely on a transaction being dead
            # once a block is past its expiry.
            now = max(int(time.time()) if now is None else now, self.state.block_time())
            selected = self._select_txs(now)
            try:
                block, receipts = ledger.apply_block(
                    self.state, selected, now, self.state.height() + 1, self.cfg.proposer
                )
            except (ledger.ConservationError, ledger.InvariantError) as exc:
                self.halted = str(exc)
                raise
            # Drop what the block settled or made unusable: anything with a
            # receipt, a nonce that is now used, or an expired transaction.
            done = {r.hash for r in receipts}
            self.mempool = {
                h: tx for h, tx in self.mempool.items()
                if h not in done
                and not (tx.expires_at and now > tx.expires_at)
                and tx.nonce >= self.state.nonce(tx.signer)
            }
            try:
                self.store.save_commit(block, self.state.changes())
                self.state.clear_changes()
            except Exception as exc:
                self.halted = f"storage failure: {exc}"
                raise
            self.blocks[block.height] = block
            for index, tx_hash in enumerate(block.tx_hashes):
                if index < len(receipts):
                    self._keep_receipt(tx_hash, receipts[index])
            self._index_block(block)
            self._publish(block, receipts)
            return block

    def _publish(self, block: ledger.Block, receipts: list[ledger.Receipt]) -> None:
        """Announce a committed block to subscribers and webhooks."""
        self._broadcast(Event(
            type="block", height=block.height, time=block.time,
            hash=block.hash(), tx_hashes=list(block.tx_hashes),
        ))
        for index, receipt in enumerate(receipts):
            self._broadcast(Event(
                type="transaction", height=block.height, time=block.time,
                hash=receipt.hash, receipt=receipt.to_dict(), index=index,
            ))
        self._dispatch_receipts(block, receipts)

    def _dispatch_receipts(self, block: ledger.Block, receipts: list[ledger.Receipt]) -> None:
        if self.webhook_dispatcher is None:
            return
        block_hash = block.hash()
        for receipt in receipts:
            self.webhook_dispatcher.enqueue("transaction", {
                "block_height": block.height, "block_hash": block_hash,
                "time": block.time, "receipt": receipt.to_dict(),
            })

    @property
    def webhook_public_key(self) -> str:
        if self.webhook_dispatcher is None:
            return ""
        return self.webhook_dispatcher.public_key

    def close_webhooks(self) -> None:
        if self.webhook_dispatcher is not None:
            self.webhook_dispatcher.close()

    def _select_txs(self, now: int) -> list[types.Tx]:
        ordered = ledger.order_txs(list(self.mempool.values()))
        expected: dict[str, int] = {}

        def next_nonce(signer: str) -> int:
            if signer not in expected:
                expected[signer] = self.state.nonce(signer)
            return expected[signer]

        selected: list[types.Tx] = []
        height = self.state.height() + 1
        # Plan on top of the transactions already chosen, so a signer's next
        # transaction sees its earlier one, and one that would fail is left out.
        self.state.begin()
        try:
            for tx in ordered:
                if len(selected) >= self.cfg.max_block_txs:
                    break
                if tx.nonce != next_nonce(tx.signer):
                    continue
                if not self.state.try_tx(tx, now, height):
                    continue
                selected.append(tx)
                expected[tx.signer] = tx.nonce + 1
        finally:
            self.state.rollback()
        return selected

    # --- events ---

    def subscribe(self) -> Queue[Event]:
        queue: Queue[Event] = Queue(maxsize=64)
        with self._lock:
            self._subscribers.append(queue)
        return queue

    def unsubscribe(self, queue: Queue[Event]) -> None:
        with self._lock:
            if queue in self._subscribers:
                self._subscribers.remove(queue)

    def _broadcast(self, event: Event) -> None:
        for queue in self._subscribers:
            try:
                queue.put_nowait(event)
            except Full:
                pass  # slow consumer: drop rather than block production

    # --- devnet faucet ---

    def faucet(self, address: str) -> str:
        if self.cfg.faucet is None or not self.cfg.devnet:
            raise ledger.LedgerError(ledger.UNAUTHORIZED, "faucet is only available on devnet")
        from .address import validate_address

        validate_address(address, self.cfg.network)
        with self._lock:
            info, _ = self.state.account(self.cfg.faucet.address)
            native = types.native_asset(self.cfg.network)
            if info.balances.get(native, 0) <= self.cfg.faucet_amount:
                raise ledger.LedgerError(ledger.INSUFFICIENT_FUNDS, "faucet empty")
            now = int(time.time())
            tx = types.Tx(
                version=1, network=self.cfg.network, chain=self.cfg.chain,
                tx_type=types.TX_TRANSFER, signer=self.cfg.faucet.address,
                nonce=info.nonce, created_at=now, expires_at=now + 3600,
                fee_asset=native, max_fee=self.cfg.params.base_fee,
                payload={
                    "asset": native, "to": address,
                    "amount": self.cfg.faucet_amount,
                },
            )
            tx.sign(self.cfg.faucet)
        return self.submit_tx(cbor.encode(tx.to_cbor()))


def devnet_genesis(network: str, now: int, funder: KeyPair, faucet: KeyPair) -> ledger.Genesis:
    native = types.native_asset(network)
    arce = 100_000_000  # 1 ARCE at 8 decimals
    return ledger.Genesis(
        network=network,
        chain=types.chain_id(network),
        time=now,
        params=ledger.default_params(),
        assets=[types.Asset(
            id="usd:" + types.short_network(network), asset_class="fiat", symbol="USD",
            name="Demo US Dollar", decimals=2, policy="capped",
            max_supply=10_000_000_000, issuer=funder.address,
            metadata={"iso4217": "USD", "demo": "true"},
        )],
        allocations=[
            ledger.Allocation(funder.address, native, 1_000 * arce),
            ledger.Allocation(faucet.address, native, 10_000 * arce),
        ],
        pools={ledger.POOL_FEE_SWAP: {native: 1_000_000 * arce}},
    )


def _signer_of(block: ledger.Block, index: int) -> str:
    if index >= len(block.txs):
        return ""
    try:
        return types.Tx.from_cbor(cbor.decode_map(block.txs[index])).signer
    except (ValueError, TypeError, KeyError):
        return ""


def _is_address(value: object) -> bool:
    if not isinstance(value, str):
        return False
    try:
        decode_address(value)
    except ValueError:
        return False
    return True
