#!/usr/bin/env bash
# Lint the Helm chart and validate every rendered object against the
# Kubernetes schemas, across the configurations the docs describe.
# Needs `helm` and `kubeconform` on PATH.
set -euo pipefail

chart="$(dirname "$0")/../deploy/helm/arne"
k8s="${KUBERNETES_VERSION:-1.35.0}"
out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT

cases=(
  ""
  "--set connector.enabled=true --set connector.mnemonic=test"
  "--set node.tls.secretName=arne-tls --set node.tls.clientCASecret=arne-ca --set node.podDisruptionBudget.enabled=true --set ingress.enabled=true --set ingress.host=coin.example.net --set ingress.tlsSecretName=web-tls --set connector.enabled=true --set connector.existingSecret=arne-connector --set connector.caSecret=arne-node-ca"
  "--set networkPolicy.enabled=false --set node.persistence.enabled=false"
  "--set node.grpc.enabled=true --set node.grpc.port=9443 --set node.tls.secretName=arne-tls"
)

for i in "${!cases[@]}"; do
  # shellcheck disable=SC2086 # each case is a list of flags
  helm lint "$chart" --strict ${cases[$i]} >/dev/null
  # shellcheck disable=SC2086
  helm template arne "$chart" ${cases[$i]} >"$out/case-$i.yaml"
done

kubeconform -strict -summary -kubernetes-version "$k8s" "$out"/case-*.yaml

if helm template arne "$chart" --set ingress.enabled=true >/dev/null 2>&1; then
  echo "an Ingress without a host rendered" >&2
  exit 1
fi
if helm template arne "$chart" --set ingress.enabled=true --set 'ingress.host=*.example.net' | grep -q -- --allow-origin; then
  echo "a wildcard ingress host reached --allow-origin, which the node refuses" >&2
  exit 1
fi
echo "helm: ${#cases[@]} configurations lint and validate"
