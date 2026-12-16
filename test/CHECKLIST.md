# Manual checklist: real ibisOffice and MIRA

Run once before release. Not automated.

1. Relay on the VPS: `relay`, behind Caddy/nginx with TLS.
2. Laptop: install the connector and start it (tray icon appears).
3. On the VPS run `relay pair --user <u> --device <d>`. Type the 6-digit code in the connector dialog.
   - [ ] Tray shows "Connected" or "ibisOffice not open".
4. In the tray, choose **Copy MIRA setup** and paste the fields in MIRA, MCP Servers.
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

## Multi-device (two users or two devices)

Run after the single-device list above. Automated part: `bash test/e2e_multi.sh`.

1. On the VPS: `relay pair --user alice --device laptop`, then `relay pair --user bob --device phone`.
2. On each machine, pair the connector with its own code. Each connector saves its own MIRA token.
   - [ ] Tray menu "Copy MIRA setup" gives a different token on each machine.
3. In MIRA, add two MCP servers (for example `ibis_laptop` and `ibis_phone`), each with its own URL and token.
   - [ ] Each MIRA server reaches only its own machine (check the document or folder it sees).
4. Use the token of one device with a wrong token or an old session.
   - [ ] A wrong token gives 401.
5. Run `relay users`.
   - [ ] Both users and devices are listed, with the right online/offline state.
6. Quit the connector on one machine.
   - [ ] That MIRA server gets "ibisOffice connector not connected". The other still works.
7. Run `relay revoke --user bob --device phone`.
   - [ ] Bob's phone can no longer connect. Alice's laptop still works.
