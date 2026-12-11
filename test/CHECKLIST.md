# Manual checklist: real ibisOffice and MIRA

Run once before release. Not automated.

1. Relay on the VPS: `RELAY_AUTH_TOKEN=<secret> relay`, behind Caddy/nginx with TLS.
2. MIRA config: MCP server URL `https://<relay>/mcp`, `auth_token` = the secret.
3. Laptop: install the connector and start it (tray icon appears).
4. On the VPS run `relay pair`. Type the 6-digit code in the connector dialog.
   - [ ] Tray shows "Connected" or "ibisOffice not open".
5. Choose the allowed folder in the tray menu.
6. Open ibisOffice.
   - [ ] Tray status becomes "Connected".
7. In MIRA, call an ibisOffice tool (for example list or read a document).
   - [ ] MIRA gets a normal result.
8. In MIRA, ask for an edit.
   - [ ] The edit shows live in the ibisOffice window.
9. Close ibisOffice, then call a tool from MIRA.
   - [ ] MIRA gets a clear error (`no_running_app`), tray shows "ibisOffice not open".
10. Quit the connector, then call a tool from MIRA.
   - [ ] MIRA gets "Laptop is offline / ibisOffice connector not connected".
11. Start the connector again.
   - [ ] It reconnects by itself, MIRA works again.
12. Run `relay revoke`.
   - [ ] The connector can no longer connect until it is paired again.
