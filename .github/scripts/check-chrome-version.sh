#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Usage: check-chrome-version.sh <browser.go or Dockerfile.zchromium> <stable version>
# Fails (1) when the pinned browser is more than max_behind major versions behind Stable, (2) when a version cannot be read.
set -euo pipefail
max_behind=1

have=$(sed -n -e 's/^const Version = "\([0-9.]*\)"$/\1/p' \
  -e 's|^ *https://.*/zchromium-\([0-9.]*\)-linux-x64\.tar\.gz .*|\1|p' "$1")
stable=$2
if ! [[ $have =~ ^[0-9]+(\.[0-9]+){3}$ && $stable =~ ^[0-9]+(\.[0-9]+){3}$ ]]; then
  echo "cannot read the versions: pinned='$have' stable='$stable'"
  exit 2
fi
# no "file.go: message": the setup-go problem matcher would show it as an error
echo "Pinned: $have, Stable: $stable ($(basename "$1"))"
if [ $((${stable%%.*} - ${have%%.*})) -gt "$max_behind" ]; then
  echo "The pinned browser is behind Stable: see docs/development.md, 'Updating the Chrome Version' or 'Building the zchromium image'"
  exit 1
fi
