#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
set -Eeo pipefail

cd /app
exec dumb-init -- ./zipreport-server -c config/config.json
