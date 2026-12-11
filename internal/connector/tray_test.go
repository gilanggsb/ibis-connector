package connector

import "testing"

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
