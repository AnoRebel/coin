"""FastAPI surface: REST /v1, JSON-RPC 2.0, and SSE events.

Response shapes mirror internal/api so client integrations work against either
node implementation.
"""

from __future__ import annotations

import asyncio
import base64
import binascii
import hashlib
import hmac
import ipaddress
import json
import os
import re
import threading
import time
from collections.abc import AsyncIterator, Callable
from dataclasses import asdict, dataclass, field
from pathlib import Path
from queue import Empty
from typing import Any
from urllib.parse import urlsplit

from fastapi import FastAPI, Header, Query, Request
from fastapi.concurrency import run_in_threadpool
from fastapi.responses import JSONResponse, Response, StreamingResponse

from . import access, cbor, ledger, mls, smt, types
from . import channel as messaging
from . import workspace as ws
from .address import decode_address
from .node import ConsensusError, Node

MAX_BODY = 2 << 20
API_VERSION = "v1"
IDEMPOTENCY_TTL = 24 * 3600
# Heartbeats on the transaction stream, well inside the 30 s a client waits
# before calling a stream stale.
HEARTBEAT_EVERY = 10.0
# Stops nginx-style proxies from buffering event streams.
_SSE_HEADERS = {"Cache-Control": "no-cache", "X-Accel-Buffering": "no"}
# Browsers report an EventSource open only once body bytes arrive, so every
# stream starts with this frame; it also sets the reconnect delay.
_SSE_OPEN = "retry: 3000\n\n"
IDEMPOTENCY_LIMIT = 10_000
# One caller's share, so nobody can fill the cache for everyone else.
IDEMPOTENCY_SHARES = 10
# Open event streams, in total and per caller.
MAX_STREAMS = 4096
MAX_STREAMS_PER_CALLER = 256
MAX_RPC_BATCH = 50
_IDEMPOTENCY_KEY = re.compile(r"[A-Za-z0-9_.:-]{1,128}")
_PROPOSAL_ID = re.compile(r"[0-9a-f]{32}")
GOVERNANCE_STATUSES = {
    "deposit", "voting", "passed", "rejected", "timelock", "executed", "cancelled", "failed",
}


class ApiError(Exception):
    def __init__(self, status: int, code: str, message: str, **details: Any) -> None:
        super().__init__(message)
        self.details = details
        self.status = status
        self.code = code
        self.message = message


def _event_cursor(stream: str, raw: str) -> tuple[int, int]:
    """Parse a resume cursor. Transaction cursors carry an in-block index."""
    if not raw:
        return 0, -1
    height_part, has_index, index_part = raw.partition("-")
    try:
        height = int(height_part)
        if height < 0:
            raise ValueError
        index = -1
        if has_index:
            if stream != "transactions":
                raise ValueError
            index = int(index_part)
            if index < 0:
                raise ValueError
        return height, index
    except ValueError:
        raise ApiError(
            400, "INVALID_ARGUMENT",
            "cursor must be a block height or <height>-<transaction-index>",
        ) from None


def block_event(block: ledger.Block) -> dict[str, Any]:
    return {
        "type": "block", "height": block.height, "time": block.time,
        "hash": block.hash(), "tx_hashes": list(block.tx_hashes),
    }


@dataclass
class ApiConfig:
    api_keys: dict[str, list[str]] = field(default_factory=dict)
    allowed_origins: list[str] = field(default_factory=list)
    rate_limit: int = 0  # requests per second per IP; 0 disables
    devnet: bool = False
    workspace: ws.Workspace | None = None
    audit_grants: access.Registry | None = None
    channels: messaging.Store | None = None
    groups_dir: str = ""
    # Shared with this process's gRPC server (arne.grpcapi), which forwards
    # each call over loopback. Only a request carrying this secret may name
    # the real caller in X-Arne-Peer, so rate limits stay per caller.
    peer_secret: str = ""


def _canonical_body(body: bytes) -> bytes:
    """The form a JSON body is fingerprinted in for idempotency: key order and
    whitespace do not change a request (mirrors canonicalBody in Go)."""
    stripped = body.strip()
    if not stripped or stripped[:1] not in (b"{", b"["):
        return body
    try:
        value = json.loads(stripped)
    except ValueError:
        return body
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=False).encode()


def error_response(status: int, code: str, message: str, **details: Any) -> JSONResponse:
    return JSONResponse(
        {"error": {"code": code, "message": message, **details}}, status_code=status
    )


def _find_api_error(exc: BaseException) -> ApiError | None:
    if isinstance(exc, ApiError):
        return exc
    if isinstance(exc, BaseExceptionGroup):
        for sub in exc.exceptions:
            found = _find_api_error(sub)
            if found is not None:
                return found
    return None


def _allowed_origin(request: Request, origin: str, allowed: list[str]) -> bool:
    if origin in allowed:
        return True
    scheme = "https" if request.url.scheme == "https" else "http"
    proto = request.headers.get("x-forwarded-proto", "")
    if proto in ("http", "https"):
        scheme = proto
    return origin == f"{scheme}://{request.headers.get('host', '')}"


def _host_allowed(request: Request, origins: list[str]) -> bool:
    """Whether the Host header is an IP address, localhost, or the host of one of
    the origins. Away from loopback it may also be a name that no website on the
    internet can own, because containers and clusters use them (mirrors
    hostcheck.Allowed in Go)."""
    host = request.headers.get("host", "")
    if any(c in host for c in "/?#@%"):
        return False
    try:
        name = urlsplit(f"//{host}").hostname or ""
    except ValueError:
        return False
    name = name.removesuffix(".")
    if name in ("", "localhost") or name.endswith(".localhost") or _is_ip(name):
        return True
    server = (request.scope.get("server") or ("",))[0]
    loopback = _is_ip(server) and ipaddress.ip_address(server).is_loopback
    if not loopback and ("." not in name or name.endswith((".local", ".internal", ".svc"))):
        return True
    return any(urlsplit(origin).hostname == name for origin in origins)


def _is_ip(value: str) -> bool:
    try:
        ipaddress.ip_address(value)
        return True
    except ValueError:
        return False


class BodyLimitMiddleware:
    """Refuse an oversized declared body, or stop reading once the stream
    passes MAX_BODY. Raising from receive covers chunked bodies too."""

    def __init__(self, app: Any) -> None:
        self.app = app

    async def __call__(self, scope: dict[str, Any], receive: Any, send: Any) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return
        declared = None
        for name, value in scope.get("headers") or []:
            if name.lower() == b"content-length":
                try:
                    declared = int(value)
                except ValueError:
                    declared = None
        if declared is not None and declared > MAX_BODY:
            response = error_response(413, "BODY_TOO_LARGE", "request body above 2 MiB")
            await response(scope, receive, send)
            return
        seen = 0

        async def limited_receive() -> Any:
            nonlocal seen
            message = await receive()
            if message["type"] == "http.request":
                seen += len(message.get("body", b""))
                if seen > MAX_BODY:
                    raise ApiError(413, "BODY_TOO_LARGE", "request body above 2 MiB")
            return message

        started = False

        async def tracked_send(message: dict[str, Any]) -> None:
            nonlocal started
            if message["type"] == "http.response.start":
                started = True
            await send(message)

        try:
            await self.app(scope, limited_receive, tracked_send)
        except BaseException as exc:  # noqa: BLE001 - unwrap errors from concurrent body checks
            api_error = _find_api_error(exc)
            if api_error is not None and not started:
                await error_response(
                    api_error.status, api_error.code, api_error.message
                )(scope, receive, send)
                return
            raise


def _status_for(code: str) -> int:
    if code == ledger.UNAUTHORIZED:
        return 403
    if code in (ledger.ESCROW_NOT_FOUND, ledger.UNKNOWN_ASSET, ledger.REFUND_NOT_FOUND):
        return 404
    if code == ledger.LIMIT_EXCEEDED:
        return 429
    if code == ledger.MEMPOOL_CONFLICT:
        return 409
    return 400


