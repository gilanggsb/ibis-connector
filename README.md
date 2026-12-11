# MIRA - ibisOffice bridge

MIRA on a VPS controls the ibisOffice window open on a user's laptop. The user sees edits live and opens no port.

- **Relay** (`cmd/relay`, VPS): serves MCP over Streamable HTTP at `/mcp` and forwards JSON-RPC over a WebSocket to the Connector.
- **Connector** (`cmd/connector`, laptop): a tray app. It runs `ibisOffice --mcp --running-app --allow-dir <folder>` and bridges it to the Relay over an outgoing WebSocket.
- **Pairing:** `relay pair` prints a 6-digit code (valid 10 minutes). The user enters it once in the Connector.

## Build

```
make all     # outputs in dist/
make test    # go vet + go test
```

`make all` builds the Relay for linux/amd64, the Connector for windows/amd64, and (on a Mac only) the Connector for darwin/arm64.

## Docs

- [docs/admin.md](docs/admin.md): VPS setup, Cloudflare Tunnel (or Caddy/nginx), MIRA `mcp.servers` config, pairing.
- [docs/user.md](docs/user.md): 3 steps for users (in Indonesian).
- [test/CHECKLIST.md](test/CHECKLIST.md): manual end-to-end checklist. `test/e2e.sh` runs the automated test.
