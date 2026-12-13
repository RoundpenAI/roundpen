#!/usr/bin/env bash
# Live end-to-end coding-agent smoke test against a running roundpend.
# Usage:
#   BASE=http://127.0.0.1:9527 API_KEY=... ./scripts/e2e-coding-agent.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

if [[ -f .env ]]; then
  set -a
  # shellcheck disable=SC1091
  source .env
  set +a
fi

addr="${ROUNDPEN_HTTP_ADDR:-:9527}"
BASE="${BASE:-http://127.0.0.1:${ROUNDPEN_PORT:-${addr##*:}}}"
API_KEY="${API_KEY:-${ROUNDPEN_API_KEY:-}}"
if [[ -z "$API_KEY" ]]; then
  echo "error: set API_KEY or ROUNDPEN_API_KEY" >&2
  exit 1
fi
AUTH=(-H "X-API-Key: $API_KEY")

json_field() {
  if command -v jq >/dev/null; then
    jq -er ".$1"
  else
    python3 -c 'import sys,json; print(json.load(sys.stdin)[sys.argv[1]])' "$1"
  fi
}

echo "==> E2E coding agent @ $BASE"

echo "-- health"
curl -sf "$BASE/health" >/dev/null

echo "-- create sandbox"
CREATE=$(curl -sf "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d '{"templateID":"code-agent","timeout":600,"envVars":{"AGENT":"live-e2e"}}' \
  "$BASE/v1/sandboxes")
SID=$(echo "$CREATE" | json_field sandboxID)
test -n "$SID"
trap 'curl -sf "${AUTH[@]}" -X DELETE "$BASE/v1/sandboxes/$SID" -o /dev/null || true' EXIT
echo "    sandboxID=$SID"

echo "-- connect"
curl -sf "${AUTH[@]}" -H 'Content-Type: application/json' -d '{}' \
  -X POST "$BASE/v1/sandboxes/$SID/connect" >/dev/null

echo "-- exec"
EXEC=$(curl -sf "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d '{"command":["/bin/sh","-c","echo hello-live > note.txt && cat note.txt"],"timeout":30}' \
  "$BASE/v1/sandboxes/$SID/exec")
echo "$EXEC" | json_field stdout | grep -q hello-live

echo "-- write file"
curl -sf "${AUTH[@]}" -X POST --data-binary 'live readme' \
  "$BASE/v1/sandboxes/$SID/files?path=README.md" >/dev/null

echo "-- list files"
LIST=$(curl -sf "${AUTH[@]}" "$BASE/v1/sandboxes/$SID/files?path=.")
echo "$LIST" | grep -q note.txt
echo "$LIST" | grep -q README.md

echo "-- stat"
curl -sf "${AUTH[@]}" "$BASE/v1/sandboxes/$SID/files/stat?path=note.txt" >/dev/null

echo "-- refreshes"
curl -sf "${AUTH[@]}" -X POST "$BASE/v1/sandboxes/$SID/refreshes" -o /dev/null -w '%{http_code}' | grep -q 204

echo "-- stop + exec blocked"
curl -sf "${AUTH[@]}" -X POST "$BASE/v1/sandboxes/$SID/stop" -o /dev/null
CODE=$(curl -s "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d '{"command":["true"]}' -X POST "$BASE/v1/sandboxes/$SID/exec" -o /dev/null -w '%{http_code}')
test "$CODE" = "409"

echo "-- connect resume"
CODE=$(curl -s "${AUTH[@]}" -H 'Content-Type: application/json' -d '{}' \
  -X POST "$BASE/v1/sandboxes/$SID/connect" -o /dev/null -w '%{http_code}')
test "$CODE" = "201"

echo "-- delete"
curl -sf "${AUTH[@]}" -X DELETE "$BASE/v1/sandboxes/$SID" -o /dev/null -w '%{http_code}' | grep -q 204
trap - EXIT

echo "==> E2E PASS"