def proof_view(proof) -> dict[str, Any]:
    out = {
        "key": proof.key,
        "value": proof.value.hex() if proof.value is not None else "",
        "included": proof.value is not None,
        "depth": proof.depth,
        "terminal": proof.terminal.hex(),
        "siblings": [sibling.hex() for sibling in proof.siblings],
    }
    if proof.value is None and proof.terminal != smt.EMPTY:
        out["leaf_path"] = proof.leaf_path.hex()
        out["leaf_value"] = proof.leaf_value.hex()
    return out


def asset_view(asset: types.Asset, supply: int, burned: int) -> dict[str, Any]:
    return {
        "id": asset.id, "class": asset.asset_class, "symbol": asset.symbol,
        "name": asset.name, "decimals": asset.decimals, "policy": asset.policy,
        "max_supply": asset.max_supply, "issuer": asset.issuer,
        "metadata": asset.metadata, "registered": asset.registered,
        "supply": supply, "burned": burned,
    }


def _tx_bytes(body: bytes) -> bytes:
    body = body.strip()
    if not body:
        raise ApiError(400, "INVALID_ARGUMENT", "empty body")
    if body[:1] == b"{":
        try:
            wrapper = json.loads(body)
        except json.JSONDecodeError as exc:
            raise ApiError(400, "INVALID_ARGUMENT", "invalid JSON body") from exc
        raw = wrapper.get("tx") if isinstance(wrapper, dict) else None
        if not isinstance(raw, str) or not raw:
            raise ApiError(400, "INVALID_ARGUMENT", "tx field required")
        try:
            return base64.b64decode(raw, validate=True)
        except (binascii.Error, ValueError):
            try:
                return bytes.fromhex(raw)
            except ValueError as exc:
                raise ApiError(400, "INVALID_ARGUMENT", "tx must be base64 or hex") from exc
    return body


async def _read_body(request: Request) -> bytes:
    body = await request.body()
    if len(body) > MAX_BODY:
        raise ApiError(413, "BODY_TOO_LARGE", "request body above 2 MiB")
    return body


MAX_LIMITER_ENTRIES = 65536


class RateLimiter:
    def __init__(
        self, rate: int, burst: int | None = None,
        now: Callable[[], float] | None = None,
    ) -> None:
        self.rate = float(rate)
        self.burst = float(rate * 2 if burst is None else burst)
        self._now = now or time.monotonic
        self._lock = threading.Lock()
        self._buckets: dict[str, tuple[float, float]] = {}

    def allow(self, key: str) -> bool:
        now = self._now()
        with self._lock:
            def sweep() -> None:
                while self._buckets:
                    oldest_key = next(iter(self._buckets))
                    _, last = self._buckets[oldest_key]
                    if (now - last) * self.rate < self.burst:
                        break
                    del self._buckets[oldest_key]

            existing = self._buckets.pop(key, None)
            if existing is not None:
                tokens, last = existing
                tokens = min(self.burst, tokens + (now - last) * self.rate)
                if tokens < 1:
                    self._buckets[key] = (tokens, now)
                    sweep()
                    return False
                self._buckets[key] = (tokens - 1, now)
                sweep()
                return True
            sweep()
            while len(self._buckets) >= MAX_LIMITER_ENTRIES:
                del self._buckets[next(iter(self._buckets))]
            if self.burst < 1:
                self._buckets[key] = (self.burst, now)
                return False
            self._buckets[key] = (self.burst - 1, now)
            return True


