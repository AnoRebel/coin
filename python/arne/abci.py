"""ABCI 2.0 application for the Python parity node.

CometBFT talks to this process over a line-delimited JSON bridge implemented by
``internal/consensus/pythonapp.go``. Every consensus decision is executed by the
Python ledger, so a Go validator and a Python validator produce the same app
hash for the same decided transactions.

Run it with ``python -m arne.abci --genesis <cometbft genesis.json>``. The
genesis file is the same one the Go node uses; its ``app_state`` is the ledger
genesis.

As a standalone validator it runs under ``arned start --app-cmd``: CometBFT
handles peers and consensus, and with ``--listen`` this process also serves
the REST API from the ledger it executes. ``--cometbft-rpc`` lets that API
forward submitted transactions into the consensus mempool.
"""

from __future__ import annotations

import argparse
import base64
import json
import logging
import os
import secrets
import socket
import sys
import threading
import urllib.request
from pathlib import Path
from typing import Any

from . import governance as gov
from . import ledger, node, types
from .keys import KeyPair, keypair_from_mnemonic

UINT64, INT64 = 2**64 - 1, 2**63 - 1

ACCEPT = "accept"
REJECT = "reject"


def _exact_keys(
    where: str, value: dict[str, Any], required: set[str], optional: set[str] = frozenset(),
) -> None:
    if unknown := set(value) - required - optional:
        raise ValueError(f"genesis {where} has unknown fields: {', '.join(sorted(unknown))}")
    if missing := required - set(value):
        raise ValueError(f"genesis {where} lacks {', '.join(sorted(missing))}")


def _limit(name: str) -> int:
    """The largest value Go's field of this name holds."""
    if name.endswith("_bps"):
        return 2**32 - 1
    return INT64 if name in ("max_memo_bytes", "max_batch_items", "max_actions") else UINT64


def _numbers(where: str, value: dict[str, Any], limits: dict[str, int]) -> None:
    """Go decodes into sized integers and refuses anything else."""
    for name, limit in limits.items():
        number = value.get(name, 0)
        if type(number) is not int or not 0 <= number <= limit:
            raise ValueError(f"genesis {where}.{name} must be a non-negative integer")


def _texts(where: str, value: dict[str, Any], names: tuple[str, ...]) -> None:
    for name in names:
        if type(value.get(name, "")) is not str:
            raise ValueError(f"genesis {where}.{name} must be text")


def _refuse_null(value: Any) -> None:
    if value is None:
        raise ValueError("genesis app_state: null is not allowed")
    if isinstance(value, dict | list):
        for item in value.values() if isinstance(value, dict) else value:
            _refuse_null(item)


