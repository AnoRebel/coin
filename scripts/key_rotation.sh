#!/usr/bin/env bash
# Validator key separation and rotation on a mixed network.
#
# Node 0 runs the Python ledger; node 1 runs the Go ledger with its consensus
# key moved out to `arned signer run`. With two validators of equal power
# every block needs both signatures, so the chain stalls if node 1 misses one.
# The script rotates node 1's key while the chain runs and checks: the node
# never had the key file, the validator set now holds the new key, the chain
# never stalled during the switch, the old key stopped signing at the switch
# height, and the signer resumes with the new key after a restart.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
bin="$work/arned"
pids=()
cleanup() {
  status=$?
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  wait 2>/dev/null || true
  if [ -n "${KEEP_LOGS:-}" ] && [ "$status" -ne 0 ]; then echo "logs kept in $work" >&2; else rm -rf "$work"; fi
}
trap cleanup EXIT
export ARNE_MNEMONIC="abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"

go build -o "$bin" ./cmd/arned
"$bin" testnet init --root "$work/net" --nodes 2 --python-nodes 1 --api-base 18120 \
  --block-interval 500ms --python-cmd "uv run --project $PWD python -m arne.abci" > "$work/init.txt"
mapfile -t starts < <(grep '^arned start' "$work/init.txt" | sed "s#^arned#$bin#")
chain=$(sed -n 's/^chain: *//p' "$work/init.txt")

# Move node 1's consensus key to the signer's own directory.
mkdir -m 700 "$work/signer"
mv "$work/net/node-1/config/priv_validator_key.json" "$work/signer/key.json"
mv "$work/net/node-1/data/priv_validator_state.json" "$work/signer/state.json"
sock="unix://$work/signer.sock"

run() { # name command...
  local name=$1; shift
  "$@" > "$work/$name.log" 2>&1 &
  pids+=($!)
  eval "pid_$name=$!"
}
run node0 bash -c "exec ${starts[0]}"
run node1 bash -c "exec ${starts[1]} --priv-validator-laddr $sock"
sleep 1
run signer "$bin" signer run --key "$work/signer/key.json" --state "$work/signer/state.json" \
  --node "$sock" --chain-id "$chain" --plan "$work/signer/plan.json"

status() { curl -fsS --max-time 5 "http://127.0.0.1:$1/v1/status" | python3 -c "import json,sys; print(json.load(sys.stdin)['height'])"; }
wait_height() {
  for _ in $(seq 120); do
    [ "$(status "$1" 2>/dev/null || echo 0)" -ge "$2" ] && return 0
    sleep 0.5
  done
  echo "port $1 did not reach height $2" >&2; tail -n 20 "$work/node1.log" "$work/signer.log" >&2; exit 1
}
validators() { # rpc port
  curl -fsS --max-time 5 "http://${1}/validators" | python3 -c "
import base64, json, sys
for v in json.load(sys.stdin)['result']['validators']:
    print(base64.b64decode(v['pub_key']['value']).hex())" | sort
}
rpc1=$(echo "${starts[1]}" | sed -n 's#.*--rpc tcp://\([^ ]*\).*#\1#p')

wait_height 18121 3
[ ! -e "$work/net/node-1/config/priv_validator_key.json" ] || { echo "node 1 created a key file" >&2; exit 1; }
echo "key separation: node 1 signs through the signer and holds no key file"

old=$(python3 -c "import json,base64; print(base64.b64decode(json.load(open('$work/signer/key.json'))['pub_key']['value']).hex())")
"$bin" signer keygen --dir "$work/signer/next" > /dev/null
new=$(python3 -c "import json,base64; print(base64.b64decode(json.load(open('$work/signer/next/priv_validator_key.json'))['pub_key']['value']).hex())")

