#!/usr/bin/env bash
# Run one validator from each of two arned binaries on one network:
#   scripts/compat_pair.sh <older arned> <newer arned>
# With two validators of equal power every block needs both, so any
# disagreement (app hash, validator set, block format) stops the chain. Passes
# when both nodes reach height 8 and report the same state root there.
set -euo pipefail
old=$(realpath "${1:?usage: compat_pair.sh <older arned> <newer arned>}")
new=$(realpath "${2:?usage: compat_pair.sh <older arned> <newer arned>}")
work=$(mktemp -d)
pids=()
cleanup() {
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  wait 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT
export ARNE_MNEMONIC="abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
echo "pair: $("$old" version | head -1) with $("$new" version | head -1)"
"$new" testnet init --root "$work/net" --nodes 2 --api-base 18130 --block-interval 500ms > "$work/init.txt"
mapfile -t starts < <(grep '^arned start' "$work/init.txt")
bash -c "exec ${starts[0]/#arned/$old}" > "$work/old.log" 2>&1 & pids+=($!)
bash -c "exec ${starts[1]/#arned/$new}" > "$work/new.log" 2>&1 & pids+=($!)

status() { curl -fsS --max-time 5 "http://127.0.0.1:$1/v1/status" 2>/dev/null; }
for _ in $(seq 120); do
  a=$(status 18130 | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["height"], d["state_root"])' 2>/dev/null || true)
  b=$(status 18131 | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["height"], d["state_root"])' 2>/dev/null || true)
  if [[ -n "$a" && "$a" == "$b" && "${a%% *}" -ge 8 ]]; then
    echo "pair: both at height ${a%% *} with root ${a#* }"
    exit 0
  fi
  sleep 0.5
done
echo "pair: the two releases did not finalize together (old: ${a:-down}, new: ${b:-down})" >&2
grep -iE "wrong Block.Header.AppHash|CONSENSUS FAILURE|panic" "$work"/*.log | head -5 >&2 || true
exit 1