def create_app(node: Node, config: ApiConfig | None = None) -> FastAPI:
    config = config or ApiConfig()
    limiter = RateLimiter(config.rate_limit) if config.rate_limit > 0 else None
    channels = config.channels or messaging.Store(retention=24 * 3600)
    # Channel groups hold no secrets, so the node can store them. A corrupt
    # file fails closed: every group route answers 500 until it is fixed.
    groups_dir = Path(config.groups_dir) if config.groups_dir else None
    groups: dict[str, mls.Document] = {}
    groups_error: Exception | None = None
    if groups_dir is not None:
        try:
            groups_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
            for path in sorted(groups_dir.iterdir()):
                if path.suffix != ".json":
                    continue
                channel = bytes.fromhex(path.stem).decode()
                doc = mls.document_from_json(json.loads(path.read_text(encoding="utf-8")))
                if doc.group != channel:
                    raise ValueError(f"channel group {channel!r}: stored under the wrong name")
                mls.validate_document(doc)
                groups[channel] = doc
        except (OSError, ValueError, mls.MlsError) as exc:
            groups_error = exc
    groups_lock = threading.Lock()
    # shortcut: process-local cache; persist before multi-instance API deployment.
    submissions: dict[bytes, tuple[bytes, str, str, float]] = {}
    submissions_lock = threading.Lock()

    def caller_key(request: Request) -> str:
        """Who a shared limit is charged to: the credential, or the client address."""
        token = request.headers.get("authorization", "").removeprefix("Bearer ")
        if token and (token in config.api_keys or (
            config.workspace is not None and config.workspace.actor(token) is not None
        )):
            return "credential:" + token
        client = request.client.host if request.client else "unknown"
        forwarded = request.headers.get("x-arne-peer")
        secret = request.headers.get("x-arne-peer-secret", "")
        if forwarded and config.peer_secret and hmac.compare_digest(secret, config.peer_secret):
            client = forwarded
        return "ip:" + client

    def has_room(entries: dict[bytes, tuple], owner: str, now: float) -> bool:
        """Drop expired entries (expiry last, owner before it), then check both limits."""
        for expired in [scope for scope, item in entries.items() if now >= item[-1]]:
            del entries[expired]
        owned = sum(item[-2] == owner for item in entries.values())
        return len(entries) < IDEMPOTENCY_LIMIT and owned < max(
            1, IDEMPOTENCY_LIMIT // IDEMPOTENCY_SHARES)

    streams: dict[str, int] = {}
    streams_lock = threading.Lock()

    def event_stream(request: Request, events: AsyncIterator[str]) -> StreamingResponse:
        caller = caller_key(request)
        with streams_lock:
            if sum(streams.values()) >= MAX_STREAMS or (
                streams.get(caller, 0) >= MAX_STREAMS_PER_CALLER
            ):
                raise ApiError(429, "RATE_LIMITED", "too many open event streams")
            streams[caller] = streams.get(caller, 0) + 1

        class Stream(StreamingResponse):
            async def __call__(self, scope, receive, send) -> None:
                try:
                    await super().__call__(scope, receive, send)
                finally:
                    with streams_lock:
                        streams[caller] -= 1
                        if not streams[caller]:
                            del streams[caller]

        return Stream(events, media_type="text/event-stream", headers=_SSE_HEADERS)

    def submit_with_key(raw: bytes, key: str, principal: str, owner: str) -> tuple[str, bool]:
        if not key:
            return node.submit_tx(raw), False
        if _IDEMPOTENCY_KEY.fullmatch(key) is None:
            raise ApiError(400, "INVALID_ARGUMENT", "Idempotency-Key must be 1-128 letters, digits, _, ., :, or -")
        try:
            tx = types.Tx.from_cbor(cbor.decode_map(raw))
        except (cbor.CBORError, types.ValidationError) as exc:
            raise ApiError(400, "INVALID_SCHEMA", f"decode: {exc}") from exc
        scope = hashlib.sha256("\0".join((principal, tx.network, tx.signer, key)).encode()).digest()
        fingerprint = hashlib.sha256(raw).digest()
        with submissions_lock:
            now = time.monotonic()
            if previous := submissions.get(scope):
                if now < previous[-1]:
                    if previous[0] != fingerprint:
                        raise ApiError(409, "IDEMPOTENCY_CONFLICT", "key already used for another signed transaction")
                    return previous[1], True
                del submissions[scope]
            if not has_room(submissions, owner, now):
                raise ApiError(503, "IDEMPOTENCY_FULL", "idempotency cache full; retry later")
            tx_hash = node.submit_tx(raw)
            submissions[scope] = (fingerprint, tx_hash, owner, time.monotonic() + IDEMPOTENCY_TTL)
            return tx_hash, False
    app = FastAPI(
        title="AnoRebelNetwork API", version="1.0.0", docs_url="/docs",
        openapi_url="/openapi.json",
    )

    async def guard(request: Request, call_next):
        try:
            return await guard_inner(request, call_next)
        except ApiError as exc:
            return error_response(exc.status, exc.code, exc.message)
        except BaseExceptionGroup as exc:
            api_error = _find_api_error(exc)
            if api_error is not None:
                return error_response(
                    api_error.status, api_error.code, api_error.message
                )
            raise

    async def guard_inner(request: Request, call_next):
        # A website can point its own name at a node on this computer, and the
        # browser would then treat the node as part of that site. Only a node
        # without keys is at risk, because the site cannot know a key.
        if not config.api_keys and not _host_allowed(request, config.allowed_origins):
            return error_response(
                403, "HOST_REJECTED",
                "open this node by its IP address or localhost, or list its public "
                "address in --allow-origin",
            )
        origin = request.headers.get("origin", "")
        if (
            request.method not in ("GET", "HEAD", "OPTIONS")
            and origin
            and not _allowed_origin(request, origin, config.allowed_origins)
        ):
            return error_response(
                403, "ORIGIN_REJECTED",
                "the request came from an origin this node does not accept",
            )
        if origin and origin in config.allowed_origins:
            if request.method == "OPTIONS":
                response = Response(status_code=204)
            else:
                response = await call_next(request)
            response.headers["Access-Control-Allow-Origin"] = origin
            response.headers["Vary"] = "Origin"
            response.headers["Access-Control-Allow-Methods"] = "GET, POST, OPTIONS"
            response.headers["Access-Control-Allow-Headers"] = (
                "Authorization, Content-Type, Idempotency-Key"
            )
        elif request.method == "OPTIONS":
            response = Response(status_code=204)
        else:
            response = await call_next(request)
        response.headers["X-Content-Type-Options"] = "nosniff"
        response.headers["X-Frame-Options"] = "DENY"
        response.headers["Referrer-Policy"] = "no-referrer"
        return response

    # Non-transaction writes support the same retry contract as Go. The
    # transaction endpoint uses the signed-bytes cache above because a replay
    # reports the finalized receipt.
    writes: dict[bytes, tuple[bytes, int, dict[str, str], bytes, str, float]] = {}
    writes_lock = threading.Lock()
    pending_ttl = 60.0

    @app.middleware("http")
    async def idempotent_write(request: Request, call_next):
        if request.method not in ("POST", "PUT", "DELETE") or request.url.path in (
            "/v1/transactions", "/v1/transactions/simulate", "/rpc",
        ):
            return await call_next(request)
        keys = request.headers.getlist("idempotency-key")
        if not keys:
            return await call_next(request)
        if len(keys) > 1 or _IDEMPOTENCY_KEY.fullmatch(keys[0]) is None:
            return error_response(
                400, "INVALID_ARGUMENT",
                "Idempotency-Key must be 1-128 letters, digits, _, ., :, or -",
            )
        key = keys[0]
        try:
            rate_check(request)
            check_keyed_credential(request)
            body = await request.body()
        except ApiError as exc:
            return error_response(exc.status, exc.code, exc.message)
        if len(body) > MAX_BODY:
            return error_response(413, "BODY_TOO_LARGE", "request body above 2 MiB")
        fingerprint = hashlib.sha256(
            request.method.encode() + b"\0" + request.url.path.encode() + b"\0"
            + _canonical_body(body)
        ).digest()
        scope = hashlib.sha256(
            request.headers.get("authorization", "").encode() + b"\0" + key.encode()
        ).digest()
        now = time.monotonic()
        owner = caller_key(request)
        with writes_lock:
            previous = writes.get(scope)
            if previous is not None:
                if now < previous[-1]:
                    if previous[1] == 0:
                        return error_response(
                            409, "IDEMPOTENCY_CONFLICT",
                            "a request with this key is in progress",
                        )
                    if previous[0] != fingerprint:
                        return error_response(
                            409, "IDEMPOTENCY_CONFLICT",
                            "key already used for a different request",
                        )
                    headers = {
                        name: value for name, value in previous[2].items()
                        if name.lower() != "content-length"
                    }
                    headers["Idempotent-Replay"] = "true"
                    return Response(
                        content=previous[3], status_code=previous[1], headers=headers
                    )
                del writes[scope]
            if not has_room(writes, owner, now):
                return error_response(
                    503, "IDEMPOTENCY_FULL", "idempotency cache full; retry later"
                )
            writes[scope] = (fingerprint, 0, {}, b"", owner, now + pending_ttl)

        try:
            response = await call_next(request)
        except Exception:
            with writes_lock:
                writes.pop(scope, None)
            raise
        if not 200 <= response.status_code < 300:
            with writes_lock:
                writes.pop(scope, None)
            return response
        payload = b"".join([chunk async for chunk in response.body_iterator])
        headers = dict(response.headers)
        with writes_lock:
            writes[scope] = (
                fingerprint, response.status_code, headers, payload, owner,
                time.monotonic() + IDEMPOTENCY_TTL,
            )
        return Response(
            content=payload, status_code=response.status_code,
            headers={
                name: value for name, value in headers.items()
                if name.lower() != "content-length"
            },
        )

    app.add_middleware(BodyLimitMiddleware)
    app.middleware("http")(guard)

    def bearer_token(request: Request) -> str:
        header = request.headers.get("authorization", "")
        if not header:
            return ""
        if not header.startswith("Bearer "):
            raise ApiError(401, "UNAUTHORIZED", "Authorization must be a Bearer token")
        token = header[len("Bearer "):]
        if not token:
            raise ApiError(401, "UNAUTHORIZED", "empty bearer token")
        return token

    def require(scope: str):
        def check(request: Request) -> None:
            if not config.api_keys:
                if scope == "admin" and not config.devnet:
                    raise ApiError(
                        401, "AUTH_REQUIRED", "authentication required for admin routes"
                    )
                return
            key = bearer_token(request)
            scopes = config.api_keys.get(key)
            if scopes is None and config.workspace is not None:
                if config.workspace.actor(key) is not None:
                    scopes = ["read", "write"]
            if scopes is None:
                raise ApiError(401, "UNAUTHORIZED", "missing or invalid API key")
            if scope not in scopes and "admin" not in scopes:
                raise ApiError(403, "FORBIDDEN", f"missing scope {scope}")

        return check

    def ws_actor(request: Request) -> str:
        if config.workspace is None:
            raise ApiError(404, "NOT_FOUND", "workspace is not configured")
        key = bearer_token(request)
        actor = config.workspace.actor(key)
        if actor is None:
            raise ApiError(401, "UNAUTHORIZED", "missing or invalid API key")
        return actor

    def require_ws(request: Request, action: str, target: str = "") -> str | None:
        if config.workspace is None:
            return None
        actor = ws_actor(request)
        try:
            config.workspace.require(actor, action, target or request.url.path)
        except ws.Forbidden as exc:
            raise ApiError(403, "FORBIDDEN", str(exc)) from exc
        return actor

    def ws_error(exc: ws.WorkspaceError) -> ApiError:
        if isinstance(exc, ws.Forbidden):
            return ApiError(403, "FORBIDDEN", str(exc))
        if isinstance(exc, ws.UnknownMember):
            return ApiError(404, "NOT_FOUND", str(exc))
        if isinstance(exc, ws.LastOwner):
            return ApiError(409, "LAST_OWNER", str(exc))
        return ApiError(400, "INVALID_ARGUMENT", str(exc))

    if config.workspace is not None and config.audit_grants is None:
        config.audit_grants = access.Registry()

    def require_audit_scope(request: Request, actor: str | None, asset: str) -> None:
        if config.workspace is None or config.audit_grants is None or actor is None:
            return
        if config.workspace.role_of(actor) != ws.AUDITOR:
            return
        try:
            config.audit_grants.check(actor, asset, int(time.time()))
        except access.AccessError as exc:
            raise ApiError(403, "AUDIT_SCOPE", str(exc)) from exc

    def grants_or_404() -> access.Registry:
        if config.audit_grants is None or config.workspace is None:
            raise ApiError(404, "NOT_FOUND", "audit grants are not configured")
        return config.audit_grants

    def charge_rate(request: Request) -> None:
        if limiter is not None:
            client = request.client.host if request.client else "unknown"
            forwarded = request.headers.get("x-arne-peer")
            secret = request.headers.get("x-arne-peer-secret", "")
            if forwarded and config.peer_secret and hmac.compare_digest(secret, config.peer_secret):
                client = forwarded
            if not limiter.allow(client):
                raise ApiError(429, "RATE_LIMITED", "too many requests")

    def rate_check(request: Request) -> None:
        if getattr(request.state, "rate_checked", False):
            return
        charge_rate(request)
        request.state.rate_checked = True

    def check_keyed_credential(request: Request) -> None:
        if not config.api_keys and config.workspace is None:
            return
        token = bearer_token(request)
        if token and token in config.api_keys:
            return
        if (
            config.workspace is not None
            and token
            and config.workspace.actor(token) is not None
        ):
            return
        raise ApiError(401, "UNAUTHORIZED", "missing or invalid API key")

    def authorize_write(request: Request) -> str | None:
        require("write")(request)
        return require_ws(request, ws.PAYMENT_WRITE, "/rpc")

    def audit_write(request: Request, actor: str | None, tx_hash: str) -> None:
        if actor is not None and config.workspace is not None:
            config.workspace.audit(actor, ws.PAYMENT_WRITE, tx_hash, "accepted")

    @app.exception_handler(ApiError)
    async def api_error_handler(_: Request, exc: ApiError) -> JSONResponse:
        return error_response(exc.status, exc.code, exc.message, **exc.details)

    @app.exception_handler(ledger.LedgerError)
    async def ledger_error_handler(_: Request, exc: ledger.LedgerError) -> JSONResponse:
        return error_response(_status_for(exc.code), exc.code, exc.message)

    # --- reads ---

    @app.get("/v1/health")
    def health() -> Response:
        status = node.status()
        payload = {"status": "halted" if status["halted"] else "ok", "height": status["height"]}
        return JSONResponse(payload, status_code=503 if status["halted"] else 200)

    @app.get("/v1/version")
    def version() -> dict[str, Any]:
        return {
            "protocol": "arne/1", "tx_version": 1, "api": API_VERSION,
            "cbor": "deterministic", "state": "smt-sha256",
        }

    @app.get("/v1/status")
    def status() -> dict[str, Any]:
        return node.status()

    @app.get("/v1/assets")
    def list_assets() -> dict[str, Any]:
        def snapshot(state: ledger.State) -> list[dict[str, Any]]:
            items = []
            for asset_id in state.assets():
                asset = state.asset(asset_id)
                items.append(asset_view(asset, state.supply(asset_id), state.burned(asset_id)))
            return items

        return {"items": node.view(snapshot)}

    @app.get("/v1/assets/{asset_id}")
    def get_asset(asset_id: str) -> dict[str, Any]:
        def snapshot(state: ledger.State) -> dict[str, Any] | None:
            asset = state.asset(asset_id)
            if asset is None:
                return None
            return asset_view(asset, state.supply(asset_id), state.burned(asset_id))

        result = node.view(snapshot)
        if result is None:
            raise ApiError(404, ledger.UNKNOWN_ASSET, "asset not found")
        return result

    @app.get("/v1/accounts/{address}")
    def get_account(address: str) -> dict[str, Any]:
        def snapshot(state: ledger.State) -> dict[str, Any]:
            info, exists = state.account(address)
            if not exists:
                return {"address": address, "exists": False, "balances": {}, "nonce": 0}
            return {
                "address": info.address, "exists": True, "nonce": info.nonce,
                "auth": info.auth, "balances": dict(info.balances),
            }

        return node.view(snapshot)

    @app.get("/v1/accounts/{address}/proof")
    def account_proof(address: str, asset: str = "") -> dict[str, Any]:
        key = f"account/{address}/nonce" if not asset else f"balance/{address}/{asset}"
        return proof_view(node.proof(key))

    @app.get("/v1/accounts/{address}/transactions")
    def account_transactions(address: str, limit: int = 50, cursor: str = "") -> dict[str, Any]:
        try:
            decode_address(address)
        except ValueError as exc:
            raise ApiError(400, "INVALID_ARGUMENT", "address is not a valid account address") from exc
        if not 1 <= limit <= 200:
            raise ApiError(400, "INVALID_ARGUMENT", "limit must be between 1 and 200")
        position = None
        if cursor:
            match = re.fullmatch(r"(0|[1-9][0-9]*)-(0|[1-9][0-9]*)", cursor)
            if match is None:
                raise ApiError(400, "INVALID_ARGUMENT", "cursor must be <height>-<index>")
            position = (int(match.group(1)), int(match.group(2)))
        items, following = node.account_txs(address, limit, position)
        body: dict[str, Any] = {"items": items}
        if following is not None:
            body["next_cursor"] = f"{following[0]}-{following[1]}"
        return body

    @app.get("/v1/supply/{asset_id}")
    def supply(asset_id: str) -> dict[str, Any]:
        def snapshot(state: ledger.State) -> tuple[int, int] | None:
            if state.asset(asset_id) is None:
                return None
            return state.supply(asset_id), state.burned(asset_id)

        result = node.view(snapshot)
        if result is None:
            raise ApiError(404, ledger.UNKNOWN_ASSET, "asset not found")
        return {"asset": asset_id, "supply": result[0], "burned": result[1]}

    @app.get("/v1/intents/{intent_id}")
    def get_intent(intent_id: str, request: Request) -> dict[str, Any]:
        actor = require_ws(request, ws.PAYMENT_READ, intent_id)
        intent = node.view(lambda state: state.intent(intent_id))
        if intent is None:
            raise ApiError(404, "INTENT_NOT_FOUND", "intent not found")
        require_audit_scope(request, actor, intent.asset)
        return intent.to_cbor()

    @app.get("/v1/transfers/{tx_hash}")
    def get_transfer(tx_hash: str, request: Request) -> dict[str, Any]:
        actor = require_ws(request, ws.PAYMENT_READ, tx_hash)
        as_of, transfer, refunded = node.view(
            lambda state: (
                state.block_time(),
                state.transfer(tx_hash),
                state.refunded(tx_hash) if state.transfer(tx_hash) is not None else 0,
            )
        )
        if transfer is None:
            # Once the chain is past a transaction's expiry, this answer is final.
            raise ApiError(
                404, "TRANSFER_NOT_FOUND", "transfer not found",
                chain=node.cfg.chain, block_time=as_of,
            )
        require_audit_scope(request, actor, transfer.asset)
        memo, sealed = node.transfer_memo(tx_hash)
        return {
            "hash": tx_hash, "from": transfer.sender, "to": transfer.to,
            "asset": transfer.asset, "amount": transfer.amount,
            "refund_of": transfer.refund_of, "refunded": refunded,
            "refundable": transfer.amount - refunded,
            **({"memo": memo} if memo else {}),
            **({"memo_enc": base64.b64encode(sealed).decode()} if sealed else {}),
        }

    @app.get("/v1/subscriptions/{sub_id}")
    def get_subscription(sub_id: str, request: Request) -> dict[str, Any]:
        actor = require_ws(request, ws.PAYMENT_READ, sub_id)
        subscription = node.view(lambda state: state.subscription(sub_id))
        if subscription is None:
            raise ApiError(404, "SUBSCRIPTION_NOT_FOUND", "subscription not found")
        require_audit_scope(request, actor, subscription.asset)
        return subscription.to_cbor()

    @app.get("/v1/escrows/{escrow_id}")
    def get_escrow(escrow_id: str, request: Request) -> dict[str, Any]:
        actor = require_ws(request, ws.PAYMENT_READ, escrow_id)
        escrow = node.view(lambda state: state.escrow(escrow_id))
        if escrow is None:
            raise ApiError(404, ledger.ESCROW_NOT_FOUND, "escrow not found")
        require_audit_scope(request, actor, escrow.asset)
        return escrow.to_cbor()

    @app.get("/v1/allowances/{owner}/{spender}/{asset_id}")
    def get_allowance(owner: str, spender: str, asset_id: str) -> dict[str, Any]:
        remaining, expires_at = node.view(
            lambda state: (
                state.allowance(owner, spender, asset_id),
                state.allowance_expiry(owner, spender, asset_id),
            )
        )
        return {
            "owner": owner, "spender": spender, "asset": asset_id,
            "remaining": remaining, "expires_at": expires_at,
        }

    @app.get("/v1/governance/params")
    def governance_params() -> dict[str, Any]:
        return node.view(lambda state: asdict(state.governance().params))

    @app.get("/v1/governance/proposals")
    def list_proposals(
        limit: int = 50, cursor: str = "", order: str = "desc", status: str = "",
    ) -> dict[str, Any]:
        if not 1 <= limit <= 500:
            raise ApiError(400, "INVALID_ARGUMENT", "limit must be between 1 and 500")
        if order not in ("asc", "desc"):
            raise ApiError(400, "INVALID_ARGUMENT", "order must be one of: asc, desc")
        if status and status not in GOVERNANCE_STATUSES:
            raise ApiError(400, "INVALID_ARGUMENT", "status must be a proposal lifecycle state")
        if cursor and not _PROPOSAL_ID.fullmatch(cursor):
            raise ApiError(400, "INVALID_ARGUMENT", "cursor must be a proposal id")
        def snapshot(state: ledger.State) -> dict[str, Any]:
            items = [
                p for p in state.governance().proposals.values()
                if not status or p.status == status
            ]
            items.sort(key=lambda p: (p.created_at, p.id), reverse=order == "desc")
            start = 0
            if cursor:
                for i, proposal in enumerate(items):
                    if proposal.id == cursor:
                        start = i + 1
                        break
            page = items[start:start + limit]
            body: dict[str, Any] = {"items": [asdict(p) for p in page]}
            if page and start + limit < len(items):
                body["cursor"] = page[-1].id
            return body

        return node.view(snapshot)

    @app.get("/v1/governance/proposals/{proposal_id}")
    def get_proposal(proposal_id: str) -> dict[str, Any]:
        if not _PROPOSAL_ID.fullmatch(proposal_id):
            raise ApiError(
                400, "INVALID_ARGUMENT", "proposal id must be 32 lowercase hex characters"
            )
        proposal = node.view(
            lambda state: (
                asdict(state.governance().proposals[proposal_id])
                if proposal_id in state.governance().proposals
                else None
            )
        )
        if proposal is None:
            raise ApiError(404, "PROPOSAL_NOT_FOUND", f"proposal {proposal_id} not found")
        return proposal

    @app.get("/v1/blocks")
    def list_blocks(limit: int = 50, before: int = 0) -> dict[str, Any]:
        return {"items": [b.to_dict() for b in node.blocks_page(limit, before)]}

    @app.get("/v1/blocks/{height}")
    def get_block(height: int) -> dict[str, Any]:
        block = node.block(height)
        if block is None:
            raise ApiError(404, "BLOCK_NOT_FOUND", "block not found")
        return block.to_dict()

    @app.get("/v1/transactions/{tx_hash}")
    def get_transaction(tx_hash: str) -> dict[str, Any]:
        receipt = node.receipt(tx_hash)
        if receipt is None:
            raise ApiError(404, "TX_NOT_FOUND", "transaction not found")
        return receipt.to_dict()

    @app.get("/v1/transactions/{tx_hash}/status")
    def get_transaction_status(tx_hash: str) -> Response:
        receipt = node.receipt(tx_hash)
        if receipt is None:
            raise ApiError(404, "TX_NOT_FOUND", "transaction not found")
        response = JSONResponse(receipt.to_dict())
        response.headers["Deprecation"] = "true"
        response.headers["Sunset"] = "Tue, 04 May 2027 00:00:00 GMT"
        response.headers["Link"] = (
            f'</v1/transactions/{tx_hash}>; rel="successor-version"'
        )
        return response

    @app.get("/v1/proofs/{key:path}")
    def key_proof(key: str) -> dict[str, Any]:
        return proof_view(node.proof(key))

    @app.get("/v1/webhooks/key")
    def webhook_key() -> dict[str, str]:
        key = node.webhook_public_key
        if not key:
            raise ApiError(404, "NOT_FOUND", "webhooks disabled")
        return {"algorithm": "ed25519", "public_key": key}

    def message_stream(
        request: Request, channel: str, last_event_id: str | None, raw_from: str,
    ) -> StreamingResponse:
        if not channel:
            raise ApiError(400, "INVALID_ARGUMENT", "channel is required for the message stream")
        channels.prune()
        try:
            channels.read(channel, 0, 1)
        except messaging.ChannelError as exc:
            raise ApiError(400, "INVALID_ARGUMENT", "invalid channel") from exc
        require_ws(request, ws.CHANNEL_READ, channel)
        cursor_raw = last_event_id or ""
        from_query = not cursor_raw and bool(raw_from)
        if not cursor_raw:
            cursor_raw = raw_from
        last = 0
        if cursor_raw:
            try:
                seq = int(cursor_raw)
            except ValueError:
                raise ApiError(400, "INVALID_ARGUMENT",
                               "message cursor must be a sequence number") from None
            if seq < 0:
                raise ApiError(400, "INVALID_ARGUMENT",
                               "message cursor must be a sequence number")
            last = max(seq - 1, 0) if from_query else seq

        async def stream_events() -> AsyncIterator[str]:
            yield _SSE_OPEN
            cursor = last
            hints, cancel = channels.subscribe(channel)
            try:
                while True:
                    channels.prune()
                    try:
                        page = channels.read(channel, cursor, 1000)
                    except messaging.ChannelError as exc:
                        if exc.code != "cursor_expired":
                            raise ApiError(400, "INVALID_ARGUMENT", str(exc)) from exc
                        earliest = 0
                        first = channels.read(channel, 0, 1)
                        if first:
                            earliest = first[0].seq
                        yield (
                            f"id: {earliest}\nevent: cursor_expired\n"
                            f"data: {json.dumps({'stream': 'messages', 'channel': channel, 'earliest': str(earliest)})}\n\n"
                        )
                        cursor = max(earliest - 1, 0)
                        continue
                    for message in page:
                        yield (
                            f"id: {message.seq}\nevent: message\n"
                            f"data: {json.dumps({'type': 'message', 'message': message_view(message)})}\n\n"
                        )
                        cursor = message.seq
                    if await request.is_disconnected():
                        return
                    try:
                        await asyncio.to_thread(hints.get, True, 1.0)
                    except Empty:
                        pass
            finally:
                cancel()

        return event_stream(request, stream_events())

    @app.get("/v1/events")
    def events(
        request: Request,
        stream: str = "blocks",
        channel: str = "",
        from_height: str = "",
        from_: str = Query("", alias="from"),
        last_event_id: str | None = Header(None, alias="Last-Event-ID"),
    ) -> StreamingResponse:
        if stream in ("message", "messages"):
            return message_stream(request, channel, last_event_id, from_ or from_height)
        name = {
            "block": "blocks", "blocks": "blocks",
            "transaction": "transactions", "transactions": "transactions",
        }.get(stream)
        if name is None:
            raise ApiError(400, "INVALID_ARGUMENT",
                           "stream must be one of: blocks, transactions, messages")

        cursor_raw = last_event_id or ""
        from_query = False
        raw_from = from_ or from_height
        if not cursor_raw and raw_from:
            try:
                start = int(raw_from)
            except ValueError:
                raise ApiError(400, "INVALID_ARGUMENT", "from must be a block height") from None
            if start < 0:
                raise ApiError(400, "INVALID_ARGUMENT", "from must be a block height")
            if start > 0:
                cursor_raw = raw_from
                from_query = True
        height, index = _event_cursor(name, cursor_raw)
        replay = bool(cursor_raw)
        transaction_cursor = "-" in cursor_raw
        # from is inclusive for the block-height form; a header or a
        # <height>-<index> cursor is the last seen event and resumes after it.
        if from_query and not transaction_cursor:
            if height == 0:
                replay = False
            else:
                height, index = height - 1, -1

        def event_id(event_height: int, event_index: int) -> str:
            if name == "transactions" and event_index >= 0:
                return f"{event_height}-{event_index}"
            return str(event_height)

        async def generate() -> AsyncIterator[str]:
            yield _SSE_OPEN
            from_height, from_index = height, index
            if replay:
                blocks = node.blocks_page(1000, 0)
                oldest = blocks[-1].height if blocks else 0
                expired = from_height + 1 < oldest
                if name == "transactions" and transaction_cursor and from_height < oldest:
                    expired = True
                if expired:
                    earliest = event_id(oldest, 0)
                    yield (
                        f"id: {earliest}\nevent: cursor_expired\n"
                        f"data: {json.dumps({'stream': name, 'earliest': earliest})}\n\n"
                    )
                    from_height, from_index = oldest - 1, -1
                for block in reversed(blocks):
                    if name == "blocks":
                        if block.height <= from_height:
                            continue
                        yield (
                            f"id: {block.height}\nevent: block\n"
                            f"data: {json.dumps(block_event(block))}\n\n"
                        )
                        continue
                    if block.height < from_height:
                        continue
                    if block.height == from_height and from_index < 0:
                        continue
                    for position, tx_hash in enumerate(block.tx_hashes):
                        if block.height == from_height and position <= from_index:
                            continue
                        receipt = node.receipt(tx_hash)
                        if receipt is None:
                            continue
                        payload = {
                            "type": "transaction", "height": block.height,
                            "time": block.time, "hash": tx_hash,
                            "receipt": receipt.to_dict(), "index": position,
                        }
                        yield (
                            f"id: {event_id(block.height, position)}\nevent: transaction\n"
                            f"data: {json.dumps(payload)}\n\n"
                        )

            queue = node.subscribe()
            last_write = time.monotonic()
            try:
                while True:
                    if await request.is_disconnected():
                        return
                    try:
                        event = await asyncio.to_thread(queue.get, True, 1.0)
                    except Empty:
                        continue
                    if event.stream != name:
                        # A quiet transaction stream still reports that the
                        # chain moves, without an id so the cursor stays put.
                        if (
                            name == "transactions"
                            and event.stream == "blocks"
                            and time.monotonic() - last_write >= HEARTBEAT_EVERY
                        ):
                            last_write = time.monotonic()
                            yield f"event: heartbeat\ndata: {json.dumps({'height': event.height})}\n\n"
                        continue
                    last_write = time.monotonic()
                    yield (
                        f"id: {event_id(event.height, event.index)}\n"
                        f"event: {'transaction' if name == 'transactions' else 'block'}\n"
                        f"data: {json.dumps(event.to_dict())}\n\n"
                    )
            finally:
                node.unsubscribe(queue)

        return event_stream(request, generate())

    # --- channels ---

    def message_view(message: messaging.Message) -> dict[str, Any]:
        view: dict[str, Any] = {
            "id": message.id, "channel": message.channel, "sender": message.sender,
            "client_id": message.client_id, "seq": message.seq, "time": message.time,
            "kind": message.kind,
        }
        if message.text:
            view["text"] = message.text
        if message.payment:
            view["payment"] = message.payment
        if message.notice:
            view["notice"] = message.notice
        if message.file is not None:
            view["file"] = {
                "hash": message.file.hash, "pointer": message.file.pointer,
                "size": message.file.size, "name": message.file.name,
            }
        if message.system:
            view["system"] = True
        if message.ciphertext:
            view["ciphertext"] = base64.b64encode(message.ciphertext).decode()
        return view

    def channel_error(exc: messaging.ChannelError) -> ApiError:
        status, code = {
            "conflict": (409, "CONFLICT"),
            "cursor_expired": (410, "CURSOR_EXPIRED"),
            "invalid": (400, "INVALID_ARGUMENT"),
            "retention": (400, "INVALID_ARGUMENT"),
        }.get(exc.code, (400, "INVALID_ARGUMENT"))
        return ApiError(status, code, str(exc))

    @app.get("/v1/channels/{channel}/messages")
    def list_messages(
        channel: str, request: Request, after: int = 0, limit: int = messaging.DEFAULT_LIMIT,
    ) -> dict[str, Any]:
        require_ws(request, ws.CHANNEL_READ)
        channels.prune()
        try:
            page = channels.read(channel, after, limit)
        except messaging.ChannelError as exc:
            raise channel_error(exc) from exc
        body: dict[str, Any] = {"items": [message_view(message) for message in page]}
        if page:
            body["next_cursor"] = page[-1].seq
        return body

    @app.post("/v1/channels/{channel}/messages")
    async def publish_message(channel: str, request: Request) -> dict[str, Any]:
        rate_check(request)
        require("write")(request)
        actor = require_ws(request, ws.CHANNEL_WRITE)
        try:
            payload = json.loads(await _read_body(request))
        except json.JSONDecodeError as exc:
            raise ApiError(400, "INVALID_ARGUMENT", "invalid message body") from exc
        if not isinstance(payload, dict):
            raise ApiError(400, "INVALID_ARGUMENT", "invalid message body")
        claimed = payload.get("sender") or ""
        if actor is not None:
            if claimed and claimed != actor:
                raise ApiError(403, "FORBIDDEN", "sender must match the authenticated principal")
            sender = actor
        else:
            sender = claimed
        if not sender:
            raise ApiError(400, "INVALID_ARGUMENT", "sender is required when no workspace is configured")
        ciphertext = b""
        if raw := payload.get("ciphertext"):
            try:
                ciphertext = base64.b64decode(raw, validate=True)
            except (ValueError, binascii.Error) as exc:
                raise ApiError(400, "INVALID_ARGUMENT", "ciphertext must be base64") from exc
        file = payload.get("file")
        pointer = None
        if isinstance(file, dict):
            try:
                pointer = messaging.FilePointer(
                    hash=str(file.get("hash") or ""), pointer=str(file.get("pointer") or ""),
                    size=int(file.get("size") or 0), name=str(file.get("name") or ""),
                )
            except (TypeError, ValueError) as exc:
                raise ApiError(400, "INVALID_ARGUMENT", "invalid file pointer") from exc
        elif file is not None:
            raise ApiError(400, "INVALID_ARGUMENT", "invalid file pointer")
        message = messaging.Message(
            channel=channel, sender=sender, client_id=str(payload.get("client_id") or ""),
            text=str(payload.get("text") or ""), payment=str(payload.get("payment") or ""),
            notice=str(payload.get("notice") or ""), file=pointer,
            ciphertext=ciphertext, kind=str(payload.get("kind") or ""),
        )
        channels.prune()
        try:
            stored, duplicate = channels.publish(message)
        except messaging.ChannelError as exc:
            raise channel_error(exc) from exc
        if actor is not None:
            config.workspace.audit(actor, ws.CHANNEL_WRITE, f"{channel}:{stored.id}", "accepted")
        return {"message": message_view(stored), "duplicate": duplicate}

    # --- channel groups ---
    # The node stores only the public document: member public keys and the
    # epoch secret sealed to each member. It holds no private key, so it cannot
    # read channel plaintext.

    def group_error(exc: mls.MlsError) -> ApiError:
        status, code = {
            mls.DUPLICATE: (409, "MEMBER_EXISTS"),
            mls.MEMBER: (404, "MEMBER_NOT_FOUND"),
            mls.NOT_MEMBER: (404, "MEMBER_NOT_FOUND"),
            mls.STALE: (409, "STALE_EPOCH"),
            mls.SIGNATURE: (403, "BAD_SIGNATURE"),
        }.get(exc.code, (400, "INVALID_GROUP"))
        return ApiError(status, code, str(exc))

    def group_unavailable() -> None:
        if groups_error is not None:
            raise ApiError(500, "STATE_UNAVAILABLE", "cannot read the channel groups")

    def save_group(channel: str, doc: mls.Document) -> None:
        if groups_dir is None:
            return
        path = groups_dir / (channel.encode().hex() + ".json")
        temp = path.with_name(path.name + ".tmp")
        with open(temp, "w", encoding="utf-8") as handle:
            json.dump(mls.document_json(doc), handle)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temp, path)

    def channel_group(channel: str) -> mls.Document:
        group_unavailable()
        with groups_lock:
            doc = groups.get(channel)
        if doc is None:
            raise ApiError(404, "GROUP_NOT_FOUND", "channel has no group")
        return doc

    async def group_payload(request: Request) -> dict[str, Any]:
        try:
            payload = json.loads(await _read_body(request))
        except json.JSONDecodeError as exc:
            raise ApiError(400, "INVALID_ARGUMENT", "invalid group body") from exc
        if not isinstance(payload, dict):
            raise ApiError(400, "INVALID_ARGUMENT", "invalid group body")
        return payload

    @app.get("/v1/channels/{channel}/group")
    def get_channel_group(channel: str, request: Request) -> dict[str, Any]:
        require_ws(request, ws.CHANNEL_READ)
        return mls.document_json(channel_group(channel))

    @app.post("/v1/channels/{channel}/group")
    async def create_channel_group(channel: str, request: Request) -> dict[str, Any]:
        rate_check(request)
        require("write")(request)
        require_ws(request, ws.CHANNEL_WRITE)
        payload = await group_payload(request)
        try:
            doc = mls.document_from_json(payload)
        except mls.MlsError as exc:
            raise group_error(exc) from exc
        if doc.group != channel:
            raise ApiError(400, "INVALID_ARGUMENT", "group id must match the channel")
        if doc.epoch != 0:
            raise ApiError(400, "INVALID_ARGUMENT", "a new group starts at epoch 0")
        try:
            mls.validate_document(doc)
        except mls.MlsError as exc:
            raise group_error(exc) from exc
        group_unavailable()
        with groups_lock:
            if channel in groups:
                raise ApiError(409, "GROUP_EXISTS", "channel already has a group")
            try:
                save_group(channel, doc)
            except OSError as exc:
                raise ApiError(500, "STATE_UNAVAILABLE", "cannot store the channel group") from exc
            groups[channel] = doc
        return mls.document_json(doc)

    @app.post("/v1/channels/{channel}/group/commits")
    async def commit_channel_group(channel: str, request: Request) -> dict[str, Any]:
        rate_check(request)
        require("write")(request)
        actor = require_ws(request, ws.CHANNEL_WRITE)
        payload = await group_payload(request)
        try:
            commit = mls.commit_from_json(payload.get("commit"))
        except mls.MlsError as exc:
            raise group_error(exc) from exc
        if commit.group != channel:
            raise ApiError(400, "INVALID_ARGUMENT", "commit group must match the channel")
        if actor and actor != commit.signer:
            raise ApiError(403, "FORBIDDEN", "signer must match the authenticated principal")
        group_unavailable()
        with groups_lock:
            doc = groups.get(channel)
            if doc is None:
                raise ApiError(404, "GROUP_NOT_FOUND", "channel has no group")
            if not any(member.id == commit.signer for member in doc.members):
                raise ApiError(403, "NOT_GROUP_MEMBER", "signer is not a group member")
            try:
                mls.verify_commit(doc, commit)
            except mls.MlsError as exc:
                raise group_error(exc) from exc
            updated = mls.Document(
                v=commit.v,
                group=commit.group,
                epoch=commit.epoch,
                members=commit.members,
                wrapped=commit.wrapped,
            )
            try:
                save_group(channel, updated)
            except OSError as exc:
                raise ApiError(500, "STATE_UNAVAILABLE", "cannot store the channel group") from exc
            groups[channel] = updated
        return mls.document_json(updated)

    # --- writes ---

    @app.post("/v1/transactions", status_code=202)
    async def submit_tx(request: Request) -> Response:
        rate_check(request)
        require("write")(request)
        actor = require_ws(request, ws.PAYMENT_WRITE)
        raw = _tx_bytes(await _read_body(request))
        keys = request.headers.getlist("Idempotency-Key")
        if len(keys) > 1 or (keys and not keys[0]):
            raise ApiError(400, "INVALID_ARGUMENT", "one non-empty Idempotency-Key required")
        tx_hash, replay = await run_in_threadpool(
            submit_with_key, raw, keys[0] if keys else "", request.headers.get("Authorization", ""),
            caller_key(request),
        )
        receipt = node.receipt(tx_hash) if replay else None
        if receipt is not None:
            return JSONResponse({"hash": tx_hash, "status": "finalized", "receipt": receipt.to_dict()})
        if actor is not None:
            config.workspace.audit(actor, ws.PAYMENT_WRITE, tx_hash, "accepted")
        return JSONResponse({"hash": tx_hash, "status": "accepted"}, status_code=202)

    @app.post("/v1/transactions/simulate")
    async def simulate_tx(request: Request) -> dict[str, Any]:
        rate_check(request)
        require("write")(request)
        require_ws(request, ws.PAYMENT_READ)
        raw = _tx_bytes(await _read_body(request))
        # In a worker thread: checking a proof takes seconds.
        return (await run_in_threadpool(node.simulate, raw)).to_dict()

    @app.post("/v1/blocks/produce")
    async def produce_block(request: Request) -> dict[str, Any]:
        rate_check(request)
        require("admin")(request)
        try:
            return node.produce_block().to_dict()
        except ConsensusError as exc:
            raise ApiError(409, "CONSENSUS", str(exc)) from exc

    @app.post("/v1/faucet", status_code=202)
    async def faucet(request: Request) -> dict[str, Any]:
        rate_check(request)
        require("write")(request)
        if not config.devnet:
            raise ApiError(404, "NOT_FOUND", "faucet disabled")
        try:
            payload = json.loads(await _read_body(request))
        except json.JSONDecodeError as exc:
            raise ApiError(400, "INVALID_ARGUMENT", "address required") from exc
        address = payload.get("address") if isinstance(payload, dict) else None
        if not isinstance(address, str) or not address:
            raise ApiError(400, "INVALID_ARGUMENT", "address required")
        return {"hash": node.faucet(address)}

    # --- workspace ---

    @app.get("/v1/workspace")
    def get_workspace(request: Request) -> dict[str, Any]:
        actor = ws_actor(request)
        role = config.workspace.role_of(actor)
        return {
            "actor": actor, "role": role,
            "permissions": [a for a in ws.ALL_ACTIONS if config.workspace.authorize(actor, a)],
        }

    @app.get("/v1/workspace/members")
    def list_workspace_members(request: Request) -> dict[str, Any]:
        require_ws(request, ws.MEMBER_READ)
        return {"items": config.workspace.members()}

    @app.put("/v1/workspace/members/{member_id}")
    async def set_workspace_member(member_id: str, request: Request) -> dict[str, Any]:
        actor = require_ws(request, ws.MEMBER_MANAGE, member_id)
        try:
            payload = json.loads(await _read_body(request))
        except json.JSONDecodeError as exc:
            raise ApiError(400, "INVALID_ARGUMENT", 'body must be {"role":"..."}') from exc
        role = payload.get("role") if isinstance(payload, dict) else None
        if not isinstance(role, str):
            raise ApiError(400, "INVALID_ARGUMENT", 'body must be {"role":"..."}')
        try:
            config.workspace.set_role(actor, member_id, role)
        except ws.WorkspaceError as exc:
            raise ws_error(exc) from exc
        return {"id": member_id, "role": role}

    @app.delete("/v1/workspace/members/{member_id}", status_code=204)
    def delete_workspace_member(member_id: str, request: Request) -> Response:
        actor = require_ws(request, ws.MEMBER_MANAGE, member_id)
        try:
            config.workspace.remove(actor, member_id)
        except ws.WorkspaceError as exc:
            raise ws_error(exc) from exc
        return Response(status_code=204)

    @app.get("/v1/workspace/audit")
    def get_workspace_audit(request: Request, after: int = 0, limit: int = 100) -> dict[str, Any]:
        require_ws(request, ws.AUDIT_READ)
        return {"items": config.workspace.entries(after, limit)}

    # --- auditor grants ---

    @app.get("/v1/audit/grants")
    def list_grants(request: Request) -> dict[str, Any]:
        actor = require_ws(request, ws.AUDIT_READ)
        registry = grants_or_404()
        if actor is not None and config.workspace.role_of(actor) == ws.AUDITOR:
            return {"items": registry.list(actor)}
        return {"items": registry.list()}

    @app.post("/v1/audit/grants", status_code=201)
    async def create_grant(request: Request) -> JSONResponse:
        require_ws(request, ws.SETTINGS)
        registry = grants_or_404()
        try:
            payload = json.loads(await _read_body(request))
        except json.JSONDecodeError as exc:
            raise ApiError(400, "INVALID_ARGUMENT", "body must be JSON") from exc
        if not isinstance(payload, dict):
            raise ApiError(400, "INVALID_ARGUMENT", "body must be an object")
        try:
            grant = registry.grant(access.Grant(
                auditor=payload.get("auditor", ""),
                assets=list(payload.get("assets", [])),
                from_ts=int(payload.get("from", 0)),
                until=int(payload.get("until", 0)),
                purpose=payload.get("purpose", ""),
            ))
        except access.GrantExists as exc:
            raise ApiError(409, "GRANT_EXISTS", str(exc)) from exc
        except (access.InvalidGrant, TypeError, ValueError) as exc:
            raise ApiError(400, "INVALID_ARGUMENT", str(exc)) from exc
        return JSONResponse(grant.to_dict(), status_code=201)

    @app.delete("/v1/audit/grants/{grant_id}", status_code=204)
    def revoke_grant(grant_id: str, request: Request) -> Response:
        require_ws(request, ws.SETTINGS)
        registry = grants_or_404()
        try:
            registry.revoke(grant_id)
        except access.UnknownGrant as exc:
            raise ApiError(404, "NOT_FOUND", "grant not found") from exc
        return Response(status_code=204)

    @app.get("/v1/audit/grants/log")
    def get_grant_log(request: Request, after: int = 0, limit: int = 100) -> dict[str, Any]:
        require_ws(request, ws.SETTINGS)
        return {"items": grants_or_404().events(after, limit)}

    # --- JSON-RPC 2.0 ---

    @app.post("/rpc")
    async def rpc(request: Request) -> Response:
        rate_check(request)
        body = await _read_body(request)

        def authorize_submission() -> str | None:
            return authorize_write(request)

        def audit_accept(actor: str | None, tx_hash: str) -> None:
            audit_write(request, actor, tx_hash)

        try:
            payload = json.loads(body)
        except json.JSONDecodeError:
            return JSONResponse(
                {"jsonrpc": "2.0", "error": {"code": -32700, "message": "parse error"}}
            )
        if isinstance(payload, dict) and payload.get("method"):
            response = await run_in_threadpool(
                dispatch, node, payload, authorize_submission, audit_accept
            )
            if "id" not in payload:
                return Response(status_code=204)
            return JSONResponse(response)
        if not isinstance(payload, list):
            return JSONResponse({
                "jsonrpc": "2.0",
                "error": {"code": -32700, "message": "parse error"},
            })
        if len(payload) > MAX_RPC_BATCH:
            return JSONResponse(_rpc_error(
                None, -32600, f"batch above {MAX_RPC_BATCH} calls"
            ))
        out = []
        for index, item in enumerate(payload):
            if not isinstance(item, dict):
                out.append(_rpc_error(None, -32600, "invalid request"))
                continue
            try:
                # The request itself paid for the first call.
                if index > 0:
                    charge_rate(request)
            except ApiError as exc:
                if "id" in item:
                    out.append(_rpc_error(item["id"], -32001, exc.message, exc.code))
                continue
            response = await run_in_threadpool(
                dispatch, node, item, authorize_submission, audit_accept
            )
            if "id" in item:
                out.append(response)
        if not out:
            return Response(status_code=204)
        return JSONResponse(out)

    return app


