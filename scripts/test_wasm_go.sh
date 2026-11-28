#!/usr/bin/env bash
# Run the Go wasmtime tests: go test -tags wasmtime ./internal/wasm.
#
# Since Go 1.27 the go command refuses to link cgo archives that carry LLVM
# bitcode (an ".llvmbc" section), and the libwasmtime.a shipped in
# wasmtime-go v50 and v51 has one in every object. The bitcode is only
# there for link-time optimisation; the machine code is complete without it.
# This script copies the module into .cache/, removes the bitcode sections
# from the archive for this platform with objcopy, and tests against the
# copy through a temporary modfile, so go.mod and the module cache are left
# alone and Go's linker-input check still runs on what is linked.
#
# Drop this script once wasmtime-go ships archives without bitcode.
set -euo pipefail
cd "$(dirname "$0")/.."

module=github.com/bytecodealliance/wasmtime-go/v50
src=$(go list -m -f '{{.Dir}}' "$module")
version=$(go list -m -f '{{.Version}}' "$module")
case "$(go env GOOS)/$(go env GOARCH)" in
linux/amd64) dir=linux-x86_64 ;;
linux/arm64) dir=linux-aarch64 ;;
*)
  echo "test_wasm_go.sh: only linux/amd64 and linux/arm64 are handled" >&2
  exit 1
  ;;
esac

copy=$PWD/.cache/wasmtime-go-$version
if [[ ! -f "$copy/.stripped" ]]; then
  rm -rf "$copy"
  mkdir -p "$copy"
  cp -R "$src"/. "$copy"/
  chmod -R u+w "$copy"
  objcopy --remove-section=.llvmbc --remove-section=.llvmcmd "$copy/build/$dir/libwasmtime.a"
  touch "$copy/.stripped"
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp go.mod "$work/go.mod"
cp go.sum "$work/go.sum"
go mod edit -modfile="$work/go.mod" -replace="$module=$copy"
go test -modfile="$work/go.mod" -tags wasmtime ./internal/wasm "$@"
