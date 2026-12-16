<!-- plan
status: in-progress
phase: 1 of 1
-->
# Plan: Slim refactor relay + connector

_Run or resume: read `references/plan-execute.md`._

**Goal:** Cut bulk (~5.3k lines Go) so the code is easier to read and maintain; only behavior change is removing legacy single-token mode.
**Branch:** refactor/slim-relay-connector (from feat/mira-ibis-bridge)
**Commits:** one per task on this branch (`T<n>: <summary>`), no push
**CODER:** native (all tasks; agy denied go test in headless mode)
**Approach:** Option 3 - safe cleanup + drop legacy + split big files. Rejected: cleanup only (keeps dead legacy paths user won't use after redeploy).
**Assumptions:** Audit list in `.agent/mcps-refactor-scan-explore.md`; exported dead code (Hub.Status, PairStore.Redeem, config Pair) has no users outside repo; keep `if admin != nil` typed-nil guard in cmd/relay/main.go; JSON-RPC codes + 16 MB limit move to internal/proto.
**Out of scope:** New features, Admin UI JS/CSS, Docker/Makefile behavior, protocol changes.
**Security:** Legacy removal must not open unauthenticated /mcp: T1 test that missing/legacy bearer -> 401. Pairing rate limit kept after extraction: T2 test. Session ownership check kept: existing TestSessionNotUsableByOtherDevice.
**Created:** 2026-12-16 16:00 (WIB)
**Updated:** 2026-12-16 16:00 (WIB)

## Tasks

### [x] T1. Remove legacy single-token mode
- Waits on: none
- Files: internal/relay/{pairing.go,server.go,pairing_test.go,server_test.go}, cmd/relay/{main.go,healthcheck.go}, internal/connector/{config.go,tray.go}, test/e2e.sh (delete; e2e_multi.sh covers it), Makefile/README/docs mentions
- Interface: no `RELAY_AUTH_TOKEN`, no `Verify/Tokens` legacy, `pair`/`revoke` require `--user`; connector requires device pairing
- Test: TestMCPRejectsUnknownBearer: any non-device token -> 401; CLI `revoke` without --user -> error exit
- Edge cases: old store file with legacy entries: loads, legacy entries ignored (log once)
- Verify: `go test -race ./... && test/e2e_multi.sh` -> PASS

### [x] T2. Relay dedupe
- Waits on: T1
- Files: internal/relay/{ratelimit.go (new),pairing.go,admin.go,server.go,hub.go}, internal/proto/envelope.go
- Interface: `type window` sliding limiter used by RedeemPair and admin; `purgeSessions(pred)` shared by DisconnectDevice/Sweep; `proto.RPCError(id, code, msg)` + `proto.MaxMessage`; delete Hub.Status + status field, PairStore.Redeem, unused proto.TypeError (relay log branch too); move long MIRA comment from server.go to internal/relay/doc.go
- Test: TestWindowAllowsThenBlocks; existing pairing rate-limit + revoke tests unchanged
- Edge cases: window boundary exactly at limit: blocked
- Verify: `go test -race ./internal/... ` -> ok

### [x] T3. Split long functions and files (relay)
- Waits on: T2
- Files: cmd/relay/{main.go,cli.go (new)}, internal/relay/{audit.go (new),admin.go,server.go,pairing.go,access_test.go (new),admin_test.go}
- Interface: main dispatches to `runServe/runPair/runUsers/runRevoke`; RedeemPair, handlePost each ≤ 40 lines via helpers
- Test: existing suites pass unchanged
- Edge cases: none: pure move
- Verify: `go vet ./... && go test -race ./...` -> ok

### [x] T4. Connector cleanup
- Waits on: T2
- Files: internal/connector/{tray.go,icon.go (new),bridge.go,config.go}, cmd/connector/main.go
- Interface: `func (t *tray) update(fn func(*Config)) ` wraps lock-save-log-restart; onReady menu loop extracted; bridge uses proto.RPCError/MaxMessage; drop unused `detail` param, config.Pair
- Test: tray_test + connector_test pass
- Edge cases: save error: logged, bridge not restarted (same as now)
- Verify: `go test -race ./internal/connector/... && make all mac-app` -> build-ok

### [ ] T5. Test helper consolidation
- Waits on: T3, T4
- Files: internal/relay/helpers_test.go (new), server_test.go, admin_test.go, pairing_test.go, connector_test.go, test/lib.sh (new), test/e2e_multi.sh
- Interface: one `newTestRelay(t, opts)` + one `dialConnector`; remove no-op waitFor; shared shell helpers; connector_test fakeMCP replaced by building/using test/fakemcp (one fake MCP)
- Test: same test count passes (`go test -v | grep -c '^--- PASS'` unchanged vs before)
- Verify: `go test -race -count=1 ./... && test/e2e_multi.sh` -> PASS

## Review focus
- Legacy removal leaves no auth bypass: T1
- Rate limit / revoke semantics unchanged after extraction: T2
- Line count drop: `wc -l` total before vs after reported at end