# --- JSON-RPC dispatch ---


def _rpc_error(request_id: Any, code: int, message: str, data: Any = None) -> dict:
    error: dict[str, Any] = {"code": code, "message": message}
    if data is not None:
        error["data"] = data
    payload: dict[str, Any] = {"jsonrpc": "2.0", "error": error}
    if request_id is not None:
        payload["id"] = request_id
    return payload


def _rpc_result(request_id: Any, result: Any) -> dict:
    payload: dict[str, Any] = {"jsonrpc": "2.0", "result": result}
    if request_id is not None:
        payload["id"] = request_id
    return payload


class _RpcRefusal(Exception):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


def dispatch(
    node: Node, request: dict,
    authorize_write: Any = None, audit_accept: Any = None,
) -> dict:
    request_id = request.get("id")
    if request.get("jsonrpc") != "2.0":
        return _rpc_error(request_id, -32600, "invalid request")
    params = request.get("params") or {}
    if not isinstance(params, dict):
        return _rpc_error(request_id, -32602, "params must be an object")
    method = request.get("method", "")
    try:
        return _rpc_result(
            request_id, _call(node, method, params, authorize_write, audit_accept)
        )
    except _RpcRefusal as exc:
        return _rpc_error(request_id, -32001, exc.message, exc.code)
    except ApiError as exc:
        return _rpc_error(request_id, -32602, exc.message)
    except ledger.LedgerError as exc:
        return _rpc_error(request_id, -32000, exc.message, exc.code)
    except _RpcNotFound as exc:
        return _rpc_error(request_id, -32004, str(exc))
    except _RpcMethodNotFound as exc:
        return _rpc_error(request_id, -32601, str(exc))


