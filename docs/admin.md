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
| `--store` | `relay-tokens.json` | File with the hashed device and MIRA tokens. |
| `--audit` | `relay-audit.jsonl` | Admin UI audit log (JSONL, append-only). |

Subcommands: `relay pair`, `relay users`, `relay revoke`, `relay admin-reset-password`, `relay healthcheck` (see section 5). Pass the same `--store` to them as to the service.

Environment variables:

The admin UI needs no env vars (section 6).

The old single-token mode (`RELAY_AUTH_TOKEN`) was removed. The Relay ignores that variable and logs a warning. Only per-device MIRA tokens work.

### systemd unit

Create `/etc/systemd/system/ibis-relay.service`:

```
[Unit]
Description=MIRA ibisOffice Relay
After=network.target

[Service]
ExecStart=/usr/local/bin/relay --listen 127.0.0.1:8787 --store /var/lib/ibis-relay/relay-tokens.json --audit /var/lib/ibis-relay/relay-audit.jsonl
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

Keep the unit file readable only by root (`chmod 600`), as a good habit.

### Docker (alternative to systemd)

Use this on a VPS that has Docker and the Compose plugin. It replaces the binary copy and the unit file above.

```
cp deploy/relay.env.example deploy/relay.env   # edit it (see below)
docker compose up -d --build
docker compose exec relay /relay pair --user alice --device laptop
docker compose exec relay /relay users
docker compose exec relay /relay revoke --user alice --device laptop
```

In `deploy/relay.env` set:

- Nothing is needed for the admin UI. It has its own login (section 6). Read the first password with `docker compose logs relay | grep -i password`.

Facts about the container:

- The image is a multi-stage build on distroless static. It runs as non-root (`65532`).
- The token store (`relay-tokens.json`) and audit log (`relay-audit.jsonl`) live in the `relay-data` volume, mounted at `/data`. Back up this volume.
- The healthcheck runs `/relay healthcheck --listen 127.0.0.1:8787`. It exits 0 when the server answers. Check it with `docker compose ps`.
- Compose publishes the port as `127.0.0.1:8787:8787` only. Put a tunnel or TLS proxy (section 3) in front.
- Never commit `deploy/relay.env`. It is in `.gitignore`. Keep it only on the VPS.
- Update: `git pull && docker compose up -d --build`. The volume keeps your data.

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

If the hostname already has a stale CNAME (for example from an old tunnel), `route dns` fails. Replace it with:

```
cloudflared tunnel route dns --overwrite-dns ibis-relay relay.example.com
```

Check: `curl -i https://relay.example.com/mcp` should return `401` (no token) from the Relay. Cloudflare proxies WebSocket upgrades with no extra setting.

**Existing dashboard-managed tunnel.** If you already run a tunnel that you manage in the Cloudflare dashboard (Zero Trust → Networks → Tunnels), do not create a new one. Add a route to it:

1. Open the tunnel, then **Published application routes** (older name: Public Hostname) → **Add**.
2. Hostname: `relay.example.com`. Service type `HTTP`, URL `localhost:8787` (that is `http://localhost:8787`). The connector must run on the same host as the Relay. With Docker on the same host this still works, because the port is published on `127.0.0.1`.
3. Save. Cloudflare creates the DNS record. If it says a record already exists, delete the old record in DNS, or use the `--overwrite-dns` command above.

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
| `POST /mcp` | MIRA | `Authorization: Bearer <MIRA token of one device>` |
| `GET /mcp` | MIRA | Returns 405 on purpose (no standalone SSE stream). |
| `DELETE /mcp` | MIRA | Ends a session, returns 204. |
| `GET /connect` (WebSocket) | Connector | `Authorization: Bearer <device token>` |
| `POST /pair` | Connector, once | The 6-digit code in the body. |
| `/admin/` | Admin browser | Admin login and session cookie (section 6). |

MIRA does not need to use the public address. It can call `http://127.0.0.1:8787/mcp` directly on the VPS.

## 4. How MIRA connects (one token per device)

Each paired device gets its own **MIRA token**. The Relay uses the token to find the device, so one Relay serves many users and many laptops.

- A user can have several devices (for example `laptop` and `office`). Each device has its own token.
- Each MIRA user adds the server in **their own MIRA account**. MIRA keeps MCP server rows per user, so one user never sees another user's row.
- Suggested server name: `ibis_<device>` (for example `ibis_laptop`).
- The user gets the exact fields from the Connector tray: **Copy MIRA setup** (see `docs/user.md`). You do not send the token by hand.

The fields look like this:

