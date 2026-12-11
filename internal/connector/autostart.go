package connector

import "os"

// Autostart manages the "start at login" entry of the Connector.
type Autostart struct {
	exec []string
}

// NewAutostart builds an entry that runs this executable at login.
// cfgPath is passed as --config when it is not the default path.
func NewAutostart(cfgPath string) (*Autostart, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exec := []string{exe}
	if def, err := DefaultConfigPath(); err != nil || def != cfgPath {
		exec = append(exec, "--config", cfgPath)
	}
	return &Autostart{exec: exec}, nil
}

// Enabled tells if the login entry exists.
func (a *Autostart) Enabled() bool { return autostartEnabled(a.exec) }

// Set turns the login entry on or off.
func (a *Autostart) Set(on bool) error { return autostartSet(a.exec, on) }
