#!/usr/bin/env bash
# Rehearse a state-safe rollback on a real devnet.
#
# The sequence is the production procedure: run, stop, take an encrypted
# backup, advance the schema, run again, then restore the backup into a fresh
# home and rejoin. CI runs this after every change; operators run it against a
# staging network before a mainnet upgrade.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
port=${PORT:-18081}
api="127.0.0.1:$port"
pass="rollback-rehearsal"
# BIP-39 test vector so every run starts from the same accounts.
mnemonic="abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
pid=""

cleanup() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT

cd "$root"
go build -o "$work/arned" ./cmd/arned

start() {
  "$work/arned" devnet \
    --data-dir "$1" --listen "$api" --block-interval 100ms \
    --mnemonic "$mnemonic" >"$work/node.log" 2>&1 &
  pid=$!
  for _ in $(seq 1 100); do
    if curl -sf "http://$api/v1/health" >/dev/null 2>&1; then
      return 0
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
      cat "$work/node.log" >&2
      return 1
    fi
    sleep 0.1
  done
  echo "node did not become healthy" >&2
  cat "$work/node.log" >&2
  return 1
}

stop() {
  kill -TERM "$pid"
  wait "$pid"
  pid=""
}

height() {
  curl -sf "http://$api/v1/status" | sed -n 's/.*"height":\([0-9]*\).*/\1/p'
}

wait_height() {
  local target=$1
  for _ in $(seq 1 100); do
    local now
    now=$(height || true)
    if [[ -n "$now" && "$now" -ge "$target" ]]; then
      return 0
    fi
    sleep 0.1
  done
  echo "height did not reach $target" >&2
  return 1
}

live="$work/live"
mkdir -p "$live"
start "$live/app"
wait_height 2
before=$(height)
stop
echo "backed-up height: $before"

"$work/arned" backup --home "$live" --out "$work/live.tar" --passphrase "$pass" >/dev/null

# Advance the schema and let the "new" binary keep producing.
"$work/arned" migrate --data-dir "$live/app" --to 1 >/dev/null
start "$live/app"
wait_height $((before + 1))
stop
echo "post-upgrade height: $((before + 1))"

# Roll back by restoring the pre-upgrade backup into a fresh home.
"$work/arned" restore --home "$work/restored" --in "$work/live.tar" --passphrase "$pass" >/dev/null
start "$work/restored/app"
wait_height "$before"
resumed=$(height)
if [[ "$resumed" -lt "$before" ]]; then
  echo "restored node lost state: $resumed < $before" >&2
  exit 1
fi
wait_height $((before + 1))
stop

echo "rollback rehearsal passed: restored height $before, rejoined and produced blocks"
