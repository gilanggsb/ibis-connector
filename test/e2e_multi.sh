#!/usr/bin/env bash
# Multi-device end-to-end test: one relay, two paired connectors (alice/laptop,
# bob/phone), each with its own fake MCP server that answers with its own name.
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
check() { if printf '%s' "$2" | grep -qF -- "$3"; then pass "$1"; else fail "$1 (wanted '$3', got: $2)"; fi; }
nocheck() { if printf '%s' "$2" | grep -qF -- "$3"; then fail "$1 (unexpected '$3' in: $2)"; else pass "$1"; fi; }
die() {
  echo "FAIL: $1"
  for f in relay connA connB; do [ -f "$TMP/$f.log" ] && sed "s/^/  $f: /" "$TMP/$f.log"; done
  exit 1
}

free_port() {
  local p i
  for i in $(seq 1 50); do
    p=$((20000 + RANDOM % 30000))
    if ! (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then echo "$p"; return; fi
  done
  return 1
}

cd "$ROOT" || exit 1
mkdir -p "$TMP/bin" "$TMP/allowA" "$TMP/allowB"
go build -o "$TMP/bin/relay" ./cmd/relay || die "build relay"
go build -o "$TMP/bin/connector" ./cmd/connector || die "build connector"
go build -o "$TMP/bin/fakemcp" ./test/fakemcp || die "build fakemcp"

PORT="$(free_port)" || die "no free port"
BASE="http://127.0.0.1:$PORT"
STORE="$TMP/tokens.json"

# No RELAY_AUTH_TOKEN: only per-device MIRA tokens work.
env -u RELAY_AUTH_TOKEN "$TMP/bin/relay" --listen "127.0.0.1:$PORT" --store "$STORE" >"$TMP/relay.log" 2>&1 &
PIDS+=($!)
for i in $(seq 1 50); do
  curl -s -o /dev/null "$BASE/mcp" && break
  sleep 0.1
done

# setup <tag> <user> <device> <fake-name>: pair and print nothing; sets config.
pair() {
  local tag="$1" user="$2" device="$3" out code
  out="$("$TMP/bin/relay" pair --store "$STORE" --user "$user" --device "$device")" || die "relay pair $user/$device"
  code="$(printf '%s' "$out" | grep -oE '[0-9]{6}' | head -1)"
  [ -n "$code" ] || die "no pairing code in: $out"
  "$TMP/bin/connector" --config "$TMP/$tag.json" --relay "$BASE" --ibis "$TMP/bin/fakemcp" \
    --allow-dir "$TMP/allow$tag" --pair "$code" >"$TMP/pair$tag.log" 2>&1 || { cat "$TMP/pair$tag.log"; die "connector --pair $user"; }
}
pair A alice laptop
pair B bob phone
pass "two devices paired"

mira_token() { grep -o '"mira_token": *"[^"]*"' "$TMP/$1.json" | sed 's/.*: *"\(.*\)"/\1/'; }
TOK_A="$(mira_token A)"
TOK_B="$(mira_token B)"
[ -n "$TOK_A" ] && [ -n "$TOK_B" ] || die "MIRA token missing in connector config"
[ "$TOK_A" != "$TOK_B" ] || die "MIRA tokens are equal"
pass "distinct MIRA tokens saved"

FAKEMCP_NAME=fake-alice "$TMP/bin/connector" --config "$TMP/A.json" --headless >"$TMP/connA.log" 2>&1 &
PID_A=$!
PIDS+=($PID_A)
FAKEMCP_NAME=fake-bob "$TMP/bin/connector" --config "$TMP/B.json" --headless >"$TMP/connB.log" 2>&1 &
PIDS+=($!)

# mcp <token> <body> [session-id] -> sets STATUS, BODY, HDRS
mcp() {
  local args=(-s -m 20 -D "$TMP/h" -o "$TMP/b" -w '%{http_code}' -X POST "$BASE/mcp"
    -H "Authorization: Bearer $1" -H 'Content-Type: application/json'
    -H 'Accept: application/json, text/event-stream' -d "$2")
  [ -n "${3:-}" ] && args+=(-H "Mcp-Session-Id: $3")
  STATUS="$(curl "${args[@]}")"
  BODY="$(cat "$TMP/b")"
  HDRS="$(cat "$TMP/h")"
}
sid_of() { printf '%s' "$HDRS" | tr -d '\r' | grep -i '^mcp-session-id:' | head -1 | awk '{print $2}'; }

INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}'
CALL='{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"msg":"hi"}}}'

