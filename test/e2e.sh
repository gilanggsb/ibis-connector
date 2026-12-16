#!/usr/bin/env bash
# End-to-end test: relay + connector + fake MCP server + curl acting as MIRA.
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)"
PIDS=()
FAILS=0

cleanup() {
  for p in "${PIDS[@]:-}"; do
    [ -n "$p" ] && kill "$p" 2>/dev/null && wait "$p" 2>/dev/null
  done
  rm -rf "$TMP"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

fail() { echo "FAIL: $1"; FAILS=$((FAILS+1)); }
pass() { echo "PASS: $1"; }
# check <name> <haystack> <needle>
check() { if printf '%s' "$2" | grep -qF -- "$3"; then pass "$1"; else fail "$1 (wanted '$3', got: $2)"; fi; }
die() { echo "FAIL: $1"; [ -f "$TMP/relay.log" ] && sed 's/^/  relay: /' "$TMP/relay.log"; [ -f "$TMP/conn.log" ] && sed 's/^/  conn: /' "$TMP/conn.log"; exit 1; }

free_port() {
  local p i
  for i in $(seq 1 50); do
    p=$((20000 + RANDOM % 30000))
    if ! (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then echo "$p"; return; fi
  done
  return 1
}

cd "$ROOT" || exit 1
mkdir -p "$TMP/bin" "$TMP/allow"
go build -o "$TMP/bin/relay" ./cmd/relay || die "build relay"
go build -o "$TMP/bin/connector" ./cmd/connector || die "build connector"
go build -o "$TMP/bin/fakemcp" ./test/fakemcp || die "build fakemcp"

PORT="$(free_port)" || die "no free port"
BASE="http://127.0.0.1:$PORT"
TOKEN="mira-test-token-$(openssl rand -hex 16)"
STORE="$TMP/tokens.json"
CFG="$TMP/connector.json"

RELAY_AUTH_TOKEN="$TOKEN" "$TMP/bin/relay" --listen "127.0.0.1:$PORT" --store "$STORE" >"$TMP/relay.log" 2>&1 &
PIDS+=($!)
for i in $(seq 1 50); do
  curl -s -o /dev/null "$BASE/mcp" && break
  sleep 0.1
done

CODE_OUT="$("$TMP/bin/relay" pair --store "$STORE")" || die "relay pair"
CODE="$(printf '%s' "$CODE_OUT" | grep -oE '[0-9]{6}' | head -1)"
[ -n "$CODE" ] || die "no pairing code in: $CODE_OUT"
pass "pairing code generated"

"$TMP/bin/connector" --config "$CFG" --relay "$BASE" --ibis "$TMP/bin/fakemcp" \
  --allow-dir "$TMP/allow" --pair "$CODE" >"$TMP/pair.log" 2>&1 || { cat "$TMP/pair.log"; die "connector --pair"; }
pass "connector paired"

"$TMP/bin/connector" --config "$CFG" --headless >"$TMP/conn.log" 2>&1 &
CONN_PID=$!
PIDS+=($CONN_PID)

# mcp <body> [session-id] -> sets HDRS, BODY, STATUS
mcp() {
  local args=(-s -m 20 -D "$TMP/h" -o "$TMP/b" -w '%{http_code}' -X POST "$BASE/mcp"
    -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json'
    -H 'Accept: application/json, text/event-stream' -d "$1")
  [ -n "${2:-}" ] && args+=(-H "Mcp-Session-Id: $2")
  STATUS="$(curl "${args[@]}")"
  BODY="$(cat "$TMP/b")"
  HDRS="$(cat "$TMP/h")"
}

INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}'

# Wait for the connector to attach (initialize works only when online).
for i in $(seq 1 100); do
  mcp "$INIT"
  printf '%s' "$BODY" | grep -q '"serverInfo"' && break
  sleep 0.1
done
check "initialize result from fake server" "$BODY" '"fakemcp"'
SID="$(printf '%s' "$HDRS" | tr -d '\r' | grep -i '^mcp-session-id:' | head -1 | awk '{print $2}')"
if [ -n "$SID" ]; then pass "Mcp-Session-Id returned"; else fail "Mcp-Session-Id missing"; fi

mcp '{"jsonrpc":"2.0","method":"notifications/initialized"}' "$SID"
check "notifications/initialized -> 202" "$STATUS" 202

mcp '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' "$SID"
check "tools/list returns echo tool" "$BODY" '"name":"echo"'

mcp '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"msg":"hello-e2e"}}}' "$SID"
check "tools/call echoes arguments" "$BODY" 'hello-e2e'
check "tools/call keeps request id" "$BODY" '"id":3'

mcp '{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}' "$SID"
check "notification -> 202" "$STATUS" 202

# Wrong bearer token must be rejected.
WS="$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/mcp" -H 'Authorization: Bearer wrong' -d "$INIT")"
check "wrong token -> 401" "$WS" 401

# Offline behavior.
kill "$CONN_PID" 2>/dev/null; wait "$CONN_PID" 2>/dev/null
for i in $(seq 1 50); do
  mcp '{"jsonrpc":"2.0","id":4,"method":"tools/list"}' "$SID"
  printf '%s' "$BODY" | grep -q '"error"' && break
  sleep 0.1
done
check "offline -> JSON-RPC error" "$BODY" '"error"'
check "offline message" "$BODY" 'ibisOffice connector not connected'
sleep 0.5
if pgrep -f "$TMP/bin/fakemcp" >/dev/null; then fail "fakemcp child left running after connector stop"; else pass "no leftover fakemcp child"; fi

echo
if [ "$FAILS" -eq 0 ]; then echo "E2E PASS"; exit 0; else echo "E2E FAIL ($FAILS failed)"; exit 1; fi
