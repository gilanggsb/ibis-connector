// Command relay runs the VPS side of the MIRA <-> ibisOffice bridge.
//
// Usage:
//
//	relay [flags]          run the server
//	relay pair --user <u> --device <d>   print a 6-digit pairing code (valid 10 minutes)
//	relay users                          list users, devices, online state
//	relay revoke --user <u> [--device <d>]  remove one device or all devices of a user
//	relay admin-reset-password           print a new one-time admin UI password
//	relay healthcheck [--listen addr]    exit 0 if the server answers on addr (for Docker)
//
// Both `pair` and `revoke` need --user. Names match ^[a-z0-9][a-z0-9_-]{0,31}$.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/local/mira-ibis-bridge/internal/relay"
)

func main() {
	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "pair" || args[0] == "revoke" || args[0] == "users" || args[0] == "admin-reset-password" || args[0] == "healthcheck") {
		cmd, args = args[0], args[1:]
	}

	fs := flag.NewFlagSet("relay", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8787", "listen address (put Caddy or nginx in front for TLS)")
	storePath := fs.String("store", "relay-tokens.json", "path of the hashed device token store")
	user := fs.String("user", "", "user name (pair, revoke)")
	device := fs.String("device", "", "device name (pair, revoke)")
	auditPath := fs.String("audit", "relay-audit.jsonl", "path of the admin audit log (JSONL, append-only)")
	callsPath := fs.String("calls", "relay-calls.jsonl", "path of the MIRA call log (JSONL, shown only in the admin UI)")
	_ = fs.Parse(args)

	if cmd == "healthcheck" {
		if err := healthcheck(*listen); err != nil {
			fmt.Fprintln(os.Stderr, "unhealthy:", err)
			os.Exit(1)
		}
		return
	}

	store := relay.NewPairStore(*storePath)

	switch cmd {
	case "pair":
		runPair(store, *user, *device)
	case "users":
		runUsers(store)
	case "revoke":
		runRevoke(store, *user, *device)
	case "admin-reset-password":
		runAdminReset(store)
	default:
		runServe(store, *listen, *auditPath, *callsPath)
	}
}