# init <token> -> waits until the connector is online; sets BODY/HDRS
init() {
  local i
  for i in $(seq 1 100); do
    mcp "$1" "$INIT"
    printf '%s' "$BODY" | grep -q '"serverInfo"' && return 0
    sleep 0.1
  done
  return 1
}

init "$TOK_A" || die "alice never came online"
check "A initialize identifies A" "$BODY" '"fake-alice"'
nocheck "A initialize is not B" "$BODY" 'fake-bob'
SID_A="$(sid_of)"
[ -n "$SID_A" ] && pass "A session id returned" || fail "A session id missing"

init "$TOK_B" || die "bob never came online"
check "B initialize identifies B" "$BODY" '"fake-bob"'
nocheck "B initialize is not A" "$BODY" 'fake-alice'
SID_B="$(sid_of)"
[ -n "$SID_B" ] && pass "B session id returned" || fail "B session id missing"

mcp "$TOK_A" "$CALL" "$SID_A"
check "A tools/call answered by A" "$BODY" 'echo from fake-alice'
nocheck "A tools/call not answered by B" "$BODY" 'fake-bob'
mcp "$TOK_B" "$CALL" "$SID_B"
check "B tools/call answered by B" "$BODY" 'echo from fake-bob'
nocheck "B tools/call not answered by A" "$BODY" 'fake-alice'

# Wrong token.
WS="$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/mcp" -H 'Authorization: Bearer wrong' -d "$INIT")"
check "wrong token -> 401" "$WS" 401

# B's token with A's session id.
mcp "$TOK_B" '{"jsonrpc":"2.0","id":5,"method":"tools/list"}' "$SID_A"
check "B token + A session -> 404" "$STATUS" 404
nocheck "cross-session did not reach A" "$BODY" 'fake-alice'

# relay users while both are online. Rows: user line, then "  device state ...".
users_match() { printf '%s\n' "$USERS" | tr -d '\r' | grep -Eq "$1"; }
USERS=""
for i in $(seq 1 50); do
  USERS="$("$TMP/bin/relay" users --store "$STORE")"
  users_match '^ +laptop +online' && users_match '^ +phone +online' && break
  sleep 0.1
done
if users_match '^alice$' && users_match '^ +laptop +online'; then pass "relay users: alice/laptop online"; else fail "relay users: alice/laptop online (got: $USERS)"; fi
if users_match '^bob$' && users_match '^ +phone +online'; then pass "relay users: bob/phone online"; else fail "relay users: bob/phone online (got: $USERS)"; fi
# Order: alice header directly before laptop row, bob header directly before phone row.
if printf '%s\n' "$USERS" | grep -A1 -x 'alice' | tail -1 | grep -Eq '^ +laptop '; then pass "laptop row follows alice"; else fail "laptop row follows alice (got: $USERS)"; fi
if printf '%s\n' "$USERS" | grep -A1 -x 'bob' | tail -1 | grep -Eq '^ +phone '; then pass "phone row follows bob"; else fail "phone row follows bob (got: $USERS)"; fi

# Stop A: A offline, B still works.
kill "$PID_A" 2>/dev/null; wait "$PID_A" 2>/dev/null
for i in $(seq 1 50); do
  mcp "$TOK_A" '{"jsonrpc":"2.0","id":6,"method":"tools/list"}' "$SID_A"
  printf '%s' "$BODY" | grep -q '"error"' && break
  sleep 0.1
done
check "A offline -> JSON-RPC error" "$BODY" 'ibisOffice connector not connected'
mcp "$TOK_B" "$CALL" "$SID_B"
check "B still works after A stopped" "$BODY" 'echo from fake-bob'

for i in $(seq 1 50); do
  USERS="$("$TMP/bin/relay" users --store "$STORE")"
  users_match '^ +laptop +offline' && break
  sleep 0.1
done
if users_match '^ +laptop +offline'; then pass "relay users: laptop offline"; else fail "relay users: laptop offline (got: $USERS)"; fi
if users_match '^ +phone +online'; then pass "relay users: phone still online"; else fail "relay users: phone still online (got: $USERS)"; fi

echo
if [ "$FAILS" -eq 0 ]; then echo "E2E MULTI PASS"; exit 0; else echo "E2E MULTI FAIL ($FAILS failed)"; exit 1; fi
