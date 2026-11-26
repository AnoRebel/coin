#!/usr/bin/env bash
# A Python validator and a Go validator, each its own process, run one chain.
# With two validators of equal power every block needs both signatures, so the
# chain only advances while the Python ledger agrees with the Go ledger on
# every app hash. Checks: blocks finalize, a payment submitted to either API
# lands on both, both report the same state root, the chain stalls while the
# Python validator is down and resumes when it restarts from its own store,
# and stopping leaves no bridge processes behind.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
bin="$work/arned"
pids=()
cleanup() {
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  wait 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

export ARNE_MNEMONIC="abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
go build -o "$bin" ./cmd/arned
"$bin" testnet init --root "$work/net" --nodes 2 --python-nodes 1 --api-base 18110 \
  --block-interval 500ms --python-cmd "uv run --project $PWD python -m arne.abci" > "$work/init.txt"
mapfile -t starts < <(grep '^arned start' "$work/init.txt" | sed "s#^arned#$bin#")

start() { # index
  bash -c "exec ${starts[$1]}" > "$work/node$1.log" 2>&1 &
  pids[$1]=$!
}
status() { curl -fsS --max-time 5 "http://127.0.0.1:$1/v1/status"; }
field() { python3 -c "import json,sys; print(json.load(sys.stdin)['$1'])"; }
wait_height() { # port minimum
  for _ in $(seq 120); do
    h=$(status "$1" 2>/dev/null | field height 2>/dev/null || echo 0)
    [ "$h" -ge "$2" ] && return 0
    sleep 0.5
  done
  echo "port $1 did not reach height $2" >&2; tail -20 "$work/node0.log" >&2; exit 1
}
same_root() {
  h=$(status 18111 | field height); wait_height 18110 "$h"; wait_height 18111 "$((h + 1))"
  for _ in $(seq 20); do
    a=$(status 18110); b=$(status 18111)
    if [ "$(echo "$a" | field height)" = "$(echo "$b" | field height)" ]; then
      [ "$(echo "$a" | field state_root)" = "$(echo "$b" | field state_root)" ] && return 0
      echo "state roots differ at the same height" >&2; exit 1
    fi
    sleep 0.2
  done
  echo "could not sample both nodes at one height" >&2; exit 1
}
balance() { ARNE_API="http://127.0.0.1:$1" "$bin" balance --address "$2" --asset arce:devnet; }

start 0; start 1
wait_height 18110 3; wait_height 18111 3
echo "mixed testnet: both validators finalize blocks"

to=arce-devnet1q8t23v9987ns9qmtrxqxs4cqqsqjll0pz5n0e0dx
curl -fsS --max-time 5 -X POST -H 'Content-Type: application/json' -d "{\"address\":\"$to\"}" http://127.0.0.1:18110/v1/faucet > /dev/null
ARNE_API=http://127.0.0.1:18111 "$bin" pay --mnemonic "$ARNE_MNEMONIC" --to "$to" --asset arce:devnet --amount 2.5 --wait > /dev/null
same_root
for port in 18110 18111; do
  got=$(balance $port "$to")
  [ "$got" = "102.50000000 ARCE" ] || { echo "port $port balance: $got" >&2; exit 1; }
done
echo "mixed testnet: payments through the Python and Go APIs land on both ledgers"

kill "${pids[0]}"; wait "${pids[0]}" 2>/dev/null || true
before=$(status 18111 | field height); sleep 3; after=$(status 18111 | field height)
[ "$after" -le "$((before + 1))" ] || { echo "chain advanced without the Python validator" >&2; exit 1; }
start 0
wait_height 18111 "$((after + 3))"
same_root
echo "mixed testnet: the chain waits for the Python validator and resumes after its restart"

for i in 0 1; do kill "${pids[$i]}"; done
wait 2>/dev/null || true
sleep 1
if pgrep -f "python3? -m arne.abci --genesis $work" > /dev/null; then
  echo "a bridge process outlived its validator" >&2; exit 1
fi
echo "mixed testnet: ok"
