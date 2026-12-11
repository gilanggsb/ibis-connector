//go:build !windows

package connector

import autostart "github.com/emersion/go-autostart"

func autostartApp(exec []string) *autostart.App {
	return &autostart.App{
		Name:        "ibis-connector",
		DisplayName: "ibis Connector",
		Exec:        exec,
	}
}

func autostartEnabled(exec []string) bool { return autostartApp(exec).IsEnabled() }

func autostartSet(exec []string, on bool) error {
	if on {
		return autostartApp(exec).Enable()
	}
	return autostartApp(exec).Disable()
}
