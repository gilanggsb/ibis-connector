# Plan: call logs in relay admin (admin-only), remove connector log viewer

Status: APPROVED 2026-12-17
Branch (after approval): continue on feat/connector-ping-logs (not merged yet)

## Goal
Only the admin sees what MIRA called. The relay records every MIRA call per user and device.
The admin web gets a user page: click a user -> devices + call log table.
The connector keeps Ping and connector.log, but loses Show logs, the webview window and calls.jsonl.

## Decisions
- Record at the relay, in the MCP forward path (server.go handleMCP / forwardCall, hub.go Call).
  The relay knows user + device from the MIRA token, so no connector change is needed for recording.
- Record fields: time, user, device, id, method, tool (params.name for tools/call),
  args summary, status ok | error | timeout, error message, duration ms, result size bytes.
- Status: JSON-RPC `error` -> error; `result.isError == true` -> error, message = first text item in
  `result.content`; no reply / hub timeout -> timeout; relay-side failure (device offline) -> error.
- Sanitizer (same rules as connector T1: secret keys, Bearer, JWT, long random strings -> "***",
  cut 200 chars) moves to a shared package `internal/calllog` used by relay. Error text masked too.
  Full results are never stored.
- Storage: `relay-calls.jsonl` next to the store (Docker: /data), mode 0600, rotate at 20 MB,
  keep 3 old files. In memory: last 1000 entries per user; on start, load the tail of the
  current file. Lost entries after rotation are fine.
- Admin API: `GET /admin/api/calls?user=&device=&status=&q=&limit=` (default 200, max 1000),
  newest first. Same session + must_change gate as other admin APIs. Unknown user -> empty list.
- Admin UI: Users list (from devices data). Click a user -> user page (`#/user/<name>`):
  header with back link, devices of that user (revoke stays here), call log table with
  filters (device, status, text), auto refresh 5 s (toggle), click a row -> detail panel
  (args summary, full masked error, ids, duration). Table: fixed columns
  (time, device, tool/method, status badge, duration), long text truncated with ellipsis,
  no horizontal overflow at 1280 px; stacked rows under 640 px. textContent only.
- Connector cleanup: remove Show logs + Open log folder menu items, logview subcommand,
  logview.go, logwindow_*.go, activate_darwin.go, logweb/, calllog.go recorder and calls.jsonl
  writing, webview deps (go mod tidy), NSAllowsLocalNetworking from Info.plist.
  Keep Ping (tray dialog) and connector.log (std log, rotating). The ping id filter stays.

**Security:** logs only behind admin login; sanitizer before storing; file 0600; no full results.

## Tasks

### [x] T1. Shared sanitizer package
- CODER: native
- Files: internal/calllog/{mask.go,mask_test.go} (new; moved from internal/connector/calllog.go),
  internal/calllog/entry.go (Entry type, Summarize(params), ParseReply(payload) -> status, msg, size
  incl. isError), tests
- Accept: existing sanitizer tests pass in new package; isError table test
  (isError true with text, isError true no content, normal result, JSON-RPC error).

### [x] T2. Relay recorder + admin API
- Waits on: T1
- CODER: native
- Files: internal/relay/calls.go (new: ring per user, JSONL + rotation, tail load),
  internal/relay/server.go (hook in forward path), internal/relay/admin.go (route),
  cmd/relay/cli.go (path flag `--calls`, default relay-calls.jsonl), internal/relay/calls_test.go,
  internal/relay/admin_test.go
- Accept: call through relay with fakemcp is recorded with user/device/tool/status/duration;
  isError reply -> error; device offline -> error; API filters work; API needs session (401)
  and is blocked while must_change (403); planted secret never in file or API output;
  restart loads tail.

### [x] T3. Admin UI user page + call table
- Waits on: T2
- CODER: native
- Files: internal/relay/web/index.html, app.js, style.css, internal/relay/admin_test.go only if
  the static checks need it
- Accept: users list -> user page with devices + calls; filters, auto refresh toggle,
  row detail panel; tidy at 1280 px and 375 px; no inline style / external URL; textContent only.

### [x] T4. Connector cleanup
- Waits on: T1
- CODER: native
- Files: internal/connector/{tray.go,bridge.go,logview.go,logview_test.go,logwindow_*.go,
  activate_darwin.go,logweb/,calllog.go,calllog_test.go}, cmd/connector/main.go,
  packaging/macos/Info.plist, go.mod, go.sum
- Accept: no webview import; `go mod tidy` drops webview deps; Ping still works (tests);
  connector.log still written; `make mac-app` and Windows cgo-free build pass.

### [x] T5. Docs
- Waits on: T2-T4
- CODER: native
- Files: docs/admin.md, docs/user.md
- Accept: admin doc: where call logs are (admin UI user page, relay-calls.jsonl in /data),
  what is and is not stored, rotation; user doc: remove Show logs, keep Ping + connector.log.

## Checks
- Logs not reachable without admin session: T2
- No secrets stored: T1, T2
- Full `make test`, `make mac-app`, Windows build after T5
