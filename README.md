# MIRA - ibisOffice bridge

MIRA on a VPS controls the ibisOffice window open on a user's laptop. The user sees edits live and opens no port.

- **Relay** (`cmd/relay`, VPS): serves MCP over Streamable HTTP at `/mcp` and forwards JSON-RPC over a WebSocket to the Connector.
- **Connector** (`cmd/connector`, laptop): a tray app. It runs `ibisOffice --mcp --running-app --allow-dir <folder>` and bridges it to the Relay over an outgoing WebSocket.
- **Multi-device:** each device has its own MIRA token. Each MIRA user adds one server (`ibis_<device>`) in their own MIRA account. The Connector tray has **Copy MIRA setup** for the fields.
- **Pairing:** `relay pair --user <u> --device <d>` prints a 6-digit code (valid 10 minutes). The user enters it once in the Connector. `relay users` lists devices, `relay revoke --user <u> [--device <d>]` removes them.
- **Admin UI:** `/admin` on the Relay (pair, list, revoke, audit log). It is off unless Cloudflare Access is set (`RELAY_ACCESS_TEAM_DOMAIN`, `RELAY_ACCESS_AUD`, `RELAY_ADMIN_EMAILS`).
- **Docker:** `docker compose up -d --build` runs the Relay as non-root, with data in a volume. systemd also works.

## Build

```
make all     # outputs in dist/
make test    # go vet + go test
```

`make all` builds the Relay for linux/amd64, the Connector for windows/amd64, and (on a Mac only) the Connector for darwin/arm64.

## Docs

- [docs/admin.md](docs/admin.md): VPS setup (Docker or systemd), Cloudflare Tunnel (or Caddy/nginx), users and devices, admin UI, troubleshooting.
- [docs/user.md](docs/user.md): 4 steps for users (in Indonesian).
- [test/CHECKLIST.md](test/CHECKLIST.md): manual end-to-end checklist. `test/e2e_multi.sh` runs the automated test.
