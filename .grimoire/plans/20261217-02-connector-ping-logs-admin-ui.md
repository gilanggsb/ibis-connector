# Plan: connector ping + call logs, admin UI layout

Status: APPROVED 2026-12-17
Branch (after approval): feat/connector-ping-logs
Code map: .agent/connector-ping-logs-map.md

## Goal
1. Connector (Mac .app / Windows .exe): trace what MIRA calls (method, tool, short args, result status, duration)
   and a Ping to check relay + local ibisOffice.
2. Relay admin web UI: cleaner, responsive layout.

## Decisions (defaults — change at approval)
- Call record per request: time, id, method, tool (params.name for tools/call), args summary
  (JSON, cut at 200 chars), status ok/error, error message (cut at 200), duration ms.
  Never record tokens, auth headers, or full results. Result: size in bytes only.
- Sanitizer runs before anything is stored (ring, file, viewer): JSON keys matching
  token|password|passwd|secret|authorization|api[_-]?key|cookie|session (case-insensitive,
  nested) -> "***"; string values that look like secrets (Bearer ..., JWT a.b.c,
  high-entropy run >= 24 chars of [A-Za-z0-9_-]) -> "***"; then cut to 200 chars.
  Error messages go through the same string masking.
- Correlate request/response by JSON-RPC id in bridge.toChild / fromChild (bridge.go:179, :215).
  Entries with no reply after 5 min are marked timeout.
- Storage: in-memory ring of last 500 + JSONL file `<UserConfigDir>/ibis-connector/logs/calls.jsonl`,
  rotate at 5 MB, keep 2 old files. App log (std log) also goes to `logs/connector.log` (same rotation).
- Log viewer = native app window (webview), not the browser. Tray "Show logs" starts a
  separate process `connector logview --url <loopback url>` (avoids main-thread clash with
  systray). Mac: github.com/webview/webview_go (cgo, WKWebView). Windows:
  github.com/jchv/go-webview2 (no cgo, WebView2 runtime; if missing, fall back to opening
  the browser). Linux: browser fallback. Only one viewer window at a time.
  The window loads a loopback HTTP server in the main connector: 127.0.0.1, random port,
  started on first open; URL has a random 32-byte token; requests without it get 404.
  Page = static HTML/JS/CSS embedded, CSP 'self', polls `/api/calls` every 2 s,
  filter by text/status, ping button + result at top. Tray also has "Open log folder".
- Ping (tray "Ping" + button in viewer): (a) relay round trip via WS ping/pong with 5 s timeout,
  (b) ibisOffice: MCP `ping` request to the child with 5 s timeout (falls back to "process alive"
  if the child answers method-not-found). Result shown in native dialog (dialog.go) and in viewer.
- Admin UI: no framework, no external assets (CSP + admin_test.go:557). Header bar with user +
  logout, centered card for login/change-password, main page as cards (Pair, Devices, Audit),
  responsive tables (stack on narrow screens), empty states, inline status messages,
  light/dark via prefers-color-scheme, CSS variables at top of style.css.

**Security:** viewer binds 127.0.0.1 only + secret token in URL; args cut to 200 chars;
no tokens in logs; log files mode 0600.

## Tasks

### [x] T1. Call recorder (connector)
- CODER: native
- Files: internal/connector/calllog.go (new), internal/connector/bridge.go,
  internal/connector/calllog_test.go, cmd/connector/main.go (log file setup)
- Accept: request/response pairs recorded with fields above; error replies and timeouts
  recorded; ring keeps 500; file rotates at 5 MB; sanitizer table test (keys, nested,
  Bearer, JWT, long random string, normal text kept); planted token never in ring/file;
  connector.log written.

### [x] T2. Ping
- Waits on: T1
- CODER: native
- Files: internal/connector/bridge.go, internal/connector/ping.go (new), internal/connector/tray.go,
  internal/connector/ping_test.go
- Accept: Ping returns relay RTT and ibisOffice status, each with timeout; tray item shows result
  dialog; works when relay down (shows error, no hang). Test with fakemcp.

### [x] T3. Log viewer window
- Waits on: T1, T2
- CODER: opencode
- Files: internal/connector/logview.go (new, server), internal/connector/logwindow_darwin.go,
  logwindow_windows.go, logwindow_other.go (new, build tags), internal/connector/logweb/{index.html,app.js,style.css}
  (new, embed), internal/connector/tray.go, cmd/connector/main.go (logview subcommand),
  go.mod/go.sum, internal/connector/logview_test.go
- Accept: server on 127.0.0.1 only; wrong/missing token -> 404; /api/calls returns JSON;
  "Show logs" opens a native window (Mac, Windows) with live list, filter, ping button;
  second click focuses/reuses, not a second window; `make all` still cross-builds the
  Windows exe from Mac without cgo; `make mac-app` builds; "Open log folder" works.

### [x] T4. Admin UI layout
- CODER: native
- Files: internal/relay/web/index.html, app.js (markup hooks only), style.css
- Accept: layout as in Decisions; admin_test.go passes (no inline style, no external URLs);
  readable at 375 px and 1280 px; light and dark.

### [x] T5. Docs
- Waits on: T1-T4
- CODER: native
- Files: docs/user.md, docs/admin.md
- Accept: user doc explains Ping, Show logs, log folder path per OS, what is and is not logged.

## Checks
- Viewer not reachable from network, token required: T3
- No secrets in call logs: T1
- Full `make test` after T5; manual check of .app on Mac
