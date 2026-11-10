#!/usr/bin/env bash
# Build reproducible release artifacts, checksums, and an SPDX SBOM.
#
#   scripts/release.sh <version> [outdir]        build into outdir (default dist)
#   scripts/release.sh <version> <outdir> --check  rebuild and compare checksums
#
# The build is deterministic for a given Go toolchain: no VCS stamping, trimmed
# paths, sorted archive entries, zero mtimes, and a fixed SBOM timestamp.
set -euo pipefail

version="${1:?usage: scripts/release.sh <version> [outdir] [--check]}"
out="${2:-dist}"
mode="${3:-}"
commit="$(git rev-parse --short=12 HEAD)"
targets=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64)

python_version="$(sed -n 's/^version = "\(.*\)"$/\1/p' pyproject.toml | head -n1)"
if [[ "${version#v}" != "$python_version" ]]; then
	echo "release: tag ${version} does not match pyproject.toml version ${python_version}" >&2
	exit 1
fi

build() {
	local dir="$1"
	rm -rf "$dir"
	mkdir -p "$dir"
	for target in "${targets[@]}"; do
		local os="${target%/*}" arch="${target#*/}" staging
		staging="$(mktemp -d)"
		GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -buildvcs=false \
			-ldflags "-s -w -X main.version=${version} -X main.commit=${commit}" \
			-o "$staging/arned" ./cmd/arned
		cp README.md LICENSE "$staging/"
		tar --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -C "$staging" -cf - . \
			| gzip -n -9 >"$dir/arne-$version-$os-$arch.tar.gz"
		rm -rf "$staging"
	done
	SOURCE_DATE_EPOCH=0 go run ./cmd/sbom -name "arne-$version" -out "$dir/sbom.spdx.json"
	SOURCE_DATE_EPOCH=0 uv build --wheel --sdist --out-dir "$dir/python" >/dev/null
	(
		cd "$dir"
		sha256sum ./*.tar.gz ./python/* sbom.spdx.json >checksums.txt
	)
}

if [[ "$mode" == "--check" ]]; then
	rebuilt="$(mktemp -d)"
	trap 'rm -rf "$rebuilt"' EXIT
	build "$rebuilt"
	if ! diff -u "$out/checksums.txt" "$rebuilt/checksums.txt"; then
		echo "release: rebuild differs from $out" >&2
		exit 1
	fi
	echo "release: $out reproduces"
	exit 0
fi

build "$out"
echo "release: artifacts in $out"
cat "$out/checksums.txt"
