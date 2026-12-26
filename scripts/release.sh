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

# Every place that names the release version must agree with the tag.
want="${version#v}"
check_version() { # file found
	if [[ "$2" != "$want" ]]; then
		echo "release: tag ${version} does not match $1 (${2:-missing})" >&2
		exit 1
	fi
}
check_version pyproject.toml "$(sed -n 's/^version = "\(.*\)"$/\1/p' pyproject.toml | head -n1)"
check_version "cmd/arned/main.go version" "$(sed -n 's/^\tversion = "\(.*\)"$/\1/p' cmd/arned/main.go | head -n1)"
check_version "Chart.yaml version" "$(sed -n 's/^version: //p' deploy/helm/arne/Chart.yaml)"
check_version "Chart.yaml appVersion" "$(sed -n 's/^appVersion: "\(.*\)"$/\1/p' deploy/helm/arne/Chart.yaml)"
check_version "values.yaml image.tag" "$(sed -n 's/^  tag: "\(.*\)"$/\1/p' deploy/helm/arne/values.yaml | head -n1)"
check_version "docs/compatibility.md release" "$(sed -n 's/^| Release | `\(.*\)` |$/\1/p' docs/compatibility.md)"
check_version "crypto/core/Cargo.toml version" "$(sed -n 's/^version = "\(.*\)"$/\1/p' crypto/core/Cargo.toml | head -n1)"
check_version "crypto/core/Cargo.lock arne-crypto version" "$(sed -n '/^name = "arne-crypto"$/{n;s/^version = "\(.*\)"$/\1/p;}' crypto/core/Cargo.lock)"
check_version "README.md current release" "$(sed -n 's/^The current release is \*\*\(.*\)\*\*, .*$/\1/p' README.md | head -n1)"
check_version "internal/consensus/app.go ABCI version" "$(sed -n 's/^[[:space:]]*Version:[[:space:]]*"\(.*\)",$/\1/p' internal/consensus/app.go | head -n1)"
check_version "internal/consensus/pythonapp.go bridge version" "$(sed -n 's/^[[:space:]]*Data: "arne\/1", Version: "\(.*\)", AppVersion: 1,$/\1/p' internal/consensus/pythonapp.go | head -n1)"
check_version "python/arne/__init__.py __version__" "$(sed -n 's/^__version__ = "\(.*\)"$/\1/p' python/arne/__init__.py | head -n1)"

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
	rm -f "$dir/python/.gitignore"   # uv drops a one-byte "*" there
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
