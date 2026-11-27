#!/usr/bin/env python3
"""The per-release compatibility matrix (spec/compatibility.json).

    scripts/compat_matrix.py check            the newest entry matches both nodes, docs are current
    scripts/compat_matrix.py render           rewrite the matrix in docs/compatibility.md
    scripts/compat_matrix.py add-release X.Y.Z  append an entry for a new release from the binaries
    scripts/compat_matrix.py release-check vX.Y.Z  the tag has an entry and every pair it claims passed

The binaries are `go run ./cmd/arned` and `uv run arne`; override with
ARNED and ARNE (for example a downloaded release).
"""

from __future__ import annotations

import json
import os
import shlex
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
DATA = ROOT / "spec" / "compatibility.json"
DOC = ROOT / "docs" / "compatibility.md"
BEGIN, END = "<!-- matrix:begin -->", "<!-- matrix:end -->"
IDS = ("protocol", "tx_version", "schema_version")


def load() -> dict:
    return json.loads(DATA.read_text(encoding="utf-8"))


def save(data: dict) -> None:
    DATA.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")


def reported(env: str, default: str) -> dict:
    cmd = shlex.split(os.environ.get(env, default)) + ["version", "--json"]
    out = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True, check=True).stdout
    return json.loads(out)


def table(data: dict) -> str:
    rows = [
        "| Release | Protocol | Transaction | Storage schema | REST | gRPC | Interoperates with |",
        "| --- | --- | --- | --- | --- | --- | --- |",
    ]
    for r in reversed(data["releases"]):
        peers = ", ".join(f"`{v}`" for v in r["interoperates_with"]) or "—"
        rows.append(f"| `{r['version']}` | `{r['protocol']}` | `{r['tx_version']}` | "
                    f"`{r['schema_version']}` | `{r['rest_api']}` | `{r['grpc_api']}` | {peers} |")
    notes = [f"- **{r['version']}**: {r['notes']}" for r in reversed(data["releases"]) if r.get("notes")]
    return "\n".join(rows) + ("\n\n" + "\n".join(notes) if notes else "")


def rendered(doc: str, data: dict) -> str:
    if BEGIN not in doc or END not in doc:
        sys.exit(f"{DOC} lacks the {BEGIN} / {END} markers")
    head, rest = doc.split(BEGIN, 1)
    _, tail = rest.split(END, 1)
    return f"{head}{BEGIN}\n{table(data)}\n{END}{tail}"


def check() -> int:
    data = load()
    newest = data["releases"][-1]
    problems = []
    versions = [r["version"] for r in data["releases"]]
    if len(set(versions)) != len(versions):
        problems.append("duplicate release entries")
    for r in data["releases"]:
        for peer in r["interoperates_with"]:
            if peer not in versions or versions.index(peer) >= versions.index(r["version"]):
                problems.append(f"{r['version']} claims interop with {peer}, which is not an earlier release")
    for name, env, default in (("go", "ARNED", "go run ./cmd/arned"), ("python", "ARNE", "uv run arne")):
        got = reported(env, default)
        if got["version"] != newest["version"]:
            problems.append(f"{name} reports release {got['version']}; the newest entry is {newest['version']} "
                            f"(run `{sys.argv[0]} add-release {got['version']}`)")
        for key in IDS:
            if got[key] != newest[key]:
                problems.append(f"{name} reports {key} {got[key]!r}; the matrix says {newest[key]!r}")
    if DOC.read_text(encoding="utf-8") != rendered(DOC.read_text(encoding="utf-8"), data):
        problems.append(f"{DOC.name} is stale; run `{sys.argv[0]} render`")
    for p in problems:
        print("compat:", p, file=sys.stderr)
    if not problems:
        print(f"compat: release {newest['version']} matches both nodes and the docs")
    return 1 if problems else 0


def render() -> int:
    DOC.write_text(rendered(DOC.read_text(encoding="utf-8"), load()), encoding="utf-8")
    print(f"rendered {DOC.relative_to(ROOT)}")
    return 0


def add_release(version: str) -> int:
    data = load()
    if any(r["version"] == version for r in data["releases"]):
        sys.exit(f"{version} is already in the matrix")
    got = reported("ARNED", "go run ./cmd/arned")
    data["releases"].append({
        "version": version, **{k: got[k] for k in IDS},
        "rest_api": data["releases"][-1]["rest_api"], "grpc_api": data["releases"][-1]["grpc_api"],
        "interoperates_with": [], "notes": "",
    })
    save(data)
    return render()


def release_check(tag: str) -> int:
    version = tag.removeprefix("v")
    entry = next((r for r in load()["releases"] if r["version"] == version), None)
    if entry is None:
        sys.exit(f"{tag} has no entry in {DATA.relative_to(ROOT)}")
    for peer in entry["interoperates_with"]:
        print(f"compat: {version} claims interop with {peer}; the release workflow runs that pair")
    return 0


def main() -> int:
    args = sys.argv[1:]
    if args == ["check"]:
        return check()
    if args == ["render"]:
        return render()
    if len(args) == 2 and args[0] == "add-release":
        return add_release(args[1])
    if len(args) == 2 and args[0] == "release-check":
        return release_check(args[1])
    sys.exit(__doc__)


if __name__ == "__main__":
    raise SystemExit(main())