def unique_object(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    """Refuse repeated keys, which JSON libraries read in different ways."""
    out = dict(pairs)
    if len(out) != len(pairs):
        raise ValueError("genesis has a field that appears twice")
    return out


def genesis_from_document(document: dict[str, Any]) -> ledger.Genesis:
    app_state = document.get("app_state") or {}
    # A misspelled or missing field must stop the node here. Reading it as a
    # default would start a chain that disagrees with every other node.
    _refuse_null(app_state)
    _exact_keys("app_state", app_state, {"network", "chain", "time", "params"}, {
        "assets", "allocations", "pools", "governance", "signature_suites",
    })
    _exact_keys("params", app_state["params"], set(ledger.Params.__dataclass_fields__))
    _numbers("app_state", app_state, {"time": UINT64})
    _texts("app_state", app_state, ("network", "chain"))
    _numbers("params", app_state["params"], {
        name: _limit(name) for name in ledger.Params.__dataclass_fields__
    })
    for name, kind in (("assets", list), ("allocations", list), ("pools", dict)):
        if not isinstance(app_state.get(name, kind()), kind):
            raise ValueError(f"genesis app_state.{name} has the wrong type")
    for name, pool in app_state.get("pools", {}).items():
        if not isinstance(pool, dict):
            raise ValueError(f"genesis pool {name} must be an object")
        _numbers(f"pools.{name}", pool, dict.fromkeys(pool, UINT64))
    for item in app_state.get("assets") or []:
        _exact_keys("asset", item, {
            "id", "class", "symbol", "name", "decimals", "policy", "max_supply", "issuer",
            "registered",
        }, {"metadata"})
        _numbers("asset", item, {"decimals": 255, "max_supply": UINT64, "registered": UINT64})
        _texts("asset", item, ("id", "class", "symbol", "name", "policy", "issuer"))
        metadata = item.get("metadata", {})
        if not isinstance(metadata, dict):
            raise ValueError("genesis asset.metadata must be an object")
        _texts("asset.metadata", metadata, tuple(metadata))
    for item in app_state.get("allocations") or []:
        _exact_keys("allocation", item, {"address", "asset", "amount"})
        _numbers("allocation", item, {"amount": UINT64})
        _texts("allocation", item, ("address", "asset"))
    params = ledger.Params(**app_state["params"])
    assets = [
        types.Asset(
            id=item["id"], asset_class=item["class"], symbol=item["symbol"],
            name=item["name"], decimals=item["decimals"], policy=item["policy"],
            max_supply=item["max_supply"], issuer=item.get("issuer", ""),
            metadata={k: str(v) for k, v in (item.get("metadata") or {}).items()},
            registered=int(item.get("registered", 0)),
        )
        for item in app_state.get("assets") or []
    ]
    allocations = [
        ledger.Allocation(address=item["address"], asset=item["asset"], amount=item["amount"])
        for item in app_state.get("allocations") or []
    ]
    governance_raw = app_state.get("governance")
    governance_params = None
    if governance_raw is not None:
        if not isinstance(governance_raw, dict):
            raise ValueError("app_state.governance must be an object")
        _exact_keys("governance", governance_raw, set(), set(gov.Params.__dataclass_fields__))
        fields = {}
        for name in gov.Params.__dataclass_fields__:
            value = governance_raw.get(name, 0)
            if type(value) is not int or not 0 <= value <= _limit(name):
                raise ValueError(f"app_state.governance.{name} must be a non-negative integer")
            fields[name] = value
        governance_params = gov.Params(**fields)
    suites = app_state.get("signature_suites") or []
    if not isinstance(suites, list) or not all(isinstance(s, str) for s in suites):
        raise ValueError("app_state.signature_suites must be a list of text")
    genesis = ledger.Genesis(
        network=app_state["network"], chain=app_state["chain"], time=app_state["time"],
        params=params, assets=assets, allocations=allocations,
        pools=app_state.get("pools") or {}, governance=governance_params,
        signature_suites=suites,
    )
    if document.get("chain_id") and document["chain_id"] != genesis.chain:
        raise ValueError(
            f"genesis chain_id {document['chain_id']!r} does not match {genesis.chain!r}"
        )
    return genesis


class App:
    """Minimal ABCI 2.0 app backed by the Python node."""

    def __init__(
        self, genesis: ledger.Genesis, store: node.Store, faucet: KeyPair | None = None
    ) -> None:
        cfg = node.Config(
            network=genesis.network, chain=genesis.chain, params=genesis.params,
            proposer="", devnet=types.network_class(genesis.network) == "devnet",
            faucet=faucet,
        )
        self.node = node.Node.open(cfg, genesis, store)
        self.node.consensus = True
        self.lock = threading.RLock()

    # --- ABCI methods ---

    def info(self) -> dict[str, Any]:
        with self.lock:
            height, app_hash = self.node.view(
                lambda state: (state.height(), state.root().hex())
            )
            return {"height": height, "app_hash": app_hash}

    def init_chain(
        self, chain_id: str, validators: list[tuple[bytes, int]] | None = None
    ) -> dict[str, Any]:
        with self.lock:
            if chain_id and chain_id != self.node.cfg.chain:
                raise ValueError(
                    f"genesis chain {chain_id!r} does not match node chain "
                    f"{self.node.cfg.chain!r}"
                )
            self.node.init_validators(validators or [])
            app_hash = self.node.view(lambda state: state.root().hex())
            return {"app_hash": app_hash}

    def check_tx(self, raw: bytes, recheck: bool = False) -> dict[str, Any]:
        with self.lock:
            try:
                self.node.check_raw(raw, recheck)
            except Exception as exc:  # noqa: BLE001 - ABCI turns any error into a code
                return {
                    "code": 1, "codespace": "arne", "log": str(exc),
                    "info": getattr(exc, "code", ""),
                }
            return {"code": 0, "codespace": "arne", "log": ""}

    def prepare_proposal(self, raws: list[bytes], max_tx_bytes: int) -> dict[str, Any]:
        with self.lock:
            txs = self.node.prepare_txs(raws, self.node.cfg.max_block_txs, max_tx_bytes)
            return {"txs": [tx.hex() for tx in txs]}

    def process_proposal(self, raws: list[bytes]) -> dict[str, Any]:
        with self.lock:
            outputs = inputs = 0
            txs = []
            for raw in raws:
                try:
                    tx = self.node.decode_tx(raw)
                except Exception:  # noqa: BLE001 - any malformed tx rejects the proposal
                    return {"status": REJECT}
                outputs += types.shielded_outputs(tx.tx_type, tx.payload)
                inputs += types.shielded_inputs(tx.tx_type, tx.payload)
                if (
                    outputs > types.MAX_BLOCK_SHIELDED_OUTPUTS
                    or inputs > types.MAX_BLOCK_SHIELDED_INPUTS
                ):
                    return {"status": REJECT}
                txs.append(tx)
            return {"status": REJECT if self.node.replays(txs) else ACCEPT}

    def finalize_block(
        self, raws: list[bytes], height: int, now: int, proposer: str
    ) -> dict[str, Any]:
        with self.lock:
            block, receipts = self.node.finalize_txs(raws, height, now, proposer)
            results: list[dict[str, Any]] = []
            for receipt in receipts:
                if receipt.success:
                    result: dict[str, Any] = {"codespace": "arne", "log": receipt.error}
                else:
                    result = {
                        "codespace": "arne", "log": receipt.error,
                        "code": 1, "info": receipt.code,
                    }
                results.append(result)
            return {
                "app_hash": block.state_root,
                "tx_results": results,
                "validator_updates": [
                    {"pub_key": pub.hex(), "power": power}
                    for pub, power in ledger.validator_updates(receipts)
                ],
            }

    def commit(self) -> dict[str, Any]:
        with self.lock:
            self.node.commit_block()
            return {}

    def query(self, path: str, data: bytes) -> dict[str, Any]:
        with self.lock:
            if path == "/status":
                status = self.node.status()
                return {
                    "code": 0, "value": json.dumps(status).encode().hex(),
                    "height": status["height"],
                }
            if path == "/balance":
                try:
                    query = json.loads(data)
                    address = query.get("address") or query.get("Address")
                    asset = query.get("asset") or query.get("Asset")
                    if not address or not asset:
                        raise ValueError
                except (ValueError, TypeError):
                    return {"code": 1, "log": "balance query wants JSON {address,asset}"}
                balance, height = self.node.view(
                    lambda state: (state.balance(address, asset), state.height())
                )
                return {
                    "code": 0,
                    "value": json.dumps({"balance": balance}).encode().hex(),
                    "height": height,
                }
            return {"code": 1, "log": "unknown query path: " + path}


def _decode(raw: str) -> bytes:
    return bytes.fromhex(raw)


def dispatch(app: App, request: dict[str, Any]) -> dict[str, Any]:
    method = request.get("method")
    if method == "info":
        return app.info()
    if method == "init_chain":
        return app.init_chain(
            str(request.get("chain_id", "")),
            [
                (bytes.fromhex(v["pub_key"]), int(v["power"]))
                for v in request.get("validators") or []
            ],
        )
    if method == "check_tx":
        return app.check_tx(_decode(request["tx"]), bool(request.get("recheck")))
    if method == "prepare_proposal":
        return app.prepare_proposal(
            [_decode(tx) for tx in request.get("txs") or []],
            int(request.get("max_tx_bytes", 0)),
        )
    if method == "process_proposal":
        return app.process_proposal([_decode(tx) for tx in request.get("txs") or []])
    if method == "finalize_block":
        return app.finalize_block(
            [_decode(tx) for tx in request.get("txs") or []],
            int(request["height"]), int(request["time"]), str(request.get("proposer", "")),
        )
    if method == "commit":
        return app.commit()
    if method == "query":
        return app.query(str(request.get("path", "")), _decode(request.get("data", "")))
    if method == "stop":
        raise SystemExit(0)
    raise ValueError(f"unknown ABCI method {method!r}")


def serve(app: App, stdin, stdout) -> None:
    for line in stdin:
        line = line.strip()
        if not line:
            continue
        try:
            request = json.loads(line)
            response = dispatch(app, request)
        except SystemExit:
            return
        except Exception as exc:  # noqa: BLE001 - report the failure to the Go bridge
            response = {"error": str(exc)}
        stdout.write(json.dumps(response, separators=(",", ":")).encode() + b"\n")
        stdout.flush()


def cometbft_broadcaster(rpc: str):
    """Return a submit hook that hands a transaction to CometBFT's mempool
    through its JSON-RPC broadcast_tx_sync, raising on rejection."""
    url = rpc.replace("tcp://", "http://", 1).rstrip("/")

    def submit(raw: bytes) -> None:
        body = json.dumps({
            "jsonrpc": "2.0", "id": 1, "method": "broadcast_tx_sync",
            "params": {"tx": base64.b64encode(raw).decode()},
        }).encode()
        request = urllib.request.Request(
            url, data=body, headers={"Content-Type": "application/json"}
        )
        with urllib.request.urlopen(request, timeout=10) as response:
            reply = json.load(response)
        if "error" in reply:
            raise ledger.LedgerError(ledger.INVALID_SCHEMA, str(reply["error"]))
        result = reply.get("result") or {}
        if int(result.get("code", 0)) != 0:
            raise ledger.LedgerError(ledger.INVALID_SCHEMA, result.get("log") or "rejected")

    return submit


def serve_api(app: App, listen: str, rpc: str, grpc_listen: str = "") -> None:
    """Serve the REST API in a background thread from the consensus ledger."""
    import uvicorn

    from .api import ApiConfig, create_app
    from .cli import parse_api_keys

    if rpc:
        app.node.submit = cometbft_broadcaster(rpc)
    host, _, port = listen.rpartition(":")
    # Bind here, in the main thread: a port that is taken must stop the
    # validator at start-up rather than leave it signing with no API.
    sock = socket.create_server((host or "127.0.0.1", int(port)))
    peer_secret = secrets.token_hex(32)
    # arned passes its --api-key flags here, one per line, never on the command line.
    keys = parse_api_keys(os.environ.get("ARNE_API_KEYS", "").splitlines())
    api = create_app(
        app.node,
        ApiConfig(
            devnet=app.node.cfg.devnet, peer_secret=peer_secret, api_keys=keys,
            allowed_origins=os.environ.get("ARNE_ALLOWED_ORIGINS", "").split(),
        ),
    )
    # Logs go to stderr: stdout carries the bridge protocol.
    logging.basicConfig(stream=sys.stderr, level=logging.WARNING)
    config = uvicorn.Config(api, log_level="warning", access_log=False, log_config=None)
    server = uvicorn.Server(config)
    threading.Thread(
        target=server.run, kwargs={"sockets": [sock]}, name="arne-api", daemon=True
    ).start()
    if grpc_listen:
        from .grpcapi.server import build_server

        api_host, api_port = sock.getsockname()[:2]
        grpc_server = build_server(f"http://{api_host}:{api_port}", peer_secret=peer_secret)
        if grpc_server.add_insecure_port(grpc_listen) == 0:
            raise OSError(f"grpc: cannot listen on {grpc_listen}")
        grpc_server.start()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="arne.abci")
    parser.add_argument("--genesis", required=True, help="CometBFT genesis.json")
    parser.add_argument("--data-dir", default="", help="optional persistent store directory")
    parser.add_argument("--listen", default="", help="serve the REST API on host:port")
    parser.add_argument(
        "--cometbft-rpc", default="", help="CometBFT RPC address the API submits through"
    )
    parser.add_argument("--grpc-listen", default="", help="also serve the API over gRPC")
    args = parser.parse_args(argv)

    # The bridge owns the real stdout. Point fd 1 at stderr so a stray print
    # from any library cannot corrupt the protocol stream.
    bridge = os.fdopen(os.dup(sys.stdout.fileno()), "wb")
    os.dup2(sys.stderr.fileno(), sys.stdout.fileno())

    document = json.loads(
        Path(args.genesis).read_text(), object_pairs_hook=unique_object
    )
    genesis = genesis_from_document(document)
    store: node.Store
    if args.data_dir:
        store = node.FileStore(args.data_dir)
    else:
        store = node.MemoryStore()
    faucet = None
    phrase = os.environ.get("ARNE_MNEMONIC", "")
    if phrase and types.network_class(genesis.network) == "devnet":
        faucet = keypair_from_mnemonic(phrase, "", 0, 0, 1, genesis.network)
    app = App(genesis, store, faucet)
    if args.listen:
        serve_api(app, args.listen, args.cometbft_rpc, args.grpc_listen)
    serve(app, sys.stdin.buffer, bridge)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
