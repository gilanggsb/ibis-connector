// Command connector runs the laptop side of the MIRA <-> ibisOffice bridge.
//
// Usage:
//
//	connector --relay https://relay.example.com --pair 123456   pair once, save the token
//	connector                                                   run with a tray icon (default)
//	connector --headless                                        run without a tray icon
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/local/mira-ibis-bridge/internal/connector"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "logview" {
		fs := flag.NewFlagSet("logview", flag.ExitOnError)
		u := fs.String("url", "", "viewer URL")
		_ = fs.Parse(os.Args[2:])
		if *u == "" {
			log.Fatal("--url is required")
		}
		connector.RunLogWindow(*u)
		return
	}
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

	if dir, err := connector.LogDir(); err != nil {
		log.Printf("log folder: %v", err)
	} else if _, closeLogs, err := connector.SetupLogging(dir); err != nil {
		log.Printf("log files: %v", err)
	} else {
		defer closeLogs()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *pairCode != "" {
		if cfg.RelayURL == "" {
			log.Fatal("--relay is needed with --pair (or set relay_url in the config)")
		}
		res, err := connector.PairFull(ctx, cfg.RelayURL, *pairCode)
		if err != nil {
			log.Fatal(err)
		}
		cfg.Apply(res)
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
		connector.RunTray(ctx, path, cfg)
		return
	}
	if cfg.RelayURL == "" || cfg.DeviceToken == "" {
		log.Fatal("not paired: run with --relay <url> --pair <code> first")
	}
	b, err := connector.BuildBridge(cfg)
	if err != nil {
		log.Fatal(err)
	}
	if err := b.Run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}