```
Name: ibis_laptop
Transport: http
URL: https://relay.example.com/mcp
Auth token: <MIRA token>
```

If MIRA runs on the same VPS, the user can use `http://127.0.0.1:8787/mcp` as the URL instead. The token stays the same.

Behavior to know:

- The Relay answers each request with one JSON body. It assigns `Mcp-Session-Id` on `initialize`.
- Timeout is 120 seconds per request.
- If that device's laptop is off or its Connector is not running, MIRA gets a JSON-RPC error: "Laptop is offline / ibisOffice connector not connected".
- One Connector per device. A new Connector for the same device (after re-pairing) replaces the old one at once.

## 5. Manage users and devices (CLI)

Names (user and device) must match `^[a-z0-9][a-z0-9_-]{0,31}$`. Run these on the VPS, with the same `--store` as the service (in Docker, use `docker compose exec relay /relay ...` and no `--store`).

**Add a user / device and pair:**

```
relay pair --user alice --device laptop --store /var/lib/ibis-relay/relay-tokens.json
```

It prints `Pairing code: 123456 (valid for 10m0s, single use)`. A user is created by their first `pair`. Both `--user` and `--device` are required. For a second device of the same user, run `pair` again with another `--device`. Send the code and the Relay address (for example `https://relay.example.com`) to the user. The user enters it once in the Connector (see `docs/user.md`). More than 5 wrong tries in a minute are blocked. Pairing the same user and device again replaces the old device token and MIRA token, and disconnects the old Connector at once.

**List:**

```
relay users --store /var/lib/ibis-relay/relay-tokens.json
```

It shows each user with their devices, `online` or `offline`, and the last seen time.

**Revoke:**

```
relay revoke --user alice --device laptop --store /var/lib/ibis-relay/relay-tokens.json   # one device
relay revoke --user alice --store /var/lib/ibis-relay/relay-tokens.json                   # all devices of alice
```

A revoke from the CLI takes effect within about 1 second: the Relay checks the store every second and drops the Connector and the MIRA token. The user must pair again.

`relay revoke` needs `--user`. Without it the command exits with an error.

### Old single-token setups

The single shared token (`RELAY_AUTH_TOKEN`) was removed. After an upgrade, old tokens and codes in the store file are ignored (the Relay logs this once) and the next write drops them. To move over:

1. For each person and device, run `relay pair --user <u> --device <d>` and have them pair again and paste **Copy MIRA setup** into MIRA.
2. Remove `RELAY_AUTH_TOKEN` from `relay.env` or the unit file.
3. Remove the old `ibisoffice` row from MIRA.

### Connector pairing

The Connector must know the Relay address. If `relay_url` is not in the config, the tray's "Pair with code..." dialog first asks the user to type the Relay URL, so give the user the address. To skip that prompt, set it once before the user starts the tray (this saves `relay_url` in the config), or put `relay_url` in the config file yourself:

```
connector --relay https://relay.example.com
```

Pairing from a terminal also works:

```
connector --relay https://relay.example.com --pair 123456
```

## 6. Admin UI (/admin)

The admin UI does the same jobs as the CLI in a browser: list users and devices (online, last seen), create a pairing code, revoke a device or user, and read the audit log. It has its own login (user `admin`). No env vars are needed.

First login:

1. On first start the Relay prints a one-time password in its log. Get it with `docker compose logs relay | grep -i password` (systemd: `journalctl -u ibis-relay | grep -i password`). It is shown only once.
2. Open `https://relay.example.com/admin/` and sign in as `admin` with that password.
3. The first login forces a password change. The new password must be at least 12 characters and must differ from the current one. Pick a strong one.

Recovery: if you lose the password, run `relay admin-reset-password` (Docker: `docker compose exec relay /relay admin-reset-password`). It prints a new one-time password. You must change it at the next login. Pass the same `--store` as the service.

Session and cookie:

- Cookie `relay_admin`: HttpOnly, Secure, SameSite=Strict, Path=/admin.
- The cookie is `Secure`, so the admin UI must be served over https (for example a Cloudflare Tunnel or a reverse proxy).
- Sessions are in memory. A Relay restart means you log in again.
- Idle timeout 2 hours. Absolute timeout 12 hours.

Lockout: 5 wrong tries per username in 15 minutes, then login is blocked for that window. The error text is the same for a wrong user and a wrong password.

