// Command relay runs the VPS side of the MIRA <-> ibisOffice bridge.
//
// Usage:
//
//	relay [flags]          run the server
//	relay pair [flags]     print a 6-digit pairing code (valid 10 minutes)
//	relay revoke [flags]   remove all device tokens
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/local/mira-ibis-bridge/internal/relay"
)

func main() {
	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "pair" || args[0] == "revoke") {
		cmd, args = args[0], args[1:]
	}

	fs := flag.NewFlagSet("relay", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8787", "listen address (put Caddy or nginx in front for TLS)")
	storePath := fs.String("store", "relay-tokens.json", "path of the hashed device token store")
	_ = fs.Parse(args)

	store := relay.NewPairStore(*storePath)

	switch cmd {
	case "pair":
		code, err := store.NewCode()
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Pairing code: %s (valid for %s, single use)\n", code, relay.CodeTTL)
		return
	case "revoke":
		if err := store.Revoke(); err != nil {
			log.Fatal(err)
		}
		fmt.Println("All device tokens revoked.")
		return
	}

	authToken := os.Getenv("RELAY_AUTH_TOKEN") // MIRA `auth_token`
	if authToken == "" {
		log.Fatal("RELAY_AUTH_TOKEN is required")
	}

	srv := relay.NewServer(relay.Config{
		AuthToken:   authToken,
		DeviceAuth:  store.Verify,
		PairHandler: store.PairHandler(),
	})
	hs := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("relay listening on %s", *listen)
	log.Fatal(hs.ListenAndServe())
}
