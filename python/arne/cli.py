"""Command-line interface: run a node, manage wallets, and submit transactions."""

from __future__ import annotations

import argparse
import base64
import contextlib
import csv
import json
import os
import re
import secrets
import sys
import threading
import time
from decimal import Decimal, InvalidOperation
from pathlib import Path
from typing import Any

import httpx
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey

from . import (
    __version__,
    assetmap,
    cbor,
    connector_limits,
    governance,
    ledger,
    mls,
    paymenturi,
    preview,
    sdk,
    types,
)
from . import channel as messaging
from . import memo as memo_codec
from .address import validate_address
from .keys import KeyPair, keypair_from_mnemonic, new_keypair
from .node import (
    PROTOCOL_VERSION,
    SCHEMA_VERSION,
    Config,
    FileStore,
    MemoryStore,
    Node,
    devnet_genesis,
    read_schema_version,
)

DEFAULT_URL = os.environ.get("ARNE_API", "http://127.0.0.1:8080")


def _client(url: str) -> httpx.Client:
    return httpx.Client(base_url=url.rstrip("/"), timeout=30.0)


def _fail(response: httpx.Response) -> str:
    try:
        payload = response.json()
    except ValueError:
        return f"{response.status_code}: {response.text.strip()}"
    error = payload.get("error") if isinstance(payload, dict) else None
    if isinstance(error, dict):
        return f"{response.status_code}: {error.get('code')}: {error.get('message')}"
    return f"{response.status_code}: {response.text.strip()}"


def _get(url: str, path: str) -> Any:
    with _client(url) as client:
        response = client.get(path)
        if response.status_code >= 300:
            raise SystemExit(_fail(response))
        return response.json()


def _post(url: str, path: str, payload: dict) -> Any:
    with _client(url) as client:
        response = client.post(path, json=payload)
        if response.status_code >= 300:
            raise SystemExit(_fail(response))
        return response.json()


def parse_amount(text: str, decimals: int) -> int:
    try:
        value = Decimal(text)
    except InvalidOperation as exc:
        raise ValueError(f"invalid amount {text!r}") from exc
    if value < 0:
        raise ValueError("amount must not be negative")
    units = value * (10**decimals)
    if units != units.to_integral_value():
        raise ValueError(f"amount has more than {decimals} decimals")
    return int(units)


def format_amount(value: int, decimals: int) -> str:
    if decimals == 0:
        return str(value)
    scale = 10**decimals
    return f"{value // scale}.{value % scale:0{decimals}d}".rstrip("0").rstrip(".")


def parse_api_keys(specs: list[str]) -> dict[str, list[str]]:
    keys: dict[str, list[str]] = {}
    for spec in specs:
        key, _, scopes = spec.partition("=")
        if not key or not scopes:
            raise ValueError("--api-key must be key=scope[,scope]")
        keys[key] = scopes.split(",")
    return keys


# --- serve / devnet ---


def cmd_migrate(args: argparse.Namespace) -> int:
    if args.status:
        print(f"schema: {read_schema_version(args.data_dir)} (binary supports {SCHEMA_VERSION})")
        return 0
    store = FileStore(args.data_dir, auto_migrate=False)
    before = store.schema_version()
    store.migrate(args.to)
    print(f"schema: {before} -> {store.schema_version()}")
    return 0


def open_store(args: argparse.Namespace):
    if args.ephemeral:
        return MemoryStore()
    if getattr(args, "store", "file") == "rocksdb":
        from .rocksstore import RocksStore
        return RocksStore(args.data_dir)
    return FileStore(args.data_dir)


def cmd_serve(args: argparse.Namespace) -> int:
    network = args.network
    chain = types.chain_id(network)
    mnemonic = args.mnemonic
    generated = False
    if not mnemonic:
        _, mnemonic = new_keypair(network)
        generated = True
    funder = keypair_from_mnemonic(mnemonic, "", 0, 0, 0, network)
    faucet = keypair_from_mnemonic(mnemonic, "", 0, 0, 1, network)
    store = open_store(args)
    seed = None
    if args.webhook:
        try:
            seed = bytes.fromhex(args.webhook_key)
        except ValueError:
            seed = b""
        if len(seed) != 32:
            raise SystemExit("--webhook-key must be 32 bytes of hex when --webhook is set")
    config = Config(
        network=network, chain=chain, params=ledger.default_params(),
        proposer=funder.address, faucet=faucet,
        faucet_amount=100 * 100_000_000, devnet=True,
        webhooks=args.webhook, webhook_seed=seed,
    )
    genesis = devnet_genesis(network, int(time.time()), funder, faucet)
    if args.hybrid_accounts:
        genesis.signature_suites = [types.SUITE_HYBRID]
    node = Node.open(config, genesis, store)
    if generated:
        print("Generated devnet mnemonic (write it down):")
        print("  " + mnemonic)
    print(
        f"network:  {network}\nchain:    {chain}\nfunder:   {funder.address}\n"
        f"faucet:   {faucet.address}\napi:      http://{args.listen.replace('0.0.0.0', '127.0.0.1')}"
    )
    if args.webhook:
        print(f"webhooks: {len(args.webhook)} endpoint(s), signing key {node.webhook_public_key}")

    from .access import Registry
    from .api import ApiConfig, create_app
    from .workspace import Workspace, WorkspaceError

    workspace = None
    if args.workspace:
        try:
            workspace = Workspace.load(args.workspace)
        except (OSError, ValueError, WorkspaceError) as exc:
            raise ValueError(f"workspace: {exc}") from exc
    grants = None
    if args.audit_grants:
        if workspace is None:
            raise ValueError("--audit-grants requires --workspace")
        try:
            grants = Registry.load(args.audit_grants)
        except (OSError, ValueError) as exc:
            raise ValueError(f"audit grants: {exc}") from exc
    # Ephemeral nodes keep chat state in memory; a data directory keeps the
    # channel log and group documents across restarts.
    state_dir = None if args.ephemeral else Path(args.data_dir) / "state"
    peer_secret = secrets.token_hex(32)
    app = create_app(node, ApiConfig(
        devnet=True, rate_limit=args.rate_limit, peer_secret=peer_secret,
        api_keys=parse_api_keys(args.api_key),
        allowed_origins=args.allow_origin,
        workspace=workspace,
        audit_grants=grants,
        channels=messaging.Store(
            retention=24 * 3600,
            directory=state_dir / "channels" if state_dir else None,
        ),
        groups_dir=str(state_dir / "groups") if state_dir else "",
    ))

    def producer() -> None:
        last = time.monotonic()
        while True:
            time.sleep(1)
            if node.status()["mempool"] == 0 and time.monotonic() - last < args.block_interval:
                continue
            try:
                block = node.produce_block()
            except Exception as exc:  # keep serving so operators can inspect the halt
                print(f"block: {exc}", file=sys.stderr)
                continue
            last = time.monotonic()
            if block.tx_hashes:
                print(f"block {block.height} {block.hash()[:12]} txs={len(block.tx_hashes)}")

    threading.Thread(target=producer, daemon=True).start()

    import uvicorn

    host, _, port = args.listen.rpartition(":")
    grpc_server = start_grpc(args.grpc_listen, host, port, peer_secret)
    try:
        uvicorn.run(app, host=host or "127.0.0.1", port=int(port), log_level=args.log_level)
    finally:
        if grpc_server is not None:
            grpc_server.stop(grace=2)
        node.close_webhooks()
    return 0


def start_grpc(listen: str, api_host: str, api_port: str, peer_secret: str):
    """Serve NodeService on listen, forwarding to this process's REST API."""
    if not listen:
        return None
    from .grpcapi.server import build_server

    local = api_host if api_host not in ("", "0.0.0.0", "::", "[::]") else "127.0.0.1"
    server = build_server(f"http://{local}:{api_port}", peer_secret=peer_secret)
    if server.add_insecure_port(listen) == 0:
        raise ValueError(f"grpc: cannot listen on {listen}")
    server.start()
    print(f"grpc:     {listen} (reflection and health enabled)")
    return server


# --- wallet ---


def cmd_wallet_new(args: argparse.Namespace) -> int:
    kp, mnemonic = new_keypair(args.network)
    print(json.dumps({
        "network": args.network, "address": kp.address, "mnemonic": mnemonic,
    }, indent=2))
    return 0


def _wallet_key(args: argparse.Namespace) -> KeyPair:
    """Derive the account key a client command signs with."""
    kp = keypair_from_mnemonic(args.mnemonic, "", 0, 0, args.index, args.network)
    return kp.hybrid() if args.hybrid else kp


def cmd_wallet_address(args: argparse.Namespace) -> int:
    kp = _wallet_key(args)
    if args.hybrid:
        print("note: this is a hybrid account. Funds sent to it can only be spent once the "
              "network enables hybrid accounts; check signature_suites in /v1/status.",
              file=sys.stderr)
    print(kp.address)
    return 0


# --- queries ---


def _build_commit() -> str:
    """The commit this package was built from; the build writes it down."""
    label = Path(__file__).with_name("_commit.txt")
    return label.read_text(encoding="utf-8").strip() if label.is_file() else "unknown"