def _call(
    node: Node, method: str, params: dict,
    authorize_write: Any = None, audit_accept: Any = None,
) -> Any:
    if method in ("arne_status", "arne_chainId"):
        status = node.status()
        return {
            "network": status["network"], "chain": status["chain"],
            "height": status["height"], "state_root": status["state_root"],
            "mempool": status["mempool"], "halted": status["halted"],
        }
    if method == "arne_blockNumber":
        return node.status()["height"]
    if method == "arne_getBlockByNumber":
        height = params.get("height", 0)
        if not isinstance(height, int) or isinstance(height, bool):
            raise ApiError(400, "INVALID_ARGUMENT", "height must be a number")
        block = node.block(height)
        if block is None:
            raise _RpcNotFound("block not found")
        return block.to_dict()
    if method == "arne_getBalance":
        address, asset = params.get("address", ""), params.get("asset", "")
        return node.view(lambda state: state.balance(address, asset))
    if method == "arne_getAccount":
        address = params.get("address", "")

        def account(state: ledger.State) -> dict[str, Any]:
            info, exists = state.account(address)
            return {
                "address": info.address, "nonce": info.nonce,
                "balances": dict(info.balances), "exists": exists,
            }

        return node.view(account)
    if method == "arne_listAssets":
        return node.view(lambda state: state.assets())
    if method == "arne_sendRawTransaction":
        actor = None
        if authorize_write is not None:
            try:
                actor = authorize_write()
            except ApiError as exc:
                raise _RpcRefusal(exc.code, exc.message) from exc
        raw_text = params.get("tx", "")
        if not isinstance(raw_text, str):
            raise ApiError(400, "INVALID_ARGUMENT", "tx must be base64 or hex")
        try:
            raw = base64.b64decode(raw_text, validate=True)
        except (binascii.Error, ValueError):
            try:
                raw = bytes.fromhex(raw_text)
            except ValueError as exc:
                raise ApiError(400, "INVALID_ARGUMENT", "tx must be base64 or hex") from exc
        tx_hash = node.submit_tx(raw)
        if audit_accept is not None:
            audit_accept(actor, tx_hash)
        return tx_hash
    if method == "arne_getTransactionReceipt":
        receipt = node.receipt(params.get("hash", ""))
        if receipt is None:
            raise _RpcNotFound("transaction not found")
        return receipt.to_dict()
    if method == "arne_getProof":
        return proof_view(node.proof(params.get("key", "")))
    raise _RpcMethodNotFound(f"method not found: {method}")


class _RpcNotFound(Exception):
    pass


class _RpcMethodNotFound(Exception):
    pass
