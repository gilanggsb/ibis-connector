# Admin guide: VPS setup

This guide is for the person who runs the Relay on the VPS next to MIRA.

## How it fits together

```
MIRA --HTTP POST /mcp--> Relay (127.0.0.1:8787) <--WebSocket /connect-- Connector (user laptop) --stdio--> ibisOffice
```

- MIRA talks to the Relay on the same VPS, in plain HTTP on `127.0.0.1`.
- The Connector on the laptop opens an outgoing WebSocket to the Relay. The user opens no port.
- Cloudflare Tunnel (or Caddy, or nginx) gives the Relay a public `https://` / `wss://` address for the Connector.

## 1. Build

On any machine with Go 1.23+:

```
make all
```

Outputs go to `dist/`:

- `dist/relay-linux-amd64` : the Relay (run on the VPS)
- `dist/connector-windows-amd64.exe` : the Connector for Windows
- `dist/connector-darwin-arm64` : the Connector for Apple Silicon Macs. It is built only on a Mac, because the tray library needs cgo. For Mac users, prefer `make mac-app` (below).

`make test` runs `go vet` and the tests.

### macOS app (universal)

On a Mac with Xcode command line tools, run:

```
make mac-app
```

It builds the Connector for arm64 and amd64 (cgo), joins them with `lipo` into one universal binary, and makes:

- `dist/ibis-connector.app` : a menu-bar app (`LSUIElement=true`, no Dock icon). Bundle id `local.mira-ibis-bridge.connector`. The `Info.plist` is `packaging/macos/Info.plist`.
- `dist/ibis-connector-mac.zip` : the app zipped with `ditto`. Give this file to Mac users.

Check it: `lipo -archs dist/ibis-connector.app/Contents/MacOS/ibis-connector` prints `x86_64 arm64`.

By default the app is ad-hoc signed (`codesign -s -`). It is not notarized, so macOS Gatekeeper warns on first open (see `docs/user.md` for the user steps). Optional variables for a real Developer ID:

| Variable | Meaning |
|----------|---------|
| `SIGN_ID` | Signing identity, for example `"Developer ID Application: Name (TEAMID)"`. Default `-` (ad-hoc). |
| `NOTARY_PROFILE` | Name of a `xcrun notarytool store-credentials` profile. Used only with `SIGN_ID`. The zip is then notarized and stapled. |

Example: `make mac-app SIGN_ID="Developer ID Application: Name (TEAMID)" NOTARY_PROFILE=ibis-notary`

Notes for the .app on macOS:

- A GUI app gets a minimal `PATH`, so the Connector does not rely on it for ibisOffice. It checks `/Applications/ibisOffice.app/Contents/MacOS/ibisOffice` and `~/Applications/ibisOffice.app/Contents/MacOS/ibisOffice`. If ibisOffice is somewhere else, set `ibis_path` in the config (or run the binary once with `--ibis <path>`).
- The config file is `~/Library/Application Support/ibis-connector/config.json`. It is the same for the .app and for the plain binary.
- To run a setup command from a terminal, call the binary inside the app: `dist/ibis-connector.app/Contents/MacOS/ibis-connector --relay https://relay.example.com --pair 123456`.

## 2. Install the Relay

Copy the binary to the VPS:

```
scp dist/relay-linux-amd64 vps:/usr/local/bin/relay
```

Relay flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `--listen` | `127.0.0.1:8787` | Listen address. Keep it on `127.0.0.1`. |
| `--store` | `relay-tokens.json` | File with the hashed device tokens. |

Environment variable:

| Variable | Meaning |
|----------|---------|
| `RELAY_AUTH_TOKEN` | Required. The bearer token MIRA sends. It must equal `auth_token` in the MIRA config. |

Make a long random token:

```
openssl rand -hex 32
```

### systemd unit

Create `/etc/systemd/system/ibis-relay.service`:

```
[Unit]
Description=MIRA ibisOffice Relay
After=network.target

[Service]
Environment=RELAY_AUTH_TOKEN=PUT_THE_RANDOM_TOKEN_HERE
ExecStart=/usr/local/bin/relay --listen 127.0.0.1:8787 --store /var/lib/ibis-relay/relay-tokens.json
Restart=always
User=ibisrelay
StateDirectory=ibis-relay

[Install]
WantedBy=multi-user.target
```

Create the user and start it:

```
useradd --system --no-create-home ibisrelay
systemctl daemon-reload
systemctl enable --now ibis-relay
```

Keep the unit file readable only by root (`chmod 600`), because it holds the token.

## 3. TLS (public address)

The Connector needs `wss://`. The Relay itself speaks plain HTTP on `127.0.0.1`. Put one of these in front of it. Cloudflare Tunnel is the main option: the VPS opens no inbound port at all.

### Option A: Cloudflare Tunnel (recommended)

You need a domain on Cloudflare and `cloudflared` on the VPS. Run these on the VPS:

```
cloudflared tunnel login
cloudflared tunnel create ibis-relay
cloudflared tunnel route dns ibis-relay relay.example.com
```

`tunnel create` prints a tunnel ID and writes a credentials file `<TUNNEL_ID>.json` (usually in `~/.cloudflared/`). Create `/etc/cloudflared/config.yml`:

```
tunnel: ibis-relay
credentials-file: /etc/cloudflared/<TUNNEL_ID>.json

ingress:
  - hostname: relay.example.com
    service: http://127.0.0.1:8787
  - service: http_status:404
```