def cmd_version(args: argparse.Namespace) -> int:
    info = {
        "version": __version__, "commit": _build_commit(),
        "protocol": PROTOCOL_VERSION, "tx_version": types.CURRENT_TX_VERSION,
        "schema_version": SCHEMA_VERSION,
    }
    if args.json:
        print(json.dumps(info, indent=2, sort_keys=True))
    else:
        print(
            f"arne {info['version']} ({info['commit']})\n"
            f"protocol {info['protocol']}\n"
            f"tx version {info['tx_version']}\n"
            f"schema version {info['schema_version']}"
        )
    return 0


def cmd_status(args: argparse.Namespace) -> int:
    print(json.dumps(_get(args.url, "/v1/status"), indent=2))
    return 0


def cmd_balance(args: argparse.Namespace) -> int:
    account = _get(args.url, f"/v1/accounts/{args.address}")
    units = account.get("balances", {}).get(args.asset, 0)
    asset = _get(args.url, f"/v1/assets/{args.asset}")
    print(format_amount(units, asset["decimals"]))
    return 0


def cmd_proof(args: argparse.Namespace) -> int:
    print(json.dumps(_get(args.url, f"/v1/proofs/{args.key}"), indent=2))
    return 0


# --- writes ---


def _wait_for_receipt(url: str, tx_hash: str, timeout: float = 30.0) -> int:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            receipt = _get(url, f"/v1/transactions/{tx_hash}")
        except SystemExit:
            time.sleep(0.7)
            continue
        if receipt["success"]:
            print(
                f"confirmed in block {receipt['height']}, "
                f"fee {receipt['fee']} {receipt['fee_asset']}"
            )
            return 0
        if not receipt.get("fee"):
            print(f"not included yet: {receipt.get('code')}: {receipt.get('error')}\n"
                  "The transaction may still go through until it expires. "
                  "Look it up again before you retry")
            return 1
        print(f"transaction failed: {receipt.get('code')}: {receipt.get('error')}")
        return 1
    print("timed out waiting for receipt", file=sys.stderr)
    return 1


def _unclear(tx: types.Tx) -> str:
    """What to do after an error that may hide an accepted transaction."""
    until = time.strftime("%H:%M", time.localtime(tx.expires_at))
    return ("The transaction may still go through. Before trying again, look it up with "
            f"GET /v1/transactions/{tx.hash()}, until {until}")


def _send(url: str, tx: types.Tx) -> str:
    """Submit a signed transaction. Unless the node certainly refused it, the error
    names its hash: sending the same payment again could pay twice."""
    try:
        with _client(url) as client:
            response = client.post(
                "/v1/transactions", content=cbor.encode(tx.to_cbor()),
                headers={"Content-Type": "application/cbor"},
            )
    except httpx.HTTPError as exc:
        raise SystemExit(f"{exc}\n{_unclear(tx)}") from exc
    if response.status_code >= 300:
        message = _fail(response)
        if not sdk.refused(sdk._api_error(response)):
            message += "\n" + _unclear(tx)
        raise SystemExit(message)
    try:
        body = response.json()
    except ValueError:
        body = None
    if not isinstance(body, dict) or body.get("hash") != tx.hash():
        raise SystemExit(f"the reply does not name this transaction\n{_unclear(tx)}")
    return tx.hash()


def _submit(url: str, tx: types.Tx, wait: bool) -> int:
    tx_hash = _send(url, tx)
    print(tx_hash)
    return _wait_for_receipt(url, tx_hash) if wait else 0


def _signed_tx(
    args: argparse.Namespace, tx_type: str, payload: dict, expires_at: int | None = None
) -> types.Tx:
    kp = _wallet_key(args)
    account = _get(args.url, f"/v1/accounts/{kp.address}")
    now = int(time.time())
    tx = types.Tx(
        version=1, network=args.network, chain=types.chain_id(args.network),
        tx_type=tx_type, signer=kp.address, nonce=account.get("nonce", 0),
        created_at=now, expires_at=min(expires_at or now + 3600, now + 3600),
        fee_asset=args.fee_asset or types.native_asset(args.network),
        max_fee=args.max_fee, payload=payload,
    )
    tx.sign(kp)
    return tx


def _apply_uri(args: argparse.Namespace) -> paymenturi.Payment | None:
    if not args.uri:
        args.network = args.network or "arne:devnet"
        return None
    payment = paymenturi.parse(args.uri)
    if args.network is not None:
        payment.check_network(args.network)
    payment.check_recipient(args.to)
    payment.check_amount(args.amount)
    payment.check_intent(args.intent)
    if args.asset and args.asset != payment.asset:
        raise paymenturi.URIError("uri asset conflicts with --asset")
    if args.memo and payment.memo and args.memo != payment.memo:
        raise SystemExit("uri memo conflicts with --memo")
    args.network, args.to, args.asset = payment.network, payment.to, payment.asset
    args.amount = payment.amount
    args.intent = payment.intent
    args.memo = args.memo or payment.memo
    return payment


def _transfer_payload(args: argparse.Namespace, units: int) -> dict[str, Any]:
    payload: dict[str, Any] = {"asset": args.asset, "to": args.to, "amount": units}
    if args.intent:
        payload["intent"] = args.intent
    if args.refund_of:
        payload["refund_of"] = args.refund_of
    if args.memo and args.memo_to:
        payload["memo_enc"] = memo_codec.seal(
            _memo_recipient("--memo-to", args.memo_to), args.memo.encode(),
        )
    elif args.memo:
        print("warning: --memo is public on chain; use --memo-to to encrypt it", file=sys.stderr)
        payload["memo"] = args.memo
    return payload


def _fetch_intent(url: str, network: str, intent_id: str) -> types.Intent:
    if re.fullmatch(r"[0-9a-f]{32}", intent_id) is None:
        raise ValueError("intent ID must be 32 lowercase hex characters")
    actual = _get(url, "/v1/status")["network"]
    if actual != network:
        raise ValueError(f"API network {actual} conflicts with {network}")
    intent = types.Intent.from_cbor(_get(url, f"/v1/intents/{intent_id}"))
    if intent.id != intent_id or types.intent_id(network, intent.payee, intent.reference) != intent_id:
        raise ValueError("API returned a non-canonical intent")
    return intent


def _resolve_intent(args: argparse.Namespace, uri: paymenturi.Payment | None) -> paymenturi.Payment | None:
    if not args.intent:
        return uri
    intent = _fetch_intent(args.url, args.network, args.intent)
    if intent.status != types.INTENT_OPEN:
        raise ValueError(f"intent is {intent.status}; payment transaction: {intent.tx_hash}")
    if intent.expires_at and int(time.time()) > intent.expires_at:
        raise ValueError("intent expired")
    if (args.to and args.to != intent.payee) or (args.asset and args.asset != intent.asset):
        raise ValueError("recipient or asset conflicts with intent")
    decimals = _get(args.url, f"/v1/assets/{intent.asset}")["decimals"]
    if args.amount and parse_amount(args.amount, decimals) != intent.amount:
        raise ValueError("amount conflicts with intent")
    args.to, args.asset = intent.payee, intent.asset
    args.amount, args.memo = format_amount(intent.amount, decimals), args.memo or intent.memo
    expiry = uri.expires if uri else 0
    if intent.expires_at and (not expiry or intent.expires_at < expiry):
        expiry = intent.expires_at
    payment = paymenturi.Payment(
        scheme=uri.scheme if uri else "arne", network=args.network, to=args.to,
        asset=args.asset, amount=args.amount, memo=args.memo, intent=args.intent, expires=expiry,
    )
    return paymenturi.parse(str(payment))


def _fetch_transfer(url: str, network: str, tx_hash: str) -> dict[str, Any]:
    if not types.valid_transfer_ref(tx_hash):
        raise ValueError("--refund-of must be a transaction hash, or hash:index for a batch item")
    actual = _get(url, "/v1/status")["network"]
    if actual != network:
        raise ValueError(f"API network {actual} conflicts with {network}")
    return _get(url, f"/v1/transfers/{tx_hash}")


def _resolve_refund(args: argparse.Namespace) -> None:
    """Fill a refund from the original transfer; the ledger repeats every check."""
    if not args.refund_of:
        return
    if args.intent:
        raise ValueError("use --intent or --refund-of, not both")
    transfer = _fetch_transfer(args.url, args.network, args.refund_of)
    if transfer["hash"] != args.refund_of:
        raise ValueError("API returned a different transfer")
    if transfer["refund_of"]:
        raise ValueError("cannot refund a refund")
    if not transfer["refundable"]:
        raise ValueError("transfer is already fully refunded")
    if (args.to and args.to != transfer["from"]) or (args.asset and args.asset != transfer["asset"]):
        raise ValueError("recipient or asset conflicts with --refund-of")
    decimals = _get(args.url, f"/v1/assets/{transfer['asset']}")["decimals"]
    if args.amount and parse_amount(args.amount, decimals) > transfer["refundable"]:
        raise ValueError(f"refund exceeds remaining {format_amount(transfer['refundable'], decimals)}")
    args.to, args.asset = transfer["from"], transfer["asset"]
    if not args.amount:
        args.amount = format_amount(transfer["refundable"], decimals)


