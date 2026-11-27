"""gRPC NodeService for the Python node.

Mirrors internal/grpcapi: every method calls the REST route the generated
table (routes.py) names, on this node's own REST listener, so
authentication, validation, idempotency, and error codes are the REST ones.
The proto is spec/proto/arne/v1/node.proto, generated from the OpenAPI
document; replies are decoded strictly, so a field the REST reply has and the
schema lacks is an INTERNAL error instead of being dropped.

Routes the Python REST API does not serve answer NOT_FOUND, exactly as they do
over REST.
"""

from __future__ import annotations

import json
from collections.abc import Iterator
from concurrent import futures
from typing import Any
from urllib.parse import quote, urlencode

import grpc
import httpx
from google.protobuf import descriptor, empty_pb2, json_format, message, symbol_database
from google.rpc import code_pb2, error_details_pb2, status_pb2
from grpc_health.v1 import health, health_pb2_grpc
from grpc_reflection.v1alpha import reflection
from grpc_status import rpc_status

from ..v1 import node_pb2
from .routes import ROUTES

SERVICE = "arne.v1.NodeService"
ERROR_DOMAIN = "arne.network"
FORWARDED = ("authorization", "traceparent", "x-request-id")
REPLY_HEADERS = ("idempotent-replay", "retry-after", "deprecation", "sunset", "link",
                 "traceparent", "x-request-id")

_HTTP_TO_CODE = {
    400: code_pb2.INVALID_ARGUMENT, 413: code_pb2.INVALID_ARGUMENT,
    415: code_pb2.INVALID_ARGUMENT, 422: code_pb2.INVALID_ARGUMENT,
    401: code_pb2.UNAUTHENTICATED, 403: code_pb2.PERMISSION_DENIED,
    404: code_pb2.NOT_FOUND, 409: code_pb2.ABORTED, 412: code_pb2.FAILED_PRECONDITION,
    429: code_pb2.RESOURCE_EXHAUSTED, 405: code_pb2.UNIMPLEMENTED, 501: code_pb2.UNIMPLEMENTED,
    503: code_pb2.UNAVAILABLE, 504: code_pb2.DEADLINE_EXCEEDED,
}


def to_json(msg: message.Message) -> Any:
    """Render a message the way the REST API writes JSON: proto field names,
    integers as JSON numbers (json_format would quote 64-bit ones), and only
    the fields that are set."""
    name = msg.DESCRIPTOR.full_name
    if name in ("google.protobuf.Struct", "google.protobuf.Value", "google.protobuf.ListValue"):
        return json_format.MessageToDict(msg)
    out: dict[str, Any] = {}
    for field, value in msg.ListFields():
        if field.message_type is not None and field.message_type.GetOptions().map_entry:
            value_field = field.message_type.fields_by_name["value"]
            out[field.name] = {k: _value(value_field, v) for k, v in value.items()}
        elif field.is_repeated:
            out[field.name] = [_value(field, v) for v in value]
        else:
            out[field.name] = _value(field, value)
    return out


def _value(field: descriptor.FieldDescriptor, value: Any) -> Any:
    if field.type == descriptor.FieldDescriptor.TYPE_MESSAGE:
        return to_json(value)
    if field.type == descriptor.FieldDescriptor.TYPE_BYTES:
        import base64

        return base64.b64encode(value).decode()
    return value


def _scalar(value: Any) -> str:
    if isinstance(value, bool):
        return "true" if value else "false"
    return str(value)


