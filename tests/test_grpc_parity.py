"""gRPC parity for the Python node: every NodeService method answers exactly
what its REST route answers on the same node (mirrors
internal/api/grpc_parity_test.go)."""

from __future__ import annotations

import json
import socket
import threading
import time
from urllib.parse import parse_qsl, urlsplit

import grpc
import httpx
import pytest
import uvicorn
from arne import cbor, types
from arne.api import ApiConfig, create_app
from arne.grpcapi import server as grpc_server
from arne.grpcapi.routes import ROUTES
from arne.v1 import node_pb2  # noqa: F401 - registers the messages
from google.protobuf import json_format, symbol_database
from test_api import NETWORK, make_node

SECRET = "parity-secret"


def _free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


@pytest.fixture(scope="module")
def stack():
    node, keys = make_node()
    funder, recipient = keys["funder"], keys["recipient"]
    now = int(time.time())

    def tx(nonce: int, amount: int) -> types.Tx:
        t = types.Tx(
            version=1, network=NETWORK, chain=types.chain_id(NETWORK), tx_type=types.TX_TRANSFER,
            signer=funder.address, nonce=nonce, created_at=now, expires_at=now + 3600,
            fee_asset="arce:devnet", max_fee=10_000,
            payload={"asset": "arce:devnet", "to": recipient.address, "amount": amount},
        )
        t.sign(funder)
        return t

    first = tx(0, 5_000)
    node.submit_tx(cbor.encode(first.to_cbor()))
    node.produce_block(now + 1)
    node.produce_block(now + 2)
    app = create_app(node, ApiConfig(
        devnet=True, peer_secret=SECRET, api_keys={"admin-key": ["read", "write", "admin"]},
    ))
    port = _free_port()
    server = uvicorn.Server(uvicorn.Config(app, host="127.0.0.1", port=port, log_level="warning"))
    thread = threading.Thread(target=server.run, daemon=True)
    thread.start()
    base = f"http://127.0.0.1:{port}"
    for _ in range(100):
        try:
            httpx.get(base + "/v1/health", timeout=1)
            break
        except httpx.HTTPError:
            time.sleep(0.05)
    rpc = grpc_server.build_server(base, peer_secret=SECRET)
    grpc_port = rpc.add_insecure_port("127.0.0.1:0")
    rpc.start()
    channel = grpc.insecure_channel(f"127.0.0.1:{grpc_port}")
    samples = {
        "address": funder.address, "owner": funder.address, "spender": recipient.address,
        "asset": "arce:devnet", "id": "arce:devnet", "hash": first.hash(), "height": "1",
        "commitment": "00" * 48, "version": "3", "channel": "general", "path": "account/" + funder.address + "/nonce",
    }
    yield {
        "base": base, "channel": channel, "samples": samples, "node": node,
        "submit": cbor.encode(tx(1, 7).to_cbor()), "simulate": cbor.encode(tx(1, 8).to_cbor()),
        "recipient": recipient.address,
    }
    channel.close()
    rpc.stop(grace=None)
    server.should_exit = True
    thread.join(timeout=5)


def _case(route: dict, stack: dict) -> dict:
    path = route["path"]
    for name in route["path_params"]:
        path = path.replace("{" + name + "}", stack["samples"][name])
    case = {"target": path, "body": None, "cbor": False, "token": "admin-key", "key": None}
    rpc = route["rpc"]
    if rpc == "SubmitTransaction":
        case.update(body=stack["submit"], cbor=True, key="py-submit")
    elif rpc == "SimulateTransaction":
        case.update(body=stack["simulate"], cbor=True)
    elif rpc == "RequestFaucet":
        case.update(body=json.dumps({"address": stack["recipient"]}).encode(), key="py-faucet")
    elif rpc == "ProduceBlock":
        case.update(key="py-produce")
    elif rpc == "ListBlocks":
        case["target"] += "?limit=2&order=asc"
    elif route["body"] == "json":
        case["body"] = b"{}"
    return case


