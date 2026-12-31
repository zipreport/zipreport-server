#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Usage: render-check.sh <image> [zchromium]
# Starts the image and renders a PDF with it. With "zchromium" it also checks that zchromium made the PDF: the page asks
# for 4x6 inch paper only in a browser that knows footnotes, which the pinned Chrome does not.
set -euo pipefail
image=$1
want=${2:-}
port=${PORT:-6543}
name="zipreport-render-check-$$"
tmp=$(mktemp -d)
trap 'docker rm -f "$name" >/dev/null 2>&1; rm -rf "$tmp"' EXIT

cat > "$tmp/report.html" <<'EOF'
<!DOCTYPE html><title>check</title><p>check</p>
<script>
if (CSS.supports('float', 'footnote'))
  document.head.insertAdjacentHTML('beforeend', '<style>@page { size: 4in 6in; margin: 0 }</style>');
</script>
EOF
python3 -c 'import sys, zipfile; zipfile.ZipFile(sys.argv[1], "w").write(sys.argv[2], "report.html")' "$tmp/report.zpt" "$tmp/report.html"

key=$(openssl rand -hex 32)
[ -z "${GITHUB_ACTIONS:-}" ] || echo "::add-mask::$key"
docker run -d --name "$name" -p "$port:6543" -e ZIPREPORT_API_KEY="$key" "$image" >/dev/null
for _ in $(seq 1 30); do
  curl -s -o /dev/null --max-time 5 "http://localhost:$port/" && break
  sleep 1
done
code=$(curl -s --max-time 120 -o "$tmp/out.pdf" -w '%{http_code}' -X POST "http://localhost:$port/v2/render" \
  -H "X-Auth-Key: $key" -F "report=@$tmp/report.zpt" -F page_size=A4 -F margins=standard -F css_page_size=true) || true
if [ "$code" != 200 ] || [ "$(head -c 4 "$tmp/out.pdf")" != "%PDF" ]; then
  echo "$image cannot render (HTTP $code)"
  docker logs "$name"
  exit 1
fi
small=no
if grep -aqE '/MediaBox \[0 0 288(\.0+)? 432(\.0+)?\]' "$tmp/out.pdf"; then small=yes; fi
if { [ "$want" = zchromium ] && [ "$small" = no ]; } || { [ -z "$want" ] && [ "$small" = yes ]; }; then
  echo "$image rendered with the wrong browser"
  exit 1
fi
echo "$image rendered a PDF${want:+ with $want}"
