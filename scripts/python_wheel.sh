#!/usr/bin/env bash
# Build a platform wheel of the Python node with the Rust crypto core inside,
# then install it in a clean environment and exercise BLS and ML-DSA:
#   scripts/python_wheel.sh OUT_DIR
# Linux builds run in the manylinux_2_28 image for the host architecture (needs
# Docker) and are checked with auditwheel. macOS builds run natively for macOS
# 11 or newer. Both start from the sdist, the same input a user would build.
set -euo pipefail
mkdir -p "${1:?usage: python_wheel.sh OUT_DIR}"
out=$(cd "$1" && pwd)   # no realpath -m: BSD realpath on macOS lacks it
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$out"

uv build --sdist --out-dir "$work/sdist" >/dev/null
sdist=$(ls "$work"/sdist/arne-*.tar.gz)

case "$(uname -s)" in
Linux)
  arch=$(uname -m)
  docker run --rm -v "$work:/work" -v "$out:/out" \
    "quay.io/pypa/manylinux_2_28_${arch}" bash -euo pipefail -c '
      curl -sSf https://sh.rustup.rs | sh -s -- -y --quiet --profile minimal --default-toolchain stable
      . "$HOME/.cargo/env"
      mkdir /build && tar -xzf /work/sdist/arne-*.tar.gz -C /build --strip-components 1
      cargo build --quiet --release --locked --manifest-path /build/crypto/core/Cargo.toml
      ARNE_WHEEL_NATIVE_LIB=/build/crypto/core/target/release/libarne_crypto.so \
        /opt/python/cp314-cp314/bin/python -m pip wheel --quiet --no-deps --wheel-dir /build/dist /build
      auditwheel repair --plat "manylinux_2_28_$(uname -m)" --wheel-dir /out /build/dist/*.whl
      chown "'"$(id -u):$(id -g)"'" /out/*.whl'
  ;;
Darwin)
  export MACOSX_DEPLOYMENT_TARGET=11.0
  mkdir "$work/build" && tar -xzf "$sdist" -C "$work/build" --strip-components 1
  cargo build --quiet --release --locked --manifest-path "$work/build/crypto/core/Cargo.toml"
  ARNE_WHEEL_NATIVE_LIB="$work/build/crypto/core/target/release/libarne_crypto.dylib" \
    ARNE_WHEEL_PLAT="macosx_11_0_$(uname -m)" \
    uv build --wheel --out-dir "$out" "$work/build" >/dev/null
  ;;
*)
  echo "python_wheel.sh builds on Linux and macOS only" >&2
  exit 1
  ;;
esac

wheel=$(ls -t "$out"/arne-*-py3-none-*.whl | head -1)
uv venv --quiet --python 3.14 "$work/venv"
uv pip install --quiet --python "$work/venv/bin/python" "$wheel"
env -u ARNE_CRYPTO_LIB "$work/venv/bin/python" -I - <<'PY'
from arne import core

assert core.available(), "the wheel does not load its crypto core"
assert "_native" in str(core.library_path()), core.library_path()
seed = bytes(range(32))
secret = core.bls_secret_from_seed(seed)
assert core.bls_verify(core.bls_public_key(secret), b"m", core.bls_sign(secret, b"m"))
signature = core.ml_dsa_sign(seed, b"m", b"")
assert core.ml_dsa_verify(core.ml_dsa_public_key(seed), b"m", b"", signature)
print("wheel: crypto core loads; BLS and ML-DSA sign and verify")
PY
commit=${ARNE_COMMIT:-$(git describe --always --abbrev=40 --dirty --exclude='*')}
"$work/venv/bin/arne" version --json | grep -q "\"commit\": \"$commit\"" || {
  echo "the wheel does not name commit $commit" >&2
  exit 1
}
echo "wheel: $(basename "$wheel")"