Copy the credentials file to `/etc/cloudflared/`, then install and start the service:

```
cloudflared service install
systemctl enable --now cloudflared
```

Check: `curl -i https://relay.example.com/mcp` should return `401` (no token) from the Relay. Cloudflare proxies WebSocket upgrades with no extra setting.

Keepalive: Cloudflare closes a WebSocket that is idle for about 100 seconds. The Connector sends a WebSocket ping every 30 seconds (10 second timeout), so the link stays open. If a ping fails, the Connector closes the socket and reconnects by itself. The Relay answers pings on its own. You do not set anything.

### Option B: Caddy

Caddy gets the certificate by itself. Point a DNS record (for example `relay.example.com`) to the VPS, open ports 80 and 443, then use this `Caddyfile`:

```
relay.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

Reload: `systemctl reload caddy`. Caddy proxies WebSocket upgrades with no extra setting.

### Option C: nginx

Get a certificate (for example with certbot) and add the WebSocket headers:

```
location / {
    proxy_pass http://127.0.0.1:8787;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_read_timeout 3600s;
}
```

Endpoints of the Relay:

| Path | Who uses it | Auth |
|------|-------------|------|
| `POST /mcp` | MIRA | `Authorization: Bearer <RELAY_AUTH_TOKEN>` |
| `GET /mcp` | MIRA | Returns 405 on purpose (no standalone SSE stream). |
| `DELETE /mcp` | MIRA | Ends a session, returns 204. |
| `GET /connect` (WebSocket) | Connector | `Authorization: Bearer <device token>` |
| `POST /pair` | Connector, once | The 6-digit code in the body. |

MIRA does not need to use the public address. It can call `http://127.0.0.1:8787/mcp` directly on the VPS.

## 4. MIRA config

Add the Relay to `mcp.servers` in the MIRA config:

```json
{
  "mcp": {
    "servers": [
      {
        "name": "ibisoffice",
        "transport": "http",
        "url": "http://127.0.0.1:8787/mcp",
        "auth_token": "PUT_THE_RANDOM_TOKEN_HERE",
        "enabled": true
      }
    ]
  }
}
```

`auth_token` must be the same value as `RELAY_AUTH_TOKEN`. Restart MIRA after the change.

Behavior to know:

- The Relay answers each request with one JSON body. It assigns `Mcp-Session-Id` on `initialize`.
- Timeout is 120 seconds per request.
- If the laptop is off or the Connector is not running, MIRA gets a JSON-RPC error: "Laptop is offline / ibisOffice connector not connected".
- The MVP supports one Connector. A new Connector replaces the old one.

## 5. Pair a user

Run on the VPS (use the same `--store` as the service):

```
relay pair --store /var/lib/ibis-relay/relay-tokens.json
```

It prints `Pairing code: 123456 (valid for 10m0s, single use)`. Send the code and the Relay address (for example `https://relay.example.com`) to the user. The user enters it once in the Connector (see `docs/user.md`). More than 5 wrong tries in a minute are blocked.

The Connector must know the Relay address. If `relay_url` is not in the config, the tray's "Pair with code..." dialog first asks the user to type the Relay URL, so give the user the address. To skip that prompt, set it once before the user starts the tray (this saves `relay_url` in the config), or put `relay_url` in the config file yourself:

```
connector --relay https://relay.example.com
```

Pairing from a terminal also works:

```
connector --relay https://relay.example.com --pair 123456
```

### Revoke access

```
relay revoke --store /var/lib/ibis-relay/relay-tokens.json
```

This removes all device tokens. The user must pair again.

## 6. What the Connector does on the laptop

The Connector starts ibisOffice as a child process:

```
ibisOffice --mcp --running-app --allow-dir <folder>
```

`<folder>` is the folder the user chose. ibisOffice can use only that folder. The user must keep ibisOffice open. If it is closed, the `--running-app` mode returns `no_running_app`, and the tray shows it.

Connector flags:

| Flag | Meaning |
|------|---------|
| `--config` | Config file path. Default: `ibis-connector/config.json` in the user config folder (on macOS: `~/Library/Application Support`). |
| `--relay` | Relay URL (saved to the config). |
| `--pair` | 6-digit pairing code. |
| `--allow-dir` | Folder for ibisOffice (saved to the config). |
| `--ibis` | Path of the ibisOffice program (saved to the config). |
| `--headless` | Run with no tray icon. |

Config file (mode 0600):

```json
{
  "relay_url": "https://relay.example.com",
  "device_token": "...",
  "allow_dir": "C:\\Users\\me\\Documents\\ibis",
  "ibis_path": ""
}
```

If `ibis_path` is empty, the Connector looks in `PATH` and in the usual install folders.

## Troubleshooting

- MIRA gets 401: `auth_token` differs from `RELAY_AUTH_TOKEN`.
- MIRA says "Laptop is offline": the Connector is not running or not paired. Check the tray.
- `Pairing failed`: the code expired (10 minutes), was used already, or was wrong. Run `relay pair` again.
- Relay logs: `journalctl -u ibis-relay -f`. You see `connector attached` and `connector detached`.
- Run `test/e2e.sh` for a local test with a fake MCP server. `test/CHECKLIST.md` is the manual test with real MIRA and ibisOffice.
