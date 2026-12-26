#!/usr/bin/env bash
# Set the release version everywhere scripts/release.sh checks it:
#   scripts/bump_version.sh 0.2.0
set -euo pipefail
new="${1:?usage: scripts/bump_version.sh X.Y.Z}"
[[ "$new" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || { echo "not a semantic version: $new" >&2; exit 1; }
cd "$(dirname "$0")/.."
old="$(sed -n 's/^version = "\(.*\)"$/\1/p' pyproject.toml | head -n1)"
sed -i "0,/^version = \".*\"$/s//version = \"$new\"/" pyproject.toml
sed -i "s/^\tversion = \".*\"$/\tversion = \"$new\"/" cmd/arned/main.go
sed -i "s/^version: .*/version: $new/; s/^appVersion: .*/appVersion: \"$new\"/" deploy/helm/arne/Chart.yaml
sed -i "0,/^  tag: \".*\"$/s//  tag: \"$new\"/" deploy/helm/arne/values.yaml
sed -i "s/^| Release | \`.*\` |$/| Release | \`$new\` |/" docs/compatibility.md
sed -i "s/^__version__ = \".*\"$/__version__ = \"$new\"/" python/arne/__init__.py
sed -i "0,/^version = \".*\"$/s//version = \"$new\"/" crypto/core/Cargo.toml
sed -i "/^name = \"arne-crypto\"$/{n;s/^version = \".*\"$/version = \"$new\"/;}" crypto/core/Cargo.lock
sed -i "s/^\([[:space:]]*Version:[[:space:]]*\"\).*\",$/\1$new\",/" internal/consensus/app.go
sed -i "s/^\([[:space:]]*Data: \"arne\/1\", Version: \"\).*\", AppVersion: 1,$/\1$new\", AppVersion: 1,/" internal/consensus/pythonapp.go
old_escaped="${old//./\\.}"
sed -i "s/$old_escaped/$new/g" README.md
uv lock --quiet
python3 -I scripts/compat_matrix.py add-release "$new" >/dev/null
echo "version $new; review with: git diff (fill in the notes in spec/compatibility.json)"
