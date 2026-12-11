// Command relay runs the VPS side of the MIRA <-> ibisOffice bridge.
package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/local/mira-ibis-bridge/internal/relay"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8787", "listen address (put Caddy or nginx in front for TLS)")
	flag.Parse()

	authToken := os.Getenv("RELAY_AUTH_TOKEN")     // MIRA `auth_token`
	deviceToken := os.Getenv("RELAY_DEVICE_TOKEN") // temporary until the pairing store (T3)
	if authToken == "" {
		log.Fatal("RELAY_AUTH_TOKEN is required")
	}

	srv := relay.NewServer(relay.Config{
		AuthToken: authToken,
		DeviceAuth: func(t string) bool {
			return deviceToken != "" && t == deviceToken
		},
	})
	hs := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("relay listening on %s", *listen)
	log.Fatal(hs.ListenAndServe())
}