# Sample the height every 200 ms through the rotation; a stall shows up as a
# gap with no new block.
( for _ in $(seq 75); do echo "$(date +%s.%N) $(status 18121 2>/dev/null || echo -)"; sleep 0.2; done ) > "$work/heights.txt" &
sampler=$!
ARNE_API=http://127.0.0.1:18121 "$bin" signer rotate --key "$work/signer/key.json" \
  --new-key "$work/signer/next/priv_validator_key.json" \
  --new-state "$work/signer/next/priv_validator_state.json" --plan "$work/signer/plan.json"
switch=$(python3 -c "import json; print(json.load(open('$work/signer/plan.json'))['switch_height'])")
wait_height 18121 "$((switch + 5))"
wait "$sampler"

set_now=$(validators "$rpc1")
echo "$set_now" | grep -qx "$new" || { echo "new key not in the validator set" >&2; exit 1; }
if echo "$set_now" | grep -qx "$old"; then echo "old key still in the validator set" >&2; exit 1; fi
old_last=$(python3 -c "import json; print(json.load(open('$work/signer/state.json'))['height'])")
new_last=$(python3 -c "import json; print(json.load(open('$work/signer/next/priv_validator_state.json'))['height'])")
[ "$old_last" -lt "$switch" ] || { echo "old key signed at $old_last, switch was $switch" >&2; exit 1; }
[ "$new_last" -ge "$switch" ] || { echo "new key has not signed" >&2; exit 1; }
python3 - "$work/heights.txt" <<'PY'
import sys
rows = [line.split() for line in open(sys.argv[1])]
rows = [(float(t), int(h)) for t, h in rows if h != "-"]
gap, since = 0.0, rows[0]
for t, h in rows[1:]:
    if h > since[1]:
        since = (t, h)
    gap = max(gap, t - since[0])
# 500 ms blocks; a missed block for the rotating validator stops the chain.
if gap > 3.0:
    sys.exit(f"chain stalled for {gap:.1f}s during the rotation")
print(f"rotation: longest wait for a block {gap:.1f}s over heights {rows[0][1]}..{rows[-1][1]}")
PY
echo "rotation: switched to the new key at height $switch with no stall; old key last signed at $old_last"

kill "$pid_signer"; wait "$pid_signer" 2>/dev/null || true
h=$(status 18121)
run signer2 "$bin" signer run --key "$work/signer/key.json" --state "$work/signer/state.json" \
  --node "$sock" --chain-id "$chain" --plan "$work/signer/plan.json"
wait_height 18121 "$((h + 5))"
[ "$(python3 -c "import json; print(json.load(open('$work/signer/state.json'))['height'])")" = "$old_last" ] || {
  echo "the old key signed after the signer restarted" >&2; exit 1; }
for port in 18120 18121; do
  curl -fsS --max-time 5 "http://127.0.0.1:$port/v1/status" | python3 -c "import json,sys; d=json.load(sys.stdin); print(d['height'], d['state_root'])"
done | sort -n | awk 'NR==1{h=$1;r=$2} NR==2 && $1==h && $2!=r {print "roots differ" > "/dev/stderr"; exit 1}'
# The signer's key directory backs up like a node home: encrypted, and
# verified by restoring it somewhere new.
kill "$pid_signer2"; wait "$pid_signer2" 2>/dev/null || true
ARNE_BACKUP_PASSPHRASE=test-passphrase "$bin" backup --home "$work/signer" --out "$work/signer.bak" > /dev/null
if grep -q "priv_key" "$work/signer.bak"; then echo "backup is not encrypted" >&2; exit 1; fi
if ARNE_BACKUP_PASSPHRASE=wrong "$bin" restore --home "$work/bad" --in "$work/signer.bak" > /dev/null 2>&1; then
  echo "restore accepted a wrong passphrase" >&2; exit 1
fi
ARNE_BACKUP_PASSPHRASE=test-passphrase "$bin" restore --home "$work/restored" --in "$work/signer.bak" > /dev/null
cmp "$work/signer/next/priv_validator_key.json" "$work/restored/next/priv_validator_key.json"
echo "key backup: encrypted, refused with a wrong passphrase, restored byte for byte"
echo "key rotation: ok"
