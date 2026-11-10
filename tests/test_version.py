"""CLI compatibility identifiers must match the Go node."""

from __future__ import annotations

import json

from arne import cli, types
from arne.node import PROTOCOL_VERSION, SCHEMA_VERSION


def test_version_json(capsys) -> None:
    assert cli.main(["version", "--json"]) == 0
    info = json.loads(capsys.readouterr().out)
    assert info == {
        "version": info["version"],
        "commit": "unknown",
        "protocol": PROTOCOL_VERSION,
        "tx_version": types.CURRENT_TX_VERSION,
        "schema_version": SCHEMA_VERSION,
    }
    assert info["version"]


def test_version_text(capsys) -> None:
    assert cli.main(["version"]) == 0
    out = capsys.readouterr().out
    assert f"protocol {PROTOCOL_VERSION}" in out
    assert f"tx version {types.CURRENT_TX_VERSION}" in out
    assert f"schema version {SCHEMA_VERSION}" in out
