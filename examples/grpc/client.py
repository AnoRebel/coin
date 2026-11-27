"""Minimal Python gRPC client for a node started with --grpc-listen.

    uv run python examples/grpc/client.py 127.0.0.1:9090 arce-devnet1...
"""

from __future__ import annotations

import sys

import grpc
from arne.v1 import node_pb2, node_pb2_grpc


def main(addr: str, address: str) -> None:
    with grpc.insecure_channel(addr) as channel:
        node = node_pb2_grpc.NodeServiceStub(channel)
        status = node.GetStatus(node_pb2.GetStatusRequest())
        print(f"{status.network} at height {status.height}")
        account = node.GetAccount(node_pb2.GetAccountRequest(address=address))
        for asset, amount in account.balances.items():
            print(f"{asset}: {amount} base units")
        try:
            node.GetAsset(node_pb2.GetAssetRequest(id="nope:devnet"))
        except grpc.RpcError as exc:
            print(f"GetAsset nope:devnet -> {exc.code().name}: {exc.details()}")


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2])
