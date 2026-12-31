#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Usage: check-chrome-version.sh <browser.go> <stable version>
# Fails (1) when the pinned Chrome is more than max_behind major versions behind Stable, (2) when a version cannot be read.
set -euo pipefail
max_behind=1

have=$(sed -n 's/^const Version = "\([0-9.]*\)"$/\1/p' "$1")
stable=$2
if ! [[ $have =~ ^[0-9]+(\.[0-9]+){3}$ && $stable =~ ^[0-9]+(\.[0-9]+){3}$ ]]; then
  echo "cannot read the versions: pinned='$have' stable='$stable'"
  exit 2
fi
echo "Pinned Chrome: $have, Stable: $stable"
if [ $((${stable%%.*} - ${have%%.*})) -gt "$max_behind" ]; then
  echo "The pinned Chrome is behind Stable: see README, 'Updating the Chrome Version'"
  exit 1
fi