def _request(route: dict, case: dict):
    db = symbol_database.Default()
    method = node_pb2.DESCRIPTOR.services_by_name["NodeService"].methods_by_name[route["rpc"]]
    request = db.GetSymbol(method.input_type.full_name)()
    response_type = db.GetSymbol(method.output_type.full_name)
    template = route["path"].split("/")
    actual = urlsplit(case["target"]).path.split("/")
    for i, segment in enumerate(template):
        if segment.startswith("{"):
            name = segment.strip("{}")
            value = "/".join(actual[i:]) if name == "path" else actual[i]
            field = request.DESCRIPTOR.fields_by_name[name]
            setattr(request, name, int(value) if field.cpp_type in (1, 2, 3, 4) else value)
    for key, value in parse_qsl(urlsplit(case["target"]).query):
        field = request.DESCRIPTOR.fields_by_name[key]
        setattr(request, key, int(value) if field.cpp_type in (1, 2, 3, 4) else value)
    if route["body"] == "cbor":
        request.tx = case["body"]
    elif route["body"] == "json":
        json_format.Parse(case["body"].decode(), request.body)
    return request, response_type


@pytest.mark.parametrize("route", [r for r in ROUTES if not r["stream"]], ids=lambda r: r["rpc"])
def test_every_method_matches_rest(stack, route) -> None:
    case = _case(route, stack)
    headers = {"Authorization": "Bearer " + case["token"]}
    if case["cbor"]:
        headers["Content-Type"] = "application/cbor"
    elif case["body"] is not None:
        headers["Content-Type"] = "application/json"
    if case["key"]:
        headers["Idempotency-Key"] = case["key"]
    rest = httpx.request(route["http"], stack["base"] + case["target"], headers=headers,
                         content=case["body"], timeout=30)
    request, response_type = _request(route, case)
    metadata = [("authorization", "Bearer " + case["token"])]
    if case["key"]:
        metadata.append(("idempotency-key", case["key"]))
    call = stack["channel"].unary_unary(
        f"/arne.v1.NodeService/{route['rpc']}",
        request_serializer=lambda m: m.SerializeToString(),
        response_deserializer=response_type.FromString,
    )
    try:
        reply, info = call.with_call(request, metadata=metadata, timeout=30)
        error = None
    except grpc.RpcError as exc:
        reply, info, error = None, None, exc
    if rest.status_code >= 400:
        assert error is not None, f"REST {rest.status_code}, gRPC succeeded"
        body = rest.json() if rest.headers.get("content-type", "").startswith("application/json") else {}
        want = (body.get("error") or {}).get("code") or f"HTTP_{rest.status_code}"
        assert grpc_server.reason(error) == want, (rest.status_code, rest.text, error)
        return
    assert error is None, f"REST {rest.status_code} {rest.text[:300]}, gRPC {error}"
    if case["key"] and route["rpc"] != "SubmitTransaction":
        # Submits are made safe to retry by returning the same hash, not by
        # the replay cache, so they carry no Idempotent-Replay header.
        replay = dict(info.initial_metadata()).get("idempotent-replay")
        assert replay == "true", "the gRPC call was not a replay of the REST call"
    if route["empty"]:
        return
    expected = response_type()
    json_format.Parse(rest.text, expected, ignore_unknown_fields=False)
    assert expected == reply


def test_event_stream_matches_rest(stack) -> None:
    route = next(r for r in ROUTES if r["stream"])
    target = "/v1/events?stream=blocks&from=1"
    frames = []
    with httpx.stream("GET", stack["base"] + target, timeout=10) as response:
        frame: dict = {}
        for line in response.iter_lines():
            if line == "":
                if frame.get("event"):
                    frames.append((frame.get("id"), frame["event"], json.loads(frame["data"])))
                frame = {}
                if len(frames) == 2:
                    break
                continue
            key, _, value = line.partition(":")
            frame[key] = value.lstrip(" ")
    request, response_type = _request(route, {"target": target, "body": None})
    call = stack["channel"].unary_stream(
        route["method"], request_serializer=lambda m: m.SerializeToString(),
        response_deserializer=response_type.FromString,
    )
    stream = call(request, timeout=10)
    got = []
    for message in stream:
        got.append((message.id, message.event,
                    json_format.MessageToDict(message.data, preserving_proto_field_name=True)))
        if len(got) == 2:
            stream.cancel()
            break
    want = []
    for frame_id, event, data in frames:
        parsed = response_type().data.__class__()
        json_format.ParseDict(data, parsed)
        want.append((frame_id, event, json_format.MessageToDict(parsed, preserving_proto_field_name=True)))
    assert got == want