def cmd_intent_create(args: argparse.Namespace) -> int:
    if not types.valid_intent_reference(args.reference):
        raise ValueError("reference must be 1-64 letters, digits, _ or -")
    asset = _get(args.url, f"/v1/assets/{args.asset}")
    payload = {"asset": args.asset, "amount": parse_amount(args.amount, asset["decimals"]),
               "reference": args.reference}
    if args.expires:
        payload["expires_at"] = args.expires
    if args.memo:
        payload["memo"] = args.memo
    tx = _signed_tx(args, types.TX_CREATE_INTENT, payload)
    print(f"intent: {types.intent_id(args.network, tx.signer, args.reference)}")
    return _submit(args.url, tx, args.wait)


def cmd_intent_show(args: argparse.Namespace) -> int:
    print(json.dumps(_fetch_intent(args.url, args.network, args.id).to_cbor(), indent=2))
    return 0


def cmd_intent_link(args: argparse.Namespace) -> int:
    args.intent = args.id
    payment = _resolve_intent(args, None)
    print(str(payment))
    if args.qr:
        _write_intent_qr(args.qr, str(payment))
    return 0


def _fetch_subscription(url: str, network: str, sub_id: str) -> dict[str, Any]:
    if re.fullmatch(r"[0-9a-f]{32}", sub_id) is None:
        raise ValueError("subscription ID must be 32 lowercase hex characters")
    actual = _get(url, "/v1/status")["network"]
    if actual != network:
        raise ValueError(f"API network {actual} conflicts with {network}")
    return _get(url, f"/v1/subscriptions/{sub_id}")


def cmd_subscription_create(args: argparse.Namespace) -> int:
    decimals = _get(args.url, f"/v1/assets/{args.asset}")["decimals"]
    payload = {
        "payee": args.payee, "asset": args.asset,
        "amount_per_period": parse_amount(args.amount_per_period, decimals),
        "period": args.period, "total_cap": parse_amount(args.total_cap, decimals),
    }
    if args.expires:
        payload["expires_at"] = args.expires
    tx = _signed_tx(args, types.TX_CREATE_SUB, payload)
    print(f"subscription: {types.subscription_id(args.network, tx.signer, args.payee, args.asset, tx.nonce)}")
    return _submit(args.url, tx, args.wait)


def cmd_subscription_show(args: argparse.Namespace) -> int:
    print(json.dumps(_fetch_subscription(args.url, args.network, args.id), indent=2))
    return 0


def cmd_subscription_charge(args: argparse.Namespace) -> int:
    subscription = _fetch_subscription(args.url, args.network, args.id)
    decimals = _get(args.url, f"/v1/assets/{subscription['asset']}")["decimals"]
    amount = args.amount
    if not amount:
        charged = subscription["charged_period"]
        if int(time.time()) - subscription["period_start"] >= subscription["period"]:
            charged = 0
        units = min(
            subscription["amount_per_period"] - charged,
            subscription["total_cap"] - subscription["charged_total"],
        )
        if units <= 0:
            raise ValueError("nothing left to charge in this period")
        amount = format_amount(units, decimals)
    tx = _signed_tx(args, types.TX_CHARGE_SUB,
                    {"id": args.id, "amount": parse_amount(amount, decimals)})
    return _submit(args.url, tx, args.wait)


def cmd_subscription_cancel(args: argparse.Namespace) -> int:
    tx = _signed_tx(args, types.TX_CANCEL_SUB, {"id": args.id})
    return _submit(args.url, tx, args.wait)



def _fetch_escrow(url: str, network: str, escrow_id: str) -> dict[str, Any]:
    if re.fullmatch(r"esc_[0-9a-f]{32}", escrow_id) is None:
        raise ValueError("escrow ID must be esc_ followed by 32 hex characters")
    actual = _get(url, "/v1/status")["network"]
    if actual != network:
        raise ValueError(f"API network {actual} conflicts with {network}")
    escrow = _get(url, f"/v1/escrows/{escrow_id}")
    short = types.short_network(network)
    if escrow["id"] != escrow_id or not escrow["asset"].endswith(":" + short):
        raise ValueError("API returned a malformed escrow")
    return escrow


def _fetch_proposal(url: str, network: str, proposal_id: str) -> dict[str, Any]:
    if re.fullmatch(r"[0-9a-f]{32}", proposal_id) is None:
        raise ValueError("proposal ID must be 32 lowercase hex characters")
    actual = _get(url, "/v1/status")["network"]
    if actual != network:
        raise ValueError(f"API network {actual} conflicts with {network}")
    proposal = _get(url, f"/v1/governance/proposals/{proposal_id}")
    if proposal.get("id") != proposal_id:
        raise ValueError("API returned a malformed proposal")
    return proposal


def cmd_stake_amount(args: argparse.Namespace) -> int:
    decimals = _get(args.url, f"/v1/assets/{types.native_asset(args.network)}")["decimals"]
    payload = {"amount": parse_amount(args.amount, decimals)}
    tx_type = {"bond": types.TX_BOND, "unbond": types.TX_UNBOND}[args.stake_command]
    return _submit(args.url, _signed_tx(args, tx_type, payload), args.wait)


def cmd_stake_delegate(args: argparse.Namespace) -> int:
    tx = _signed_tx(args, types.TX_DELEGATE, {"delegate": args.delegate})
    return _submit(args.url, tx, args.wait)


def cmd_stake_withdraw(args: argparse.Namespace) -> int:
    return _submit(args.url, _signed_tx(args, types.TX_WITHDRAW_UNBONDED, {}), args.wait)


def cmd_governance_params(args: argparse.Namespace) -> int:
    print(json.dumps(_get(args.url, "/v1/governance/params"), indent=2))
    return 0


def cmd_governance_proposals(args: argparse.Namespace) -> int:
    from urllib.parse import urlencode

    query = {"limit": args.limit, "order": args.order}
    if args.status:
        query["status"] = args.status
    if args.cursor:
        query["cursor"] = args.cursor
    print(json.dumps(_get(args.url, "/v1/governance/proposals?" + urlencode(query)), indent=2))
    return 0


def cmd_governance_show(args: argparse.Namespace) -> int:
    print(json.dumps(_fetch_proposal(args.url, args.network, args.id), indent=2))
    return 0


def cmd_governance_submit(args: argparse.Namespace) -> int:
    actions = []
    for raw in args.action:
        try:
            action = json.loads(raw)
        except ValueError as exc:
            raise ValueError(f"--action must be JSON: {exc}") from exc
        if not isinstance(action, dict) or not isinstance(action.get("type"), str):
            raise ValueError("--action must have a string type")
        actions.append(action)
    if not actions:
        raise ValueError("--action is required at least once")
    decimals = _get(args.url, f"/v1/assets/{types.native_asset(args.network)}")["decimals"]
    payload: dict[str, Any] = {
        "kind": args.kind, "deposit": parse_amount(args.deposit, decimals),
        "activation_height": args.activation_height, "actions": actions,
    }
    if args.title:
        payload["title"] = args.title
    tx = _signed_tx(args, types.TX_SUBMIT_PROPOSAL, payload)
    print(f"proposal: {governance.proposal_id(args.network, tx.signer, tx.nonce)}")
    return _submit(args.url, tx, args.wait)


def cmd_governance_vote(args: argparse.Namespace) -> int:
    if args.option not in ("yes", "no", "abstain"):
        raise ValueError("--option must be yes, no, or abstain")
    if re.fullmatch(r"[0-9a-f]{32}", args.id) is None:
        raise ValueError("proposal ID must be 32 lowercase hex characters")
    tx = _signed_tx(args, types.TX_VOTE_PROPOSAL, {"id": args.id, "option": args.option})
    return _submit(args.url, tx, args.wait)


def cmd_governance_lifecycle(args: argparse.Namespace) -> int:
    if re.fullmatch(r"[0-9a-f]{32}", args.id) is None:
        raise ValueError("proposal ID must be 32 lowercase hex characters")
    tx_type = {
        "queue": types.TX_QUEUE_PROPOSAL,
        "execute": types.TX_EXECUTE_PROPOSAL,
        "cancel": types.TX_CANCEL_PROPOSAL,
    }[args.governance_command]
    return _submit(args.url, _signed_tx(args, tx_type, {"id": args.id}), args.wait)


def cmd_escrow_create(args: argparse.Namespace) -> int:
    if args.timeout <= int(time.time()):
        raise ValueError("--timeout must be a future Unix timestamp")
    decimals = _get(args.url, f"/v1/assets/{args.asset}")["decimals"]
    payload = {
        "beneficiary": args.beneficiary, "arbiter": args.arbiter, "asset": args.asset,
        "amount": parse_amount(args.amount, decimals), "timeout": args.timeout,
    }
    return _submit(args.url, _signed_tx(args, types.TX_CREATE_ESCROW, payload), args.wait)


def cmd_escrow_show(args: argparse.Namespace) -> int:
    print(json.dumps(_fetch_escrow(args.url, args.network, args.id), indent=2))
    return 0


