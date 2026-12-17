package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/local/mira-ibis-bridge/internal/relay"
)

// runPair prints a pairing code for one device of a user.
func runPair(store *relay.PairStore, user, device string) {
	if user == "" || device == "" {
		log.Fatal("pair needs both --user and --device")
	}
	code, err := store.NewCodeFor(user, device)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Pairing code: %s (valid for %s, single use)\n", code, relay.CodeTTL)
}

// runUsers lists users, their devices and online state.
func runUsers(store *relay.PairStore) {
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
}

// runRevoke removes one device of a user, or all devices when device is empty.
func runRevoke(store *relay.PairStore, user, device string) {
	if user == "" {
		log.Fatal("revoke needs --user (and optionally --device)")
	}
	n, err := store.RevokeDevices(user, device)
	if err != nil {
		log.Fatal(err)
	}
	if n == 0 {
		log.Fatalf("no matching device for user %q", user)
	}
	fmt.Printf("Revoked %d device(s).\n", n)
}

// runAdminReset prints a new one-time admin password and forces a change at login.
func runAdminReset(store *relay.PairStore) {
	pw, err := store.ResetAdminPassword()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("New one-time admin password (user %q): %s\nIt must be changed at the first login.\n", relay.AdminUser, pw)
}

// runServe runs the relay server until it fails.
func runServe(store *relay.PairStore, listen, auditPath string) {
	if os.Getenv("RELAY_AUTH_TOKEN") != "" {
		log.Print("RELAY_AUTH_TOKEN is ignored: the single-token mode was removed, only per-device tokens work")
	}
	if err := store.ResetPresence(); err != nil {
		log.Printf("reset presence: %v", err)
	}
	if pw, created, err := store.EnsureAdmin(); err != nil {
		log.Fatalf("admin credential: %v", err)
	} else if created {
		log.Printf("ADMIN FIRST LOGIN: user %q, one-time password %s (shown only once, must be changed at first login)", relay.AdminUser, pw)
	}

	// The admin UI is off unless Cloudflare Access is configured.
	var admin *relay.Admin
	team, aud := os.Getenv("RELAY_ACCESS_TEAM_DOMAIN"), os.Getenv("RELAY_ACCESS_AUD")
	if team != "" && aud != "" {
		admin = relay.NewAdmin(store, relay.NewAccessVerifier(team, aud),
			strings.Split(os.Getenv("RELAY_ADMIN_EMAILS"), ","), auditPath)
		log.Printf("admin UI on at /admin/ (Access team %s)", team)
	} else {
		log.Print("admin UI off: set RELAY_ACCESS_TEAM_DOMAIN and RELAY_ACCESS_AUD to enable it")
	}

	cfg := relay.Config{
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
		Addr:              listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("relay listening on %s", listen)
	log.Fatal(hs.ListenAndServe())
}
