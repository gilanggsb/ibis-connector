// Command relay runs the VPS side of the MIRA <-> ibisOffice bridge.
//
// Usage:
//
//	relay [flags]          run the server
//	relay pair --user <u> --device <d>   print a 6-digit pairing code (valid 10 minutes)
//	relay users                          list users, devices, online state
//	relay revoke --user <u> [--device <d>]  remove one device or all devices of a user
//	relay healthcheck [--listen addr]    exit 0 if the server answers on addr (for Docker)
//
// Without --user, `pair` makes a legacy single-token code and `revoke` removes
// the legacy device tokens. Names match ^[a-z0-9][a-z0-9_-]{0,31}$.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/local/mira-ibis-bridge/internal/relay"
)

func main() {
	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "pair" || args[0] == "revoke" || args[0] == "users" || args[0] == "healthcheck") {
		cmd, args = args[0], args[1:]
	}

	fs := flag.NewFlagSet("relay", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8787", "listen address (put Caddy or nginx in front for TLS)")
	storePath := fs.String("store", "relay-tokens.json", "path of the hashed device token store")
	user := fs.String("user", "", "user name (pair, revoke)")
	device := fs.String("device", "", "device name (pair, revoke)")
	auditPath := fs.String("audit", "relay-audit.jsonl", "path of the admin audit log (JSONL, append-only)")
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
		if (*user == "") != (*device == "") {
			log.Fatal("pair needs both --user and --device (or neither for a legacy code)")
		}
		var code string
		var err error
		if *user == "" {
			code, err = store.NewCode()
		} else {
			code, err = store.NewCodeFor(*user, *device)
		}
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Pairing code: %s (valid for %s, single use)\n", code, relay.CodeTTL)
		return
	case "users":
		devs, err := store.Devices()
		if err != nil {
			log.Fatal(err)
		}
		if len(devs) == 0 {
			fmt.Println("No devices paired.")
		}
		last := ""
		for _, d := range devs {
			if d.User != last {
				fmt.Println(d.User)
				last = d.User
			}
			state := "offline"
			if d.Online {
				state = "online"
			}
			seen := "never"
			if !d.LastSeen.IsZero() {
				seen = d.LastSeen.Local().Format("2006-01-02 15:04:05")
			}
			fmt.Printf("  %-32s %-8s last seen: %s\n", d.Device, state, seen)
		}
		return
	case "revoke":
		if *user == "" {
			if *device != "" {
				log.Fatal("--device needs --user")
			}
			if err := store.Revoke(); err != nil {
				log.Fatal(err)
			}
			fmt.Println("Legacy device tokens revoked. Use --user <u> [--device <d>] for per-device tokens.")
			return
		}
		n, err := store.RevokeDevices(*user, *device)
		if err != nil {
			log.Fatal(err)
		}
		if n == 0 {
			log.Fatalf("no matching device for user %q", *user)
		}
		fmt.Printf("Revoked %d device(s).\n", n)
		return
	}

	authToken := os.Getenv("RELAY_AUTH_TOKEN") // MIRA `auth_token`
	if err := checkAuthToken(authToken); err != nil {
		log.Fatal(err)
	}
	if authToken == "" {
		log.Print("RELAY_AUTH_TOKEN is not set: legacy single-token mode is off, only per-device tokens work")
	}
	if err := store.ResetPresence(); err != nil {
		log.Printf("reset presence: %v", err)
	}

	// The admin UI is off unless Cloudflare Access is configured.
	var admin *relay.Admin
	team, aud := os.Getenv("RELAY_ACCESS_TEAM_DOMAIN"), os.Getenv("RELAY_ACCESS_AUD")
	if team != "" && aud != "" {
		admin = relay.NewAdmin(store, relay.NewAccessVerifier(team, aud),
			strings.Split(os.Getenv("RELAY_ADMIN_EMAILS"), ","), *auditPath)
		log.Printf("admin UI on at /admin/ (Access team %s)", team)
	} else {
		log.Print("admin UI off: set RELAY_ACCESS_TEAM_DOMAIN and RELAY_ACCESS_AUD to enable it")
	}

	cfg := relay.Config{
		AuthToken:    authToken,
		DeviceAuth:   store.Verify,
		DeviceLookup: store.LookupDeviceToken,
		MiraLookup:   store.LookupMiraToken,
		KnownDevices: store.KnownDevices,
		OnPresence: func(key string, online bool) {
			if err := store.SetPresence(key, online); err != nil {
				log.Printf("presence %s: %v", key, err)
			}
		},
		PairHandler: store.PairHandler(),
	}
	if admin != nil {
		cfg.Admin = admin
	}
	srv := relay.NewServer(cfg)
	store.OnPaired = srv.DisconnectDevice // re-pairing drops the old Connector at once
	if admin != nil {
		admin.Online, admin.Disconnect = srv.DeviceOnline, srv.DisconnectDevice
	}
	go func() {
		// A short interval makes `relay revoke` (a separate process) take effect fast.
		for range time.Tick(time.Second) {
			srv.Sweep()
		}
	}()
	hs := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("relay listening on %s", *listen)
	log.Fatal(hs.ListenAndServe())
}