def cmd_escrow_close(args: argparse.Namespace) -> int:
    _fetch_escrow(args.url, args.network, args.id)
    tx_type = types.TX_RELEASE_ESCROW if args.escrow_command == "release" else types.TX_REFUND_ESCROW
    return _submit(args.url, _signed_tx(args, tx_type, {"id": args.id}), args.wait)

def _write_intent_qr(path: str, uri: str) -> None:
    import io

    import segno

    image = io.BytesIO()
    segno.make_qr(uri, error="m", boost_error=False).save(image, kind="png", scale=8)
    with open(path, "xb") as output:
        output.write(image.getvalue())


def cmd_pay(args: argparse.Namespace) -> int:
    uri = _apply_uri(args)
    _resolve_refund(args)
    uri = _resolve_intent(args, uri)
    if uri:
        print(uri.summary())
        if not args.yes:
            print("payment not sent: review the summary above and re-run with --yes", file=sys.stderr)
            return 1
    if not (args.to and args.asset and args.amount):
        raise SystemExit("--to, --asset, and --amount are required without --uri")
    validate_address(args.to, args.network)
    asset = _get(args.url, f"/v1/assets/{args.asset}")
    units = parse_amount(args.amount, asset["decimals"])
    payload = _transfer_payload(args, units)
    expires = uri.expires if uri and uri.expires else None
    return _submit(args.url, _signed_tx(args, types.TX_TRANSFER, payload, expires), args.wait)


_BATCH_COLUMNS = ("name", "to", "amount", "asset", "memo", "memo_to")


def _read_batch(path: str, default_asset: str) -> list[dict[str, Any]]:
    """Read a payment file. The header names the columns; an unknown one is refused
    rather than silently dropped."""
    with open(path, newline="", encoding="utf-8-sig") as handle:
        reader = csv.reader(handle, skipinitialspace=True, strict=True)
        try:
            header = [name.strip().lower() for name in next(reader, [])]
            for name in header:
                if name not in _BATCH_COLUMNS:
                    raise ValueError(f"payment file: unknown column {name!r}; "
                                     f"use {', '.join(_BATCH_COLUMNS)}")
            if len(set(header)) != len(header):
                raise ValueError("payment file: a column appears twice")
            rows = []
            for record in reader:
                if not record:
                    continue
                if len(record) != len(header):
                    raise ValueError(f"payment file: line {reader.line_num} has the wrong number of fields")
                row = dict.fromkeys(_BATCH_COLUMNS, "")
                row.update(zip(header, (field.strip() for field in record), strict=True))
                row["asset"] = row["asset"] or default_asset
                row["line"] = reader.line_num
                if not (row["to"] and row["amount"] and row["asset"]):
                    raise ValueError(f"payment file: line {reader.line_num} needs to, amount, "
                                     "and an asset (column or --asset)")
                if row["memo_to"] and not row["memo"]:
                    raise ValueError(f"payment file: line {reader.line_num} has memo_to but no memo")
                if len(row["memo"].encode()) > 256:
                    raise ValueError(f"payment file: the memo on line {reader.line_num} "
                                     "is longer than 256 bytes")
                rows.append(row)
        except csv.Error as exc:
            raise ValueError(f"payment file: {exc}") from exc
    if not rows:
        raise ValueError("payment file: no payments")
    if len(rows) > 100:
        raise ValueError(f"payment file: {len(rows)} payments; one batch holds 100, so split the file")
    return rows


def _await_receipt(url: str, tx_hash: str, timeout: float = 30.0) -> dict[str, Any]:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        with contextlib.suppress(httpx.HTTPError), _client(url) as client:
            response = client.get(f"/v1/transactions/{tx_hash}")
            if response.status_code == 200:
                return response.json()
        time.sleep(0.7)
    raise ValueError("timed out waiting for receipt")


def cmd_batch(args: argparse.Namespace) -> int:
    rows = _read_batch(args.file, args.asset)
    assets: dict[str, dict] = {}
    totals: dict[str, int] = {}
    items = []
    for row in rows:
        try:
            validate_address(row["to"], args.network)
        except ValueError as exc:
            raise ValueError(f"line {row['line']}: {row['to']!r} is not an address "
                             f"on {args.network}") from exc
        if row["asset"] not in assets:
            assets[row["asset"]] = _get(args.url, f"/v1/assets/{row['asset']}")
        asset = assets[row["asset"]]
        try:
            units = parse_amount(row["amount"], asset["decimals"])
            item: dict[str, Any] = {"asset": row["asset"], "to": row["to"], "amount": units}
            if row["memo_to"]:
                key = _memo_recipient(f"memo_to on line {row['line']}", row["memo_to"])
                item["memo_enc"] = memo_codec.seal(key, row["memo"].encode())
            elif row["memo"]:
                item["memo"] = row["memo"]
        except ValueError as exc:
            raise ValueError(f"line {row['line']}: {exc}") from exc
        totals[row["asset"]] = totals.get(row["asset"], 0) + units
        items.append(item)
    public = sum("memo" in item for item in items)
    if public:
        print(f"warning: public memos on chain: {public}; add the recipient's memo key as "
              "memo_to to encrypt them", file=sys.stderr)
    if not args.json:
        for asset_id, total in totals.items():
            count = sum(row["asset"] == asset_id for row in rows)
            print(f"{count} payments, {format_amount(total, assets[asset_id]['decimals'])} "
                  f"{assets[asset_id]['symbol']} in total")
    mode = "best_effort" if args.best_effort else "atomic"
    out = [{key: row[key] for key in ("name", "to", "amount", "asset") if row[key]} for row in rows]

    def show(tx_hash: str) -> None:
        if args.json:
            print(json.dumps({"hash": tx_hash, "mode": mode, "payments": out}, indent=2))
            return
        for row in out:
            state = ""
            if "paid" in row:
                state = f"paid    {row['transfer']}" if row["paid"] else f"FAILED  {row.get('code', '')}"
            print(f"  {row.get('name') or row['to']:<20} {row['amount']:>14} "
                  f"{assets[row['asset']]['symbol']:<6} {state}")

    if args.dry_run:
        show("")
        return 0
    tx = _signed_tx(args, types.TX_BATCH, {"items": items, "mode": mode})
    tx_hash = _send(args.url, tx)
    if not args.wait:
        if args.json:
            show(tx_hash)
        else:
            print(tx_hash)
        return 0
    if not args.json:
        print(tx_hash)
    try:
        receipt = _await_receipt(args.url, tx_hash)
    except ValueError as exc:
        raise ValueError(f"{exc}\n{_unclear(tx)}") from exc
    if not receipt["success"] and not receipt.get("fee"):
        raise ValueError(f"not paid yet: {receipt.get('code')} {receipt.get('error')}\n{_unclear(tx)}")
    for row in out:
        row["paid"] = False
    for event in receipt.get("events") or []:
        attrs = event["attrs"]
        if event["type"] != "batch_item":
            continue
        row = out[int(attrs["index"])]
        if attrs.get("code"):
            row["code"] = attrs["code"]
        if receipt["success"] and attrs["success"] == "true":
            row["paid"], row["transfer"] = True, attrs["transfer"]
    show(tx_hash)
    if not receipt["success"]:
        print(f"nothing was paid: {receipt.get('code')} {receipt.get('error')}", file=sys.stderr)
        return 1
    unpaid = sum(not row["paid"] for row in out)
    if unpaid:
        print(f"{unpaid} of {len(out)} payments failed; fix those rows and pay them from a new file",
              file=sys.stderr)
    return 1 if unpaid else 0


def _asset_optional(url: str, asset_id: str) -> dict | None:
    with _client(url) as client:
        response = client.get(f"/v1/assets/{asset_id}")
        if response.status_code == 404:
            return None
        if response.status_code >= 300:
            raise SystemExit(_fail(response))
        return response.json()


def _simulate(url: str, tx: types.Tx) -> dict:
    with _client(url) as client:
        response = client.post(
            "/v1/transactions/simulate", content=cbor.encode(tx.to_cbor()),
            headers={"Content-Type": "application/cbor"},
        )
        if response.status_code >= 300:
            try:
                return {"code": response.json()["error"]["code"]}
            except (ValueError, KeyError, TypeError):
                raise SystemExit(_fail(response)) from None
        return response.json()


def cmd_preview(args: argparse.Namespace) -> int:
    uri = _apply_uri(args)
    _resolve_refund(args)
    uri = _resolve_intent(args, uri)
    if not (args.to and args.asset and args.amount):
        raise SystemExit("--to, --asset, and --amount are required without --uri")
    validate_address(args.to, args.network)
    asset = _asset_optional(args.url, args.asset)
    decimals = asset["decimals"] if asset else 8
    units = parse_amount(args.amount, decimals)
    payload = _transfer_payload(args, units)
    expires = uri.expires if uri and uri.expires else None
    tx = _signed_tx(args, types.TX_TRANSFER, payload, expires)
    receipt = _simulate(args.url, tx)
    kp = _wallet_key(args)
    fee = receipt.get("fee", 0)  # charged even when the transfer fails
    result = preview.build(preview.Input(
        network=args.network, signer=kp.address, to=args.to, asset=args.asset,
        symbol=asset["symbol"] if asset else "", decimals=decimals,
        amount=units, fee=fee, memo=args.memo,
        public_memo=bool(args.memo and not args.memo_to),
        asset_known=asset is not None, known=args.known,
        simulated=True, code=receipt.get("code", ""),
    ))
    if args.json:
        payload = {
            "network": result.network, "signer": result.signer, "to": result.to,
            "asset": result.asset, "amount": result.amount, "fee": result.fee,
            "warnings": result.warnings, "ok": result.ok,
        }
        if result.memo:
            payload["memo"] = result.memo
        print(json.dumps(payload, indent=2))
    else:
        print(result.summary())
    return 0


