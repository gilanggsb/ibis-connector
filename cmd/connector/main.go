// Command connector runs the laptop side of the MIRA <-> ibisOffice bridge.
//
// Usage:
//
//	connector --relay https://relay.example.com --pair 123456   pair once, save the token
//	connector --headless                                        run without a tray icon
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/local/mira-ibis-bridge/internal/connector"
)

func main() {
	cfgPath := flag.String("config", "", "config file path (default: user config dir)")
	pairCode := flag.String("pair", "", "6-digit pairing code from `relay pair`")
	relayURL := flag.String("relay", "", "Relay URL (saved to the config)")
	allowDir := flag.String("allow-dir", "", "folder ibisOffice may use (saved to the config)")
	ibisPath := flag.String("ibis", "", "path of the ibisOffice executable (saved to the config)")
	headless := flag.Bool("headless", false, "run without a tray icon")
	flag.Parse()

	path := *cfgPath
	if path == "" {
		p, err := connector.DefaultConfigPath()
		if err != nil {
			log.Fatal(err)
		}
		path = p
	}
	cfg, err := connector.LoadConfig(path)
	if err != nil {
		log.Fatalf("read config: %v", err)
	}
	if *relayURL != "" {
		cfg.RelayURL = *relayURL
	}
	if *allowDir != "" {
		cfg.AllowDir = *allowDir
	}
	if *ibisPath != "" {
		cfg.IbisPath = *ibisPath
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *pairCode != "" {
		if cfg.RelayURL == "" {
			log.Fatal("--relay is needed with --pair (or set relay_url in the config)")
		}
		tok, err := connector.Pair(ctx, cfg.RelayURL, *pairCode)
		if err != nil {
			log.Fatal(err)
		}
		cfg.DeviceToken = tok
		if err := cfg.Save(path); err != nil {
			log.Fatalf("save config: %v", err)
		}
		fmt.Println("Paired. Token saved to", path)
		if !*headless {
			return
		}
	} else if *relayURL != "" || *allowDir != "" || *ibisPath != "" {
		if err := cfg.Save(path); err != nil {
			log.Fatalf("save config: %v", err)
		}
	}

	if !*headless {
		fmt.Fprintln(os.Stderr, "The tray UI is not available yet. Use --headless to run the bridge.")
		os.Exit(2)
	}
	if cfg.RelayURL == "" || cfg.DeviceToken == "" {
		log.Fatal("not paired: run with --relay <url> --pair <code> first")
	}
	exe, err := connector.FindIbisOffice(cfg.IbisPath)
	if err != nil {
		log.Fatal(err)
	}
	args := connector.IbisArgs(cfg.AllowDir)
	child := &connector.Child{NewCmd: func() *exec.Cmd {
		cmd := exec.Command(exe, args...)
		cmd.Stderr = os.Stderr
		return cmd
	}}
	b, err := connector.NewBridge(cfg, child)
	if err != nil {
		log.Fatal(err)
	}
	if err := b.Run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}
