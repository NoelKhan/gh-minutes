#!/usr/bin/env bash
# gh-minutes live (optional): read-only run against a real repo through your gh login.
# Usage: ci/live.sh OUT_DIR   (GH_MINUTES_LIVE=0 skips; GH_MINUTES_REPO picks the repo)
# The API client only sends GET requests; nothing is written to GitHub.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
ROOT=$PWD
OUT=${1:-.data/ci/live}
mkdir -p "$OUT"
REPO=${GH_MINUTES_REPO:-NoelKhan/Self-made}
if [ "${GH_MINUTES_LIVE:-1}" = 0 ]; then echo "SKIP: GH_MINUTES_LIVE=0"; exit 0; fi
if ! command -v gh >/dev/null || ! gh api rate_limit >/dev/null 2>&1; then
  echo "SKIP: gh is missing, not logged in or offline"; exit 0
fi
BIN=.data/bin/gh-minutes
[ -x "$BIN" ] || { echo "missing $BIN: run the static stage first"; exit 1; }
"$BIN" --repo "$REPO" --cache "$ROOT/.data/cache.db" >"$OUT/live-report.txt" || exit 1
"$BIN" --repo "$REPO" --cache "$ROOT/.data/cache.db" --json >"$OUT/live-report.json" || exit 1
python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$OUT/live-report.json" || exit 1
sed -n 1,12p "$OUT/live-report.txt"
echo "live report: $OUT/live-report.txt"