def cmd_memo_pub(args: argparse.Namespace) -> int:
    kp = _wallet_key(args)
    print(memo_codec.public_key(kp.private).hex())
    return 0


def _memo_recipient(flag: str, value: str) -> bytes:
    """Decode a recipient memo key, warning when it is the older kind that does
    not protect against a future quantum computer."""
    key = bytes.fromhex(value)
    if len(key) == memo_codec.LEGACY_PUBLIC_KEY_SIZE:
        print(f"warning: {flag} is an older key without post-quantum protection; "
              "ask the recipient for a new one", file=sys.stderr)
    return key


def cmd_memo_seal(args: argparse.Namespace) -> int:
    print(memo_codec.seal(_memo_recipient("--recipient", args.recipient), args.text.encode()).hex())
    return 0


def cmd_memo_open(args: argparse.Namespace) -> int:
    sealed = args.sealed
    if args.transfer:
        if not types.valid_transfer_ref(args.transfer):
            raise ValueError("--transfer must be a transaction hash, or hash:index for a batch item")
        transfer = _get(args.url, f"/v1/transfers/{args.transfer}")
        sealed = transfer.get("memo_enc")
        if not sealed:
            if not transfer.get("memo"):
                raise ValueError("this payment has no memo, or the node no longer keeps its block")
            print(transfer["memo"])
            return 0
    try:
        raw = bytes.fromhex(sealed)
    except ValueError:
        raw = base64.b64decode(sealed, validate=True)
    kp = _wallet_key(args)
    print(memo_codec.open_memo(kp.private, raw).decode())
    return 0


def cmd_uri_parse(args: argparse.Namespace) -> int:
    payment = paymenturi.parse(args.uri)
    if args.json:
        print(json.dumps({
            "scheme": payment.scheme, "network": payment.network, "to": payment.to,
            "asset": payment.asset, "amount": payment.amount, "memo": payment.memo,
            "expires": payment.expires, "warnings": payment.warnings,
            "intent": payment.intent,
            "canonical": str(payment),
        }, indent=2))
    else:
        print(payment.summary())
    return 0


def cmd_uri_build(args: argparse.Namespace) -> int:
    from urllib.parse import quote_plus

    raw = (
        f"{args.scheme}:{args.to}?network={quote_plus(args.network)}"
        f"&asset={quote_plus(args.asset)}&amount={quote_plus(args.amount)}"
    )
    payment = paymenturi.parse(raw)
    payment.memo, payment.expires, payment.intent = args.memo, args.expires, args.intent
    if args.memo or args.expires or args.intent:
        paymenturi.parse(str(payment))
    print(str(payment))
    return 0


def cmd_webhook_keygen(args: argparse.Namespace) -> int:
    import secrets

    from . import webhook as webhook_codec

    seed = secrets.token_bytes(32)
    signer = webhook_codec.Signer(seed)
    print(f"seed:       {seed.hex()}\npublic_key: {signer.public_key}")
    return 0


def cmd_connector_negotiate(args: argparse.Namespace) -> int:
    from . import connector as connector_codec

    with open(args.file, encoding="utf-8") as handle:
        raw = json.load(handle)
    spec = raw.get("adapter") or {}
    request = raw.get("request") or {}

    class Static:
        def name(self) -> str:
            return str(spec.get("name") or "")

        def versions(self) -> tuple[int, ...]:
            return tuple(spec.get("versions") or ())

        def assets(self) -> tuple[str, ...]:
            return tuple(spec.get("assets") or ())

        def health(self) -> connector_codec.Health:
            return connector_codec.Health(
                str(spec.get("health") or connector_codec.HEALTHY), str(spec.get("detail") or "")
            )

    try:
        session = connector_codec.negotiate(
            Static(),
            connector_codec.Request(
                tuple(request.get("versions") or ()),
                tuple(request.get("assets") or ()),
                str(request.get("network") or ""),
            ),
        )
    except connector_codec.ConnectorError as exc:
        raise ValueError(f"{exc.code}: {exc}") from exc
    print(json.dumps({
        "connector": session.connector, "version": session.version,
        "assets": list(session.assets), "network": session.network,
    }, indent=2))
    return 0


def cmd_connector_settle(args: argparse.Namespace) -> int:
    from . import settle as settle_codec

    with open(args.config, encoding="utf-8") as handle:
        config = settle_codec.Config.load(handle.read())
    with open(args.file, "rb") as handle:
        raw = handle.read()
    wallet = sdk.Wallet(_wallet_key(args))
    with sdk.Client(args.url) as client:
        journal = settle_codec.Journal(
            args.journal or args.config.removesuffix(".json") + ".payments"
        )
        pipeline = settle_codec.Pipeline(
            config, wallet, client, max_fee=args.max_fee, journal=journal,
        )
        try:
            result = pipeline.settle(raw)
        except (settle_codec.SettleError, assetmap.AssetMapError,
                connector_limits.LimitsError) as exc:
            raise ValueError(str(exc)) from exc
    print(json.dumps({
        "hash": result.hash, "end_to_end_id": result.end_to_end_id,
        "asset": result.asset, "amount": result.amount, "to": result.to,
        "reservation": result.reservation,
        **({"duplicate": True} if result.duplicate else {}),
    }, indent=2))
    return _wait_for_receipt(args.url, result.hash) if args.wait else 0


def cmd_faucet(args: argparse.Namespace) -> int:
    result = _post(args.url, "/v1/faucet", {"address": args.address})
    print(result["hash"])
    return _wait_for_receipt(args.url, result["hash"]) if args.wait else 0


def cmd_asset_list(args: argparse.Namespace) -> int:
    for asset in _get(args.url, "/v1/assets")["items"]:
        print(
            f"{asset['id']:<24} {asset['symbol']:<8} supply={asset['supply']} "
            f"policy={asset['policy']} decimals={asset['decimals']}"
        )
    return 0


def cmd_asset_register(args: argparse.Namespace) -> int:
    asset_id = types.asset_id(args.symbol, args.network)
    payload = {
        "asset": {
            "id": asset_id, "class": args.asset_class, "symbol": args.symbol.upper(),
            "name": args.name, "decimals": args.decimals, "policy": args.policy,
            "max_supply": args.max_supply, "issuer": "", "registered": 0, "meta": {},
        }
    }
    return _submit(args.url, _signed_tx(args, types.TX_REGISTER_ASSET, payload), args.wait)


def _channel_group_path(channel: str) -> str:
    from urllib.parse import quote

    return f"/v1/channels/{quote(channel, safe='')}/group"


_GROUP_MEMBER_ID = re.compile(r"[A-Za-z0-9_.:@-]{1,128}")


def _group_token(member: mls.Member) -> str:
    return f"{member.id}={member.identity.hex()}={member.key.hex()}"


def _parse_group_token(token: str) -> mls.Member:
    parts = token.strip().split("=", 2)
    if len(parts) != 3:
        raise ValueError("--member must be id=identity-hex=memo-key-hex (from keygen)")
    if _GROUP_MEMBER_ID.fullmatch(parts[0]) is None:
        raise ValueError("member id must be 1-128 letters, digits, or ._:@-")
    try:
        identity = bytes.fromhex(parts[1])
        key = bytes.fromhex(parts[2])
    except ValueError as exc:
        raise ValueError("--member identity and memo key must be hex") from exc
    if len(identity) != 32:
        raise ValueError("--member identity must be 32 bytes")
    try:
        memo_codec.check_public_key(key)
    except memo_codec.MemoError as exc:
        raise ValueError("--member memo key is not a valid key (copy it from keygen)") from exc
    return mls.Member(parts[0], identity, key)


def _write_secret(path: str, value: Any) -> None:
    descriptor = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(descriptor, "w", encoding="utf-8") as handle:
        json.dump(value, handle, indent=2)
    os.chmod(path, 0o600)


def _read_json_file(path: str) -> Any:
    with open(path, encoding="utf-8") as handle:
        return json.load(handle)


def _group_state_path(channel: str, member: str) -> str:
    safe = channel.replace("/", "_").replace("\\", "_").replace(" ", "_")
    return f"{safe}-{member}.group"


def _load_group_state(path: str) -> tuple[dict[str, Any], mls.Group]:
    state = _read_json_file(path)
    seed = base64.b64decode(state["memo_seed"])
    view = mls.restore(mls.state_from_json(state["view"]), state["member"], seed)
    return state, view


