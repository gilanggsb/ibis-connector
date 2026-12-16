#!/usr/bin/env bash
# Shared helpers for the test/*.sh scripts. Source it after setting TMP.
# Counts failures in FAILS (set FAILS=0 first).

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
