# Admin guide: VPS setup

This guide is for the person who runs the Relay on the VPS next to MIRA.

## How it fits together

```
MIRA --HTTP POST /mcp--> Relay (127.0.0.1:8787) <--WebSocket /connect-- Connector (user laptop) --stdio--> ibisOffice
```

- MIRA talks to the Relay on the same VPS, in plain HTTP on `127.0.0.1`.
- The Connector on the laptop opens an outgoing WebSocket to the Relay. The user opens no port.
- Caddy (or nginx) gives the Relay a public `https://` / `wss://` address for the Connector.

## 1. Build

On any machine with Go 1.23+:

```
make all
```

Outputs go to `dist/`:

- `dist/relay-linux-amd64` : the Relay (run on the VPS)
- `dist/connector-windows-amd64.exe` : the Connector for Windows
- `dist/connector-darwin-arm64` : the Connector for Apple Silicon Macs. It is built only on a Mac, because the tray library needs cgo.

`make test` runs `go vet` and the tests.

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

## 3. Caddy (TLS)

The Connector needs `wss://`. Caddy gets the certificate by itself. Point a DNS record (for example `relay.example.com`) to the VPS, then use this `Caddyfile`:

```
relay.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

Reload: `systemctl reload caddy`. Caddy proxies WebSocket upgrades with no extra setting.

With nginx, add the WebSocket headers for `/connect`:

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
| `--config` | Config file path. Default: `ibis-connector/config.json` in the user config folder. |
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