class _Call:
    def __init__(self, route: dict, base_url: str, client: httpx.Client, peer_secret: str) -> None:
        self.route = route
        self.peer_secret = peer_secret
        self.base_url = base_url
        self.client = client
        method = node_pb2.DESCRIPTOR.services_by_name["NodeService"].methods_by_name[route["rpc"]]
        db = symbol_database.Default()
        self.request_type = db.GetSymbol(method.input_type.full_name)
        self.response_type = db.GetSymbol(method.output_type.full_name)

    def build(self, request: message.Message, context: grpc.ServicerContext) -> dict:
        path = self.route["path"]
        for name in self.route["path_params"]:
            value = _scalar(getattr(request, name))
            if value == "":
                context.abort(grpc.StatusCode.INVALID_ARGUMENT, f"{name} is required")
            path = path.replace("{" + name + "}", "/".join(quote(s, safe="") for s in value.split("/")))
        query: list[tuple[str, str]] = []
        for name in self.route["query"]:
            if name in self.route["query_repeated"]:
                query.extend((name, _scalar(v)) for v in getattr(request, name))
            elif request.HasField(name):
                query.append((name, _scalar(getattr(request, name))))
        url = self.base_url + path + ("?" + urlencode(query) if query else "")
        headers = {"Accept": "application/json"}
        content: bytes | None = None
        if self.route["body"] == "json":
            body = to_json(request.body) if request.HasField("body") else {}
            content = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        elif self.route["body"] == "cbor":
            content = request.tx
            headers["Content-Type"] = "application/cbor"
        metadata = dict(context.invocation_metadata())
        for key in (*FORWARDED, *self.route["headers"]):
            if key in metadata:
                headers[key] = metadata[key]
        peer = context.peer() or ""
        if self.peer_secret and peer.startswith(("ipv4:", "ipv6:")):
            headers["X-Arne-Peer"] = peer.split(":", 1)[1].rsplit(":", 1)[0].strip("[]")
            headers["X-Arne-Peer-Secret"] = self.peer_secret
        return {"method": self.route["http"], "url": url, "headers": headers, "content": content}

    def reply_headers(self, response: httpx.Response, context: grpc.ServicerContext) -> None:
        md = [(k, response.headers[k]) for k in REPLY_HEADERS if k in response.headers]
        if md:
            context.send_initial_metadata(tuple(md))

    def unary(self, request: message.Message, context: grpc.ServicerContext) -> message.Message:
        response = self.client.request(**self.build(request, context))
        self.reply_headers(response, context)
        if response.status_code >= 400:
            _abort(context, response.status_code, response.content)
        if self.route["empty"]:
            return empty_pb2.Empty()
        out = self.response_type()
        try:
            json_format.Parse(response.text, out, ignore_unknown_fields=False)
        except json_format.ParseError as exc:
            context.abort(grpc.StatusCode.INTERNAL,
                          f"{self.route['rpc']}: the REST reply does not match the proto schema: {exc}")
        return out

    def stream(self, request: message.Message, context: grpc.ServicerContext) -> Iterator[message.Message]:
        spec = self.build(request, context)
        with self.client.stream(spec["method"], spec["url"], headers=spec["headers"],
                                timeout=httpx.Timeout(10.0, read=None)) as response:
            if response.status_code >= 400:
                _abort(context, response.status_code, response.read())
            self.reply_headers(response, context)
            frame: dict[str, str] = {}
            for line in response.iter_lines():
                if not context.is_active():
                    return
                if line == "":
                    out = self._frame(frame, context)
                    frame = {}
                    if out is not None:
                        yield out
                    continue
                key, _, value = line.partition(":")
                value = value[1:] if value.startswith(" ") else value
                if key == "data":
                    frame["data"] = frame.get("data", "") + value
                elif key in ("id", "event"):
                    frame[key] = value

    def _frame(self, frame: dict[str, str], context: grpc.ServicerContext) -> message.Message | None:
        if not frame.get("event") and not frame.get("data"):
            return None  # the opening retry frame or a comment
        out = self.response_type(event=frame.get("event", ""))
        if "id" in frame:
            out.id = frame["id"]
        if frame.get("data"):
            try:
                json_format.Parse(frame["data"], out.data, ignore_unknown_fields=False)
            except json_format.ParseError as exc:
                context.abort(grpc.StatusCode.INTERNAL, f"event does not match the proto schema: {exc}")
        return out


def _abort(context: grpc.ServicerContext, http_status: int, body: bytes) -> None:
    reason, text = f"HTTP_{http_status}", body.decode(errors="replace").strip()
    try:
        envelope = json.loads(body)
        if isinstance(envelope, dict) and isinstance(envelope.get("error"), dict):
            reason = envelope["error"].get("code") or reason
            text = envelope["error"].get("message") or text
    except ValueError:
        pass
    info = error_details_pb2.ErrorInfo(reason=reason, domain=ERROR_DOMAIN,
                                       metadata={"http_status": str(http_status)})
    detail = status_pb2.Status(code=_HTTP_TO_CODE.get(http_status, code_pb2.INTERNAL), message=text)
    detail.details.add().Pack(info)
    context.abort_with_status(rpc_status.to_status(detail))


def reason(error: grpc.RpcError) -> str | None:
    """The REST error code an error from this service carries."""
    status = rpc_status.from_call(error)
    if status is None:
        return None
    for any_detail in status.details:
        info = error_details_pb2.ErrorInfo()
        if any_detail.Unpack(info) and info.domain == ERROR_DOMAIN:
            return info.reason
    return None


def build_server(base_url: str, peer_secret: str = "", max_workers: int = 16) -> grpc.Server:
    """A gRPC server whose NodeService forwards to the REST API at base_url.
    peer_secret must equal the API's ApiConfig.peer_secret for rate limits to
    see each gRPC caller's address. Call add_insecure_port or
    add_secure_port, then start()."""
    client = httpx.Client(timeout=30.0)
    handlers: dict[str, grpc.RpcMethodHandler] = {}
    for route in ROUTES:
        call = _Call(route, base_url.rstrip("/"), client, peer_secret)
        kwargs = {
            "request_deserializer": call.request_type.FromString,
            "response_serializer": lambda m: m.SerializeToString(),
        }
        if route["stream"]:
            handlers[route["rpc"]] = grpc.unary_stream_rpc_method_handler(call.stream, **kwargs)
        else:
            handlers[route["rpc"]] = grpc.unary_unary_rpc_method_handler(call.unary, **kwargs)
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=max_workers))
    server.add_generic_rpc_handlers((grpc.method_handlers_generic_handler(SERVICE, handlers),))
    health_pb2_grpc.add_HealthServicer_to_server(health.HealthServicer(), server)
    reflection.enable_server_reflection(
        (SERVICE, reflection.SERVICE_NAME, "grpc.health.v1.Health"), server
    )
    return server
