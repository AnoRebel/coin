#!/usr/bin/env bash
# Builds the images and starts the compose stack for real: the default node
# and the CometBFT validator profile must both turn healthy on fresh volumes
# and answer /v1/status. Static config checks alone missed an image whose data
# directory the unprivileged user could not write.
set -euo pipefail
cd "$(dirname "$0")/../deploy"
export COMPOSE_PROJECT_NAME="arne-smoke-$$"
export VALIDATOR_MNEMONIC="abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
compose() { docker compose --profile validator --profile python "$@"; }
cleanup() { compose down -v --remove-orphans >/dev/null 2>&1 || true; }
trap cleanup EXIT

compose config -q
compose build node validator python
compose up -d --wait --wait-timeout 180 node validator python

status() {
  local port=$1 height
  height=$(curl -fsS "http://127.0.0.1:${port}/v1/status" | python3 -c 'import json,sys; print(json.load(sys.stdin)["height"])')
  [ "$height" -ge 1 ] || { echo "port $port: no blocks yet" >&2; return 1; }
  echo "port $port: height $height"
}
status 8080   # devnet node
status 8082   # CometBFT validator
status 8081   # Python node
# The same API over gRPC on every node, through reflection.
for port in 9090 9092 9091; do
  go run github.com/fullstorydev/grpcurl/cmd/grpcurl@v1.9.4 -plaintext -max-time 10 \
    "127.0.0.1:${port}" arne.v1.NodeService/GetStatus | grep -q '"network"' \
    || { echo "grpc on ${port} did not answer" >&2; exit 1; }
  echo "grpc ${port}: ok"
done
# Valkey and the validator's own database are reachable from the stack.
compose exec -T valkey valkey-cli ping | grep -q PONG
compose exec -T postgres psql -U arne -d arne_validator -tAc 'select 1' | grep -q 1
echo "compose smoke: ok"
