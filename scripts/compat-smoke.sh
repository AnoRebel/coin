#!/usr/bin/env bash
# Fail when the Go and Python implementations disagree on the compatibility
# identifiers that must match for them to interoperate.
set -euo pipefail

cd "$(dirname "$0")/.."

go_json=$(go run ./cmd/arned version --json)
py_json=$(uv run arne version --json)

python3 - "$go_json" "$py_json" <<'PY'
import json
import sys

go = json.loads(sys.argv[1])
py = json.loads(sys.argv[2])
fields = ("protocol", "tx_version", "schema_version")
bad = False
for field in fields:
    same = go.get(field) == py.get(field)
    print(f"{field:14s} go={go.get(field)!s:10s} python={py.get(field)!s:10s} {'ok' if same else 'MISMATCH'}")
    bad = bad or not same
if go.get("version") != py.get("version"):
    print(f"note: release versions differ (go {go.get('version')}, python {py.get('version')})")
sys.exit(1 if bad else 0)
PY