def cmd_channel_group_keygen(args: argparse.Namespace) -> int:
    if _GROUP_MEMBER_ID.fullmatch(args.id) is None:
        raise ValueError("--id must be 1-128 letters, digits, or ._:@-")
    private = Ed25519PrivateKey.generate()
    identity = private.private_bytes_raw()
    memo_seed = os.urandom(32)
    path = args.out or f"{args.id}.key"
    _write_secret(
        path,
        {
            "id": args.id,
            "identity": base64.b64encode(identity).decode(),
            "memo_seed": base64.b64encode(memo_seed).decode(),
        },
    )
    member = mls.Member(args.id, private.public_key().public_bytes_raw(), memo_codec.public_key(memo_seed))
    print(_group_token(member))
    print(f"wrote {path} (keep it private)", file=sys.stderr)
    return 0


def cmd_channel_group_create(args: argparse.Namespace) -> int:
    members = [_parse_group_token(token) for token in args.member]
    group = mls.new(args.channel, members)
    document = _post(args.url, _channel_group_path(args.channel), mls.document_json(group.document()))
    print(json.dumps(document, indent=2))
    return 0


def cmd_channel_group_join(args: argparse.Namespace) -> int:
    keys = _read_json_file(args.key)
    if keys.get("id") != args.id:
        raise ValueError(f"{args.key} holds the key for {keys.get('id')!r}, not {args.id!r}")
    seed = base64.b64decode(keys["memo_seed"])
    document = mls.document_from_json(_get(args.url, _channel_group_path(args.channel)))
    path = args.state or _group_state_path(args.channel, args.id)
    # Re-running join catches up and keeps epochs this member already saw.
    secrets: dict[int, bytes] = {}
    try:
        prior = _read_json_file(path)
        if prior.get("member") == args.id and prior["view"]["doc"]["group"] == args.channel:
            secrets = mls.state_from_json(prior["view"]).secrets
    except (OSError, ValueError, KeyError, TypeError):
        secrets = {}
    view = mls.restore(mls.State(document, secrets), args.id, seed)
    _write_secret(
        path,
        {
            "member": args.id,
            "identity": keys["identity"],
            "memo_seed": keys["memo_seed"],
            "view": mls.state_json(view.state()),
        },
    )
    print(json.dumps({"group": view.id, "epoch": view.epoch, "member": args.id, "state": path}, indent=2))
    return 0


def cmd_channel_group_show(args: argparse.Namespace) -> int:
    print(json.dumps(_get(args.url, _channel_group_path(args.channel)), indent=2))
    return 0


def cmd_channel_group_commit(args: argparse.Namespace) -> int:
    state, view = _load_group_state(args.state)
    seed = base64.b64decode(state["memo_seed"])
    if args.action in (mls.ADD, mls.UPDATE):
        change = _parse_group_token(args.member)
    elif args.action == mls.REMOVE:
        if _GROUP_MEMBER_ID.fullmatch(args.member) is None:
            raise ValueError("--member must be a member id for remove")
        change = mls.Member(args.member, b"", b"")
    else:
        raise ValueError("--action must be add, remove, or update")
    signer = mls.Signer(state["member"], base64.b64decode(state["identity"]))
    commit = view.commit(args.action, change, signer)
    result = _post(
        args.url,
        _channel_group_path(view.id) + "/commits",
        {"commit": mls.commit_json(commit)},
    )
    view.apply(commit, state["member"], seed)
    state["view"] = mls.state_json(view.state())
    _write_secret(args.state, state)
    print(json.dumps(result, indent=2))
    return 0


def cmd_channel_group_seal(args: argparse.Namespace) -> int:
    _, view = _load_group_state(args.state)
    sealed = view.seal(args.text.encode())
    print(json.dumps({"ciphertext": base64.b64encode(sealed).decode(), "epoch": view.epoch}, indent=2))
    return 0


def cmd_channel_group_open(args: argparse.Namespace) -> int:
    _, view = _load_group_state(args.state)
    try:
        ciphertext = base64.b64decode(args.ciphertext, validate=True)
    except Exception as exc:
        raise ValueError("--ciphertext must be base64") from exc
    print(json.dumps({"plaintext": view.open(ciphertext).decode()}, indent=2))
    return 0


