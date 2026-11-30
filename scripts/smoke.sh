#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "==> [1/5] Go tests (-race)"
go test -race -p 2 ./...

echo "==> [2/5] Frontend TypeScript & Vitest"
(cd web && npx tsc --noEmit && npm test -- --run)

echo "==> [3/5] Production build (web/dist)"
(cd web && npm run build)

echo "==> [4/5] Ephemeral loopback server smoke check"
TMP_DIR="$(mktemp -d)"
SERVER_PID=""
cleanup() {
  if [[ -n "$SERVER_PID" ]]; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT INT TERM

go build -o "${TMP_DIR}/appkitchen-server" ./cmd/server
PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
"${TMP_DIR}/appkitchen-server" -addr "127.0.0.1:${PORT}" -data "${TMP_DIR}/smoke.db" -web-dir ./web/dist >"${TMP_DIR}/server.log" 2>&1 &
SERVER_PID="$!"

READY=0
for _ in $(seq 1 40); do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "Server exited prematurely:" >&2
    cat "${TMP_DIR}/server.log" >&2 || true
    exit 1
  fi
  if curl -fsS --max-time 2 "http://127.0.0.1:${PORT}/api/health" >/dev/null 2>&1; then
    READY=1
    break
  fi
  sleep 0.25
done
if [[ "$READY" != "1" ]]; then
  echo "Server failed to become healthy within 10s" >&2
  cat "${TMP_DIR}/server.log" >&2 || true
  exit 1
fi

echo "==> [5/5] Verify HTTP endpoints"
HEALTH="$(curl -fsS --max-time 5 "http://127.0.0.1:${PORT}/api/health")"
echo "  /api/health: ${HEALTH}"
grep -q '"ok":true' <<<"$HEALTH"

ME="$(curl -fsS --max-time 5 "http://127.0.0.1:${PORT}/api/auth/me")"
echo "  /api/auth/me: ${ME}"
grep -q '"user":null' <<<"$ME"

INDEX_STATUS="$(curl -sS --max-time 5 -o /dev/null -w '%{http_code}' "http://127.0.0.1:${PORT}/")"
echo "  GET /: HTTP ${INDEX_STATUS}"
[[ "$INDEX_STATUS" == "200" ]]

echo "==> Smoke check PASSED"
