#!/usr/bin/env python3
"""Check docs/launch-checklist.md.

    scripts/launch_check.py                      report; fail only if the file is malformed
    scripts/launch_check.py --strict             fail while anything is open
    scripts/launch_check.py --release-tag vX.Y.Z strict for v1.0.0 and later, report otherwise

Malformed means: an item without an ID or owner, a duplicate ID, an owner that
is not a role in the owner table, or a checked item with no evidence. Open
means: an unchecked item, or a role or channel still marked TBD.

Only the standard library is used.
"""

from __future__ import annotations

import argparse
import re
import sys
from pathlib import Path

CHECKLIST = Path(__file__).resolve().parent.parent / "docs" / "launch-checklist.md"
ITEM = re.compile(
    r"^- \[(?P<done>[ xX])\] \*\*(?P<id>[A-Z]+\d+)\*\*(?: \*\(automated\)\*)? "
    r"Owner: (?P<owner>[^.]+)\. (?P<text>.*?)\s*Evidence:(?P<evidence>.*)$"
)
PLACEHOLDER = "TBD"


def table(lines: list[str], header: str) -> list[list[str]]:
    rows: list[list[str]] = []
    for i, line in enumerate(lines):
        if line.startswith("| " + header + " |"):
            for row in lines[i + 2:]:
                if not row.startswith("|"):
                    break
                rows.append([cell.strip() for cell in row.strip().strip("|").split("|")])
            break
    return rows


def check(path: Path) -> tuple[list[str], list[str], int, int]:
    lines = path.read_text(encoding="utf-8").splitlines()
    problems: list[str] = []
    open_items: list[str] = []
    owners = table(lines, "Role")
    channels = table(lines, "Channel")
    if not owners:
        problems.append("no owner table")
    roles = {row[0] for row in owners}
    for row in owners:
        if PLACEHOLDER in (row[2], row[3]):
            open_items.append(f"role {row[0]}: owner or contact is {PLACEHOLDER}")
    for row in channels:
        if row[-1] == PLACEHOLDER:
            open_items.append(f"channel {row[0]}: address is {PLACEHOLDER}")
    seen: set[str] = set()
    total = done = 0
    for number, line in enumerate(lines, 1):
        if not line.startswith("- ["):
            continue
        match = ITEM.match(line)
        if match is None:
            problems.append(f"line {number}: item does not follow the format")
            continue
        total += 1
        item = match["id"]
        if item in seen:
            problems.append(f"{item}: duplicate ID")
        seen.add(item)
        if match["owner"] not in roles:
            problems.append(f"{item}: owner {match['owner']!r} is not a role in the owner table")
        evidence = match["evidence"].strip()
        if match["done"] != " ":
            if not evidence:
                problems.append(f"{item}: checked without evidence")
            else:
                done += 1
        else:
            open_items.append(f"{item} ({match['owner']}): {match['text'][:90]}")
    if total == 0:
        problems.append("no checklist items")
    return problems, open_items, done, total


def strict_for(tag: str) -> bool:
    match = re.fullmatch(r"v?(\d+)\.(\d+)\.(\d+)(-.+)?", tag)
    if match is None:
        sys.exit(f"not a release tag: {tag}")
    return int(match[1]) >= 1 and match[4] is None


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--strict", action="store_true")
    parser.add_argument("--release-tag", default="")
    parser.add_argument("--file", type=Path, default=CHECKLIST)
    args = parser.parse_args()
    strict = args.strict or (bool(args.release_tag) and strict_for(args.release_tag))
    problems, open_items, done, total = check(args.file)
    for problem in problems:
        print("malformed:", problem, file=sys.stderr)
    print(f"launch checklist: {done} of {total} items done, {len(open_items)} open")
    for item in open_items:
        print("  open:", item)
    if problems:
        return 1
    if strict and open_items:
        print("launch blocked: the checklist is not complete", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
