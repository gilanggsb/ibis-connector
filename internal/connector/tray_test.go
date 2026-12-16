package connector

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestTrayStatus(t *testing.T) {
	cases := []struct{ link, child, want string }{
		{"offline", "", TrayOffline},
		{"connecting", "", TrayOffline},
		{"offline", StatusChildExited, TrayOffline},
		{"connected", "", TrayConnected},
		{"connected", StatusChildExited, TrayNoIbis},
		{"connected", StatusStartFailed, TrayNoIbis},
	}
	for _, c := range cases {
		if got := trayStatus(c.link, c.child); got != c.want {
			t.Errorf("trayStatus(%q,%q) = %q, want %q", c.link, c.child, got, c.want)
		}
	}
}

func TestIconBytes(t *testing.T) {
	if len(iconBytes()) == 0 {
		t.Fatal("empty icon")
	}
}

func TestMiraSetupAndConfigRoundTrip(t *testing.T) {
	c := Config{RelayURL: "https://relay.example.com/", DeviceToken: "d"}
	if _, ok := c.MiraSetup(); ok {
		t.Fatal("no MIRA token must give no setup")
	}
	c.Apply(PairResult{Token: "dev", MiraToken: "mira", User: "ani", Device: "mac"})
	got, ok := c.MiraSetup()
	want := "Name: ibis_mac\nTransport: http\nURL: https://relay.example.com/mcp\nAuth token: mira\n"
	if !ok || got != want {
		t.Fatalf("setup = %q, %v", got, ok)
	}
	if strings.Contains(got, "dev") {
		t.Fatal("device token leaked")
	}
	c.Paused = true
	path := filepath.Join(t.TempDir(), "c.json")
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := LoadConfig(path)
	if err != nil || back != c {
		t.Fatalf("round trip: %+v %v", back, err)
	}
}
