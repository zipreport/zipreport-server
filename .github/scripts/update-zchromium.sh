#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Moves the pin in Dockerfile.zchromium to the newest zchromium release. Run it with `make update-zchromium`.
set -euo pipefail
cd "$(dirname "$0")/../.."
repo=https://github.com/zipreport/zchromium/releases

tag=$(basename "$(curl -fsSL --retry 3 --max-time 60 -o /dev/null -w '%{url_effective}' "$repo/latest")")
[[ $tag =~ ^([0-9]+(\.[0-9]+){3})-[0-9]+$ ]] || { echo "unexpected release name: $tag" >&2; exit 1; }
archive="zchromium-${BASH_REMATCH[1]}-linux-x64.tar.gz"
if grep -q "/download/$tag/$archive " Dockerfile.zchromium; then echo "Dockerfile.zchromium already has $tag"; exit 0; fi

# hash the archive itself, and compare it with the published hash
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL --retry 3 --max-time 600 -o "$tmp/$archive" "$repo/download/$tag/$archive"
curl -fsSL --retry 3 --max-time 60 -o "$tmp/$archive.sha256" "$repo/download/$tag/$archive.sha256"
(cd "$tmp" && sha256sum -c "$archive.sha256")
sum=$(sha256sum "$tmp/$archive" | cut -d' ' -f1)

sed -i -E -e "s|--checksum=sha256:[0-9a-f]{64}|--checksum=sha256:$sum|" \
  -e "s|https://github.com/zipreport/zchromium/releases/download/[^ ]+|$repo/download/$tag/$archive|" Dockerfile.zchromium
grep -q "/download/$tag/$archive " Dockerfile.zchromium && grep -q "$sum" Dockerfile.zchromium
echo "Dockerfile.zchromium now has $tag; run make sbom and make test-zchromium"