Upgrade note: the admin UI used Cloudflare Access before. Now it uses its own login. Remove `RELAY_ACCESS_TEAM_DOMAIN`, `RELAY_ACCESS_AUD` and `RELAY_ADMIN_EMAILS` from your env (the Relay ignores them and logs a warning). Anyone with the password can log in, so set a strong password at the first login. You may keep Cloudflare Access (Zero Trust) in front of `/admin` as an extra layer, but the Relay no longer reads its JWT. Do not protect the whole hostname: MIRA and the Connector must reach `/mcp`, `/connect` and `/pair`.

Security notes:

- The admin password is stored only as an argon2id hash, in the token store.
- Changes (create code, revoke) are POST only. They need the header `X-Requested-With: ibis-admin` and an `Origin` equal to the Relay host (CSRF protection). The body is JSON with a size limit, and names are checked on the server.
- Strict CSP (`default-src 'self'` and more), `frame-ancestors 'none'`, `nosniff`, no referrer, and `no-store` on the API. The page uses no inline script and no third-party code.
- The API is rate limited (60 requests per minute per admin).
- Pairing codes are shown once, in the browser. Copy them then.
- Audit log: each pair and revoke is a JSON line with who (the admin username), what and when. Path: the `--audit` flag (default `relay-audit.jsonl` next to where the Relay runs; `/data/relay-audit.jsonl` in Docker). The file is append-only, mode 0600. The UI shows the latest 200 lines.
- Revoke from the UI also disconnects the Connector at once.

### Call logs

Call logs are for admins only. Users cannot see them. In the admin UI, click a user in the list. The user page shows the devices of that user and a table of the latest MIRA calls. You can filter the table, turn on auto refresh, and click a row to see its detail.

- Storage: the Relay appends each call to `relay-calls.jsonl`. Path: the `--calls` flag (default `relay-calls.jsonl` next to where the Relay runs; `/data/relay-calls.jsonl` in the Docker volume). The file is mode 0600.
- Stored: time, user, device, method, tool name, short arguments (masked, cut to 200 characters), status (`ok`, `error` or `timeout`), the masked error text, duration, and result size. A tool result with MCP `isError` counts as `error`.
- Never stored: tokens, secrets, and the full result. Text that looks like a token is replaced with `***`.
- Rotation: the file rotates at 20 MB and 3 old files are kept (`relay-calls.jsonl.1` and so on).

## 7. What the Connector does on the laptop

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
  "mira_token": "...",
  "user": "alice",
  "device": "laptop",
  "allow_dir": "C:\\Users\\me\\Documents\\ibis",
  "ibis_path": ""
}
```

`mira_token`, `user` and `device` are set by pairing (the tray's **Copy MIRA setup** reads them). The tray also has a **Connected** switch: it pauses the link (saved as `paused`). If `ibis_path` is empty, the Connector looks in `PATH` and in the usual install folders.

## Troubleshooting

- MIRA gets 401: the `Auth token` in MIRA is not the MIRA token of a paired device (or it was revoked). Have the user paste **Copy MIRA setup** again.
- MIRA says "Laptop is offline": that device's Connector is not running or not paired. Check `relay users` and the tray.
- `Pairing failed`: the code expired (10 minutes), was used already, or was wrong. Run `relay pair` again.
- Admin UI login does not work: use https (the cookie is `Secure`). Lost the password? Run `relay admin-reset-password` (section 6). Blocked after 5 wrong tries? Wait 15 minutes.
- Not sure where a call fails: open the user page in the admin UI (section 6, Call logs) to see the latest calls, their status and errors. Ask the user to use the tray item **Ping** (checks the Relay and ibisOffice, with round trip times). The Connector also writes `connector.log` in `<user config folder>/ibis-connector/logs` (Mac: `~/Library/Application Support/ibis-connector/logs`, Windows: `%AppData%\ibis-connector\logs`).
- Cloudflare error 1033: the DNS record points to a tunnel that has no running connector. Start `cloudflared` (or the tunnel's connector) on the VPS. If the CNAME points to an old tunnel, run `cloudflared tunnel route dns --overwrite-dns <tunnel> <hostname>`.
- Mac: the Connector's menu bar icon is not visible. On a MacBook with a notch, the menu bar can hide icons when it is full. Quit other menu bar apps, or open System Settings → Menu Bar and allow the app (also check "Allow in the Menu Bar" there). The icon text is `ibis`.
- Docker: `docker compose ps` should show `healthy`. If not, run `docker compose logs relay`.
- Relay logs: `journalctl -u ibis-relay -f` (Docker: `docker compose logs -f relay`). You see `connector attached` and `connector detached`.
- Run `test/e2e_multi.sh` for a local test with a fake MCP server. `test/CHECKLIST.md` is the manual test with real MIRA and ibisOffice.