# --- parser ---


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="arne", description="AnoRebelNetwork node and client")
    parser.add_argument("--version", action="version", version=f"arne {__version__}")
    sub = parser.add_subparsers(dest="command", required=True)

    serve = sub.add_parser("serve", help="run a node and API server")
    serve.add_argument("--network", default="arne:devnet")
    serve.add_argument("--listen", default="127.0.0.1:8080")
    serve.add_argument("--data-dir", default=".arne-devnet")
    serve.add_argument("--mnemonic", default="")
    serve.add_argument("--hybrid-accounts", action="store_true",
                       help="accept hybrid accounts from genesis (new data directory only)")
    serve.add_argument("--block-interval", type=float, default=2.0)
    serve.add_argument("--ephemeral", action="store_true")
    serve.add_argument("--store", choices=["file", "rocksdb"], default="file")
    serve.add_argument("--log-level", default="info")
    serve.add_argument("--api-key", action="append", default=[], help="key=read,write[,admin]")
    serve.add_argument("--allow-origin", action="append", default=[],
        help="origin that may call the node from a browser; "
        "its host is also accepted as the node's own name")
    serve.add_argument("--rate-limit", type=int, default=200, help="requests per second per IP")
    serve.add_argument("--webhook", action="append", default=[], help="webhook endpoint URL")
    serve.add_argument("--webhook-key", default="", help="hex Ed25519 seed for webhooks")
    serve.add_argument("--workspace", default="", help="workspace roles file (enables role enforcement)")
    serve.add_argument("--audit-grants", default="", help="auditor grants file (requires --workspace)")
    serve.add_argument("--grpc-listen", default="", help="also serve the API over gRPC, e.g. 127.0.0.1:9091")
    serve.set_defaults(func=cmd_serve)

    devnet = sub.add_parser("devnet", help="alias for serve with devnet settings")
    devnet.add_argument("--network", default="arne:devnet")
    devnet.add_argument("--listen", default="127.0.0.1:8080")
    devnet.add_argument("--data-dir", default=".arne-devnet")
    devnet.add_argument("--mnemonic", default="")
    devnet.add_argument("--hybrid-accounts", action="store_true",
                       help="accept hybrid accounts from genesis (new data directory only)")
    devnet.add_argument("--block-interval", type=float, default=2.0)
    devnet.add_argument("--ephemeral", action="store_true")
    devnet.add_argument("--store", choices=["file", "rocksdb"], default="file")
    devnet.add_argument("--log-level", default="info")
    devnet.add_argument("--api-key", action="append", default=[], help="key=read,write[,admin]")
    devnet.add_argument("--allow-origin", action="append", default=[],
        help="origin that may call the node from a browser; "
        "its host is also accepted as the node's own name")
    devnet.add_argument("--rate-limit", type=int, default=200, help="requests per second per IP")
    devnet.add_argument("--webhook", action="append", default=[], help="webhook endpoint URL")
    devnet.add_argument("--webhook-key", default="", help="hex Ed25519 seed for webhooks")
    devnet.add_argument("--workspace", default="", help="workspace roles file (enables role enforcement)")
    devnet.add_argument("--audit-grants", default="", help="auditor grants file (requires --workspace)")
    devnet.add_argument("--grpc-listen", default="", help="also serve the API over gRPC, e.g. 127.0.0.1:9091")
    devnet.set_defaults(func=cmd_serve)

    wallet = sub.add_parser("wallet", help="offline key management")
    wallet_sub = wallet.add_subparsers(dest="wallet_command", required=True)
    new = wallet_sub.add_parser("new", help="generate a random mnemonic and address")
    new.add_argument("--network", default="arne:devnet")
    new.set_defaults(func=cmd_wallet_new)
    address = wallet_sub.add_parser("address", help="derive an address from a mnemonic")
    address.add_argument("--mnemonic", required=True)
    address.add_argument("--hybrid", action="store_true",
                         help="use the wallet's hybrid (Ed25519 + ML-DSA-65) account")
    address.add_argument("--index", type=int, default=0)
    address.add_argument("--network", default="arne:devnet")
    address.set_defaults(func=cmd_wallet_address)

    version_cmd = sub.add_parser("version", help="print the version and compatibility identifiers")
    version_cmd.add_argument("--json", action="store_true")
    version_cmd.set_defaults(func=cmd_version)

    status = sub.add_parser("status", help="node status")
    status.add_argument("--url", default=DEFAULT_URL)
    status.set_defaults(func=cmd_status)

    balance = sub.add_parser("balance", help="account balance")
    balance.add_argument("--address", required=True)
    balance.add_argument("--asset", required=True)
    balance.add_argument("--url", default=DEFAULT_URL)
    balance.set_defaults(func=cmd_balance)

    proof = sub.add_parser("proof", help="state proof for a namespaced key")
    proof.add_argument("--key", required=True)
    proof.add_argument("--url", default=DEFAULT_URL)
    proof.set_defaults(func=cmd_proof)

    def write_flags(command: argparse.ArgumentParser) -> None:
        command.add_argument("--mnemonic", required=True)
        command.add_argument("--hybrid", action="store_true",
                             help="use the wallet's hybrid (Ed25519 + ML-DSA-65) account")
        command.add_argument("--index", type=int, default=0)
        command.add_argument("--network", default="arne:devnet")
        command.add_argument("--fee-asset", default="")
        command.add_argument("--max-fee", type=int, default=10_000)
        command.add_argument("--url", default=DEFAULT_URL)
        command.add_argument("--wait", action="store_true")

    pay = sub.add_parser("pay", help="sign and submit a transfer")
    pay.add_argument("--to", default="")
    pay.add_argument("--asset", default="")
    pay.add_argument("--amount", default="")
    pay.add_argument("--memo", default="")
    pay.add_argument("--memo-to", default="", help="recipient memo public key (hex)")
    pay.add_argument("--uri", default="", help="arce:/arne: payment URI")
    pay.add_argument("--intent", default="", help="payment intent ID")
    pay.add_argument("--refund-of", default="", help="payment to refund: a transaction hash, or hash:index for a batch item")
    pay.add_argument("--yes", action="store_true", help="confirm the URI preview")
    write_flags(pay)
    pay.set_defaults(func=cmd_pay, network=None)

    batch = sub.add_parser("batch", help="pay many recipients from a CSV file in one transaction")
    batch.add_argument("--file", required=True, help="CSV file with a header row: to, amount, "
                       "and optionally asset, name, memo, memo_to")
    batch.add_argument("--asset", default="", help="asset for rows without one")
    batch.add_argument("--best-effort", action="store_true",
                       help="pay the rows that can be paid instead of all or nothing")
    batch.add_argument("--dry-run", action="store_true", help="check the file without paying")
    batch.add_argument("--json", action="store_true")
    write_flags(batch)
    batch.set_defaults(func=cmd_batch)

    preview_cmd = sub.add_parser("preview", help="show a transfer before signing")
    preview_cmd.add_argument("--to", default="")
    preview_cmd.add_argument("--asset", default="")
    preview_cmd.add_argument("--amount", default="")
    preview_cmd.add_argument("--memo", default="")
    preview_cmd.add_argument("--memo-to", default="", help="recipient memo public key (hex)")
    preview_cmd.add_argument("--uri", default="", help="arce:/arne: payment URI")
    preview_cmd.add_argument("--intent", default="", help="payment intent ID")
    preview_cmd.add_argument("--refund-of", default="", help="payment to refund: a transaction hash, or hash:index for a batch item")
    preview_cmd.add_argument("--known", action="append", default=[], help="trusted contact")
    preview_cmd.add_argument("--json", action="store_true")
    write_flags(preview_cmd)
    preview_cmd.set_defaults(func=cmd_preview, network=None)

    intent = sub.add_parser("intent", help="create, inspect, and link payment intents")
    intent_sub = intent.add_subparsers(dest="intent_command", required=True)
    intent_create = intent_sub.add_parser("create", help="create an on-chain request signed by the payee")
    intent_create.add_argument("--asset", required=True)
    intent_create.add_argument("--amount", required=True)
    intent_create.add_argument("--reference", required=True)
    intent_create.add_argument("--memo", default="")
    intent_create.add_argument("--expires", type=int, default=0, help="Unix expiry (0 means no expiry)")
    write_flags(intent_create)
    intent_create.set_defaults(func=cmd_intent_create)
    for name, function in (("show", cmd_intent_show), ("link", cmd_intent_link)):
        command = intent_sub.add_parser(name)
        command.add_argument("--id", required=True)
        command.add_argument("--network", default="arne:devnet")
        command.add_argument("--url", default=DEFAULT_URL)
        if name == "link":
            command.add_argument("--qr", default="", help="write a PNG QR code to a new file")
        command.set_defaults(func=function, to="", asset="", amount="", memo="")

    subscription = sub.add_parser("subscription", help="authorize and charge recurring payments")
    subscription_sub = subscription.add_subparsers(dest="subscription_command", required=True)
    subscription_create = subscription_sub.add_parser("create", help="authorize charges as the payer")
    subscription_create.add_argument("--payee", required=True)
    subscription_create.add_argument("--asset", required=True)
    subscription_create.add_argument("--amount-per-period", required=True)
    subscription_create.add_argument("--period", type=int, required=True, help="period length in seconds")
    subscription_create.add_argument("--total-cap", required=True)
    subscription_create.add_argument("--expires", type=int, default=0, help="Unix expiry (0 means no expiry)")
    write_flags(subscription_create)
    subscription_create.set_defaults(func=cmd_subscription_create)
    subscription_show = subscription_sub.add_parser("show", help="inspect a subscription")
    subscription_show.add_argument("--id", required=True)
    subscription_show.add_argument("--network", default="arne:devnet")
    subscription_show.add_argument("--url", default=DEFAULT_URL)
    subscription_show.set_defaults(func=cmd_subscription_show)
    for name, function in (("charge", cmd_subscription_charge), ("cancel", cmd_subscription_cancel)):
        command = subscription_sub.add_parser(name)
        command.add_argument("--id", required=True)
        if name == "charge":
            command.add_argument("--amount", default="", help="default: what this period allows")
        write_flags(command)
        command.set_defaults(func=function)


    escrow = sub.add_parser("escrow", help="create, inspect, release, and refund escrows")
    escrow_sub = escrow.add_subparsers(dest="escrow_command", required=True)
    escrow_create = escrow_sub.add_parser("create", help="lock funds for a beneficiary")
    escrow_create.add_argument("--beneficiary", required=True)
    escrow_create.add_argument("--arbiter", default="", help="arbiter address (default: payer)")
    escrow_create.add_argument("--asset", required=True)
    escrow_create.add_argument("--amount", required=True, help="human amount")
    escrow_create.add_argument("--timeout", type=int, required=True, help="refund-after Unix timestamp")
    write_flags(escrow_create)
    escrow_create.set_defaults(func=cmd_escrow_create)
    escrow_show = escrow_sub.add_parser("show", help="inspect an escrow")
    escrow_show.add_argument("--id", required=True)
    escrow_show.add_argument("--network", default="arne:devnet")
    escrow_show.add_argument("--url", default=DEFAULT_URL)
    escrow_show.set_defaults(func=cmd_escrow_show)
    for name in ("release", "refund"):
        command = escrow_sub.add_parser(name)
        command.add_argument("--id", required=True)
        write_flags(command)
        command.set_defaults(func=cmd_escrow_close)

    connector = sub.add_parser("connector", help="validate interoperability connector handshakes")
    connector_sub = connector.add_subparsers(dest="connector_command", required=True)
    connector_negotiate = connector_sub.add_parser(
        "negotiate", help="negotiate versions and assets from a handshake JSON file"
    )
    connector_negotiate.add_argument("--file", required=True, help="handshake JSON file")
    connector_negotiate.set_defaults(func=cmd_connector_negotiate)
    connector_settle = connector_sub.add_parser(
        "settle", help="settle one ISO 20022 pacs.008 message as a ledger transfer"
    )
    connector_settle.add_argument("--file", required=True, help="pacs.008 XML file")
    connector_settle.add_argument("--config", required=True, help="connector settlement config JSON")
    connector_settle.add_argument("--network", default="arne:devnet")
    connector_settle.add_argument("--mnemonic", required=True)
    connector_settle.add_argument("--hybrid", action="store_true",
                                  help="use the wallet's hybrid (Ed25519 + ML-DSA-65) account")
    connector_settle.add_argument("--index", type=int, default=0)
    connector_settle.add_argument(
        "--journal", default="",
        help="directory that records payments so none is made twice (default <config>.payments)",
    )
    connector_settle.add_argument("--max-fee", type=int, default=0)
    connector_settle.add_argument("--url", default=DEFAULT_URL)
    connector_settle.add_argument("--wait", action="store_true")
    connector_settle.set_defaults(func=cmd_connector_settle)

    channel = sub.add_parser("channel", help="manage a team channel's group")
    channel_sub = channel.add_subparsers(dest="channel_command", required=True)
    group = channel_sub.add_parser("group", help="manage the channel's MLS group")
    group_sub = group.add_subparsers(dest="group_command", required=True)
    group_keygen = group_sub.add_parser("keygen", help="create a member key pair and print its public token")
    group_keygen.add_argument("--id", required=True, help="member id")
    group_keygen.add_argument("--out", default="", help="key file (default <id>.key)")
    group_keygen.set_defaults(func=cmd_channel_group_keygen)
    group_create = group_sub.add_parser("create", help="create the group from member public tokens")
    group_create.add_argument("--channel", required=True, help="channel label")
    group_create.add_argument("--member", action="append", required=True, help="member token from keygen (repeatable)")
    group_create.add_argument("--url", default=DEFAULT_URL)
    group_create.set_defaults(func=cmd_channel_group_create)
    group_join = group_sub.add_parser("join", help="fetch the group and keep this member's keys locally")
    group_join.add_argument("--channel", required=True, help="channel label")
    group_join.add_argument("--id", required=True, help="member id")
    group_join.add_argument("--key", required=True, help="key file from keygen")
    group_join.add_argument("--state", default="", help="state file (default <channel>-<id>.group)")
    group_join.add_argument("--url", default=DEFAULT_URL)
    group_join.set_defaults(func=cmd_channel_group_join)
    group_show = group_sub.add_parser("show", help="show the public member list and current epoch")
    group_show.add_argument("--channel", required=True, help="channel label")
    group_show.add_argument("--url", default=DEFAULT_URL)
    group_show.set_defaults(func=cmd_channel_group_show)
    group_commit = group_sub.add_parser("commit", help="add, remove, or rotate a member and advance the epoch")
    group_commit.add_argument("--state", required=True, help="state file from join")
    group_commit.add_argument("--action", required=True, help="add, remove, or update")
    group_commit.add_argument("--member", required=True, help="member token for add/update, member id for remove")
    group_commit.add_argument("--url", default=DEFAULT_URL)
    group_commit.set_defaults(func=cmd_channel_group_commit)
    group_seal = group_sub.add_parser("seal", help="encrypt text under the current epoch key")
    group_seal.add_argument("--state", required=True, help="state file from join")
    group_seal.add_argument("--text", required=True)
    group_seal.set_defaults(func=cmd_channel_group_seal)
    group_open = group_sub.add_parser("open", help="decrypt a ciphertext from any epoch this member holds")
    group_open.add_argument("--state", required=True, help="state file from join")
    group_open.add_argument("--ciphertext", required=True, help="base64 ciphertext")
    group_open.set_defaults(func=cmd_channel_group_open)

    migrate = sub.add_parser("migrate", help="inspect or migrate the on-disk schema")
    migrate.add_argument("--data-dir", required=True)
    migrate.add_argument("--to", type=int, default=SCHEMA_VERSION)
    migrate.add_argument("--status", action="store_true")
    migrate.set_defaults(func=cmd_migrate)

    memo = sub.add_parser("memo", help="opt-in encrypted memos")
    memo_sub = memo.add_subparsers(dest="memo_command", required=True)
    memo_pub = memo_sub.add_parser("pub", help="print your memo public key")
    memo_pub.add_argument("--mnemonic", required=True)
    memo_pub.add_argument("--hybrid", action="store_true",
                          help="use the wallet's hybrid (Ed25519 + ML-DSA-65) account")
    memo_pub.add_argument("--index", type=int, default=0)
    memo_pub.add_argument("--network", default="arne:devnet")
    memo_pub.set_defaults(func=cmd_memo_pub)
    memo_seal = memo_sub.add_parser("seal", help="encrypt memo text to a recipient key")
    memo_seal.add_argument("--recipient", required=True, help="memo public key (hex)")
    memo_seal.add_argument("--text", required=True)
    memo_seal.set_defaults(func=cmd_memo_seal)
    memo_open = memo_sub.add_parser("open", help="decrypt a sealed memo")
    memo_open.add_argument("--mnemonic", required=True)
    memo_open.add_argument("--hybrid", action="store_true",
                           help="use the wallet's hybrid (Ed25519 + ML-DSA-65) account")
    memo_open.add_argument("--index", type=int, default=0)
    memo_open.add_argument("--network", default="arne:devnet")
    memo_source = memo_open.add_mutually_exclusive_group(required=True)
    memo_source.add_argument("--sealed", default="", help="hex or base64")
    memo_source.add_argument("--transfer", default="", help="payment to read the memo from: a "
                             "transaction hash, or hash:index for a batch item")
    memo_open.add_argument("--url", default=DEFAULT_URL)
    memo_open.set_defaults(func=cmd_memo_open)

    uri = sub.add_parser("uri", help="parse and build payment URIs")
    uri_sub = uri.add_subparsers(dest="uri_command", required=True)
    uri_parse = uri_sub.add_parser("parse", help="validate a payment URI")
    uri_parse.add_argument("--uri", required=True)
    uri_parse.add_argument("--json", action="store_true")
    uri_parse.set_defaults(func=cmd_uri_parse)
    uri_build = uri_sub.add_parser("build", help="build a canonical payment URI")
    uri_build.add_argument("--scheme", default="arce")
    uri_build.add_argument("--network", default="arne:devnet")
    uri_build.add_argument("--to", required=True)
    uri_build.add_argument("--asset", required=True)
    uri_build.add_argument("--amount", required=True)
    uri_build.add_argument("--memo", default="")
    uri_build.add_argument("--intent", default="", help="payment intent ID")
    uri_build.add_argument("--expires", type=int, default=0)
    uri_build.set_defaults(func=cmd_uri_build)

    webhook = sub.add_parser("webhook", help="webhook signing keys")
    webhook_sub = webhook.add_subparsers(dest="webhook_command", required=True)
    webhook_keygen = webhook_sub.add_parser("keygen", help="generate a signing seed")
    webhook_keygen.set_defaults(func=cmd_webhook_keygen)

    faucet = sub.add_parser("faucet", help="request devnet funds")
    faucet.add_argument("--address", required=True)
    faucet.add_argument("--url", default=DEFAULT_URL)
    faucet.add_argument("--wait", action="store_true")
    faucet.set_defaults(func=cmd_faucet)

    stake_parser = sub.add_parser("stake", help="bond, unbond, and delegate native ARCE")
    stake_sub = stake_parser.add_subparsers(dest="stake_command", required=True)
    for name, help_text in (
        ("bond", "lock native ARCE to gain voting power"),
        ("unbond", "start unbonding native ARCE"),
    ):
        command = stake_sub.add_parser(name, help=help_text)
        command.add_argument("--amount", required=True, help="human amount")
        write_flags(command)
        command.set_defaults(func=cmd_stake_amount)
    stake_delegate = stake_sub.add_parser("delegate", help="point your stake at another voter")
    stake_delegate.add_argument("--delegate", default="", help="address to vote for (empty clears)")
    write_flags(stake_delegate)
    stake_delegate.set_defaults(func=cmd_stake_delegate)
    stake_withdraw = stake_sub.add_parser("withdraw", help="claim released unbonded stake")
    write_flags(stake_withdraw)
    stake_withdraw.set_defaults(func=cmd_stake_withdraw)

    gov_parser = sub.add_parser("governance", help="read and drive on-chain proposals")
    gov_sub = gov_parser.add_subparsers(dest="governance_command", required=True)
    gov_params = gov_sub.add_parser("params", help="print governance parameters")
    gov_params.add_argument("--url", default=DEFAULT_URL)
    gov_params.set_defaults(func=cmd_governance_params)
    gov_list = gov_sub.add_parser("proposals", help="list proposals")
    gov_list.add_argument("--status", default="", help="filter by lifecycle state")
    gov_list.add_argument("--limit", type=int, default=50)
    gov_list.add_argument("--cursor", default="")
    gov_list.add_argument("--order", default="desc")
    gov_list.add_argument("--url", default=DEFAULT_URL)
    gov_list.set_defaults(func=cmd_governance_proposals)
    gov_show = gov_sub.add_parser("show", help="inspect one proposal")
    gov_show.add_argument("--id", required=True)
    gov_show.add_argument("--network", default="arne:devnet")
    gov_show.add_argument("--url", default=DEFAULT_URL)
    gov_show.set_defaults(func=cmd_governance_show)
    gov_submit = gov_sub.add_parser("submit", help="open a proposal as its proposer")
    gov_submit.add_argument("--kind", default="parameter")
    gov_submit.add_argument("--title", default="")
    gov_submit.add_argument("--deposit", required=True, help="human deposit amount")
    gov_submit.add_argument("--activation-height", type=int, default=0)
    gov_submit.add_argument(
        "--action", action="append", default=[],
        help='action JSON, e.g. \'{"type":"set_parameter","params":{"name":"base_fee","value":2}}\'',
    )
    write_flags(gov_submit)
    gov_submit.set_defaults(func=cmd_governance_submit)
    gov_vote = gov_sub.add_parser("vote", help="cast a ballot as a bonded voter")
    gov_vote.add_argument("--id", required=True)
    gov_vote.add_argument("--option", default="yes")
    write_flags(gov_vote)
    gov_vote.set_defaults(func=cmd_governance_vote)
    for name, help_text in (
        ("queue", "start the timelock of a passed proposal"),
        ("execute", "execute a timelocked proposal"),
        ("cancel", "cancel your own proposal"),
    ):
        command = gov_sub.add_parser(name, help=help_text)
        command.add_argument("--id", required=True)
        write_flags(command)
        command.set_defaults(func=cmd_governance_lifecycle)

    asset = sub.add_parser("asset", help="asset registry")
    asset_sub = asset.add_subparsers(dest="asset_command", required=True)
    listing = asset_sub.add_parser("list")
    listing.add_argument("--url", default=DEFAULT_URL)
    listing.set_defaults(func=cmd_asset_list)
    register = asset_sub.add_parser("register")
    register.add_argument("--symbol", required=True)
    register.add_argument("--name", required=True)
    register.add_argument("--decimals", type=int, default=2)
    register.add_argument("--policy", default="capped")
    register.add_argument("--max-supply", type=int, default=0)
    register.add_argument("--class", dest="asset_class", default="fiat")
    write_flags(register)
    register.set_defaults(func=cmd_asset_register)

    return parser


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    try:
        return args.func(args)
    except (ValueError, ledger.LedgerError, mls.MlsError, types.ValidationError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
