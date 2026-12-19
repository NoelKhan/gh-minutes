#!/usr/bin/env bash
# gh-minutes e2e: run the built binary on the demo fixture. Usage: ci/e2e.sh OUT_DIR
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
OUT=${1:-.data/ci/e2e}
mkdir -p "$OUT"
BIN=.data/bin/gh-minutes
FIX=testdata/demo/api.json
ARGS=(--fixtures "$FIX" --now 2026-12-19T12:00:00Z --owner acme)
[ -x "$BIN" ] || { echo "missing $BIN: run the static stage first"; exit 1; }
fails=0
check() { # name expected_rc cmd...
  local name=$1 want=$2; shift 2
  "$@" >"$OUT/e2e-$name.out" 2>&1
  local rc=$?
  if [ "$rc" = "$want" ]; then echo "ok   $name (exit $rc)"; else echo "FAIL $name: exit $rc, want $want"; sed 's/^/     /' "$OUT/e2e-$name.out" | head -n 20; fails=$((fails+1)); fi
}
check text 0 "$BIN" "${ARGS[@]}"
if grep -q 'Billed minutes  2,330' "$OUT/e2e-text.out"; then echo "ok   text shows 2,330 billed"; else echo "FAIL text lacks 'Billed minutes  2,330'"; fails=$((fails+1)); fi
if diff -q testdata/demo/report.txt "$OUT/e2e-text.out" >/dev/null; then echo "ok   text matches golden"; else echo "FAIL text differs from testdata/demo/report.txt"; fails=$((fails+1)); fi
check json 0 "$BIN" "${ARGS[@]}" --json
if python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$OUT/e2e-json.out"; then echo "ok   --json parses"; else echo "FAIL --json is not valid JSON"; fails=$((fails+1)); fi
check gate-trips 3 "$BIN" "${ARGS[@]}" --fail-at 90
check gate-passes 0 "$BIN" "${ARGS[@]}" --quota 50000 --fail-at 90
check record-with-fixtures 2 "$BIN" "${ARGS[@]}" --record "$OUT/never.json"
check bad-month 2 "$BIN" "${ARGS[@]}" --month 2026-13
echo "e2e: $fails failure(s)"
[ "$fails" = 0 ]
