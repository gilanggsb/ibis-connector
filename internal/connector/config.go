// Package connector implements the laptop side: it runs ibisOffice as a child
// process (MCP over stdio) and bridges it to the Relay over a WebSocket.
package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Config is the Connector settings file.
type Config struct {
	// RelayURL is the Relay base URL, for example "https://relay.example.com".
	// ws:// and wss:// are accepted too.
	RelayURL string `json:"relay_url"`
	// DeviceToken is the token received from /pair.
	DeviceToken string `json:"device_token"`
	// MiraToken is the bearer token for MIRA (per-device pairing only).
	MiraToken string `json:"mira_token,omitempty"`
	// User and Device are the names chosen by the admin at pairing.
	User   string `json:"user,omitempty"`
	Device string `json:"device,omitempty"`
	// AllowDir is passed to ibisOffice as --allow-dir.
	AllowDir string `json:"allow_dir"`
	// IbisPath overrides the ibisOffice executable search.
	IbisPath string `json:"ibis_path,omitempty"`
	// Paused means the user switched the bridge off in the tray.
	Paused bool `json:"paused,omitempty"`
}

// DefaultConfigPath returns the per-user config file path.
func DefaultConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ibis-connector", "config.json"), nil
}

// LoadConfig reads the config file. A missing file gives an empty Config.
func LoadConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return c, nil
	}
	err = json.Unmarshal(b, &c)
	return c, err
}

// Save writes the config file (mode 0600) and creates the folder if needed.
func (c Config) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ibisCandidates lists the usual install paths of ibisOffice for goos.
func ibisCandidates(goos string, env func(string) string) []string {
	switch goos {
	case "darwin":
		return []string{
			"/Applications/ibisOffice.app/Contents/MacOS/ibisOffice",
			filepath.Join(env("HOME"), "Applications/ibisOffice.app/Contents/MacOS/ibisOffice"),
		}
	case "windows":
		var out []string
		for _, v := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if base := env(v); base != "" {
				out = append(out, filepath.Join(base, "ibisOffice", "ibisOffice.exe"))
				out = append(out, filepath.Join(base, "Programs", "ibisOffice", "ibisOffice.exe"))
			}
		}
		return out
	default:
		return []string{"/opt/ibisOffice/ibisOffice", "/usr/local/bin/ibisOffice", "/usr/bin/ibisOffice"}
	}
}

// FindIbisOffice returns the ibisOffice executable. override wins if set.
// Otherwise it checks PATH and the usual install paths for this OS.
func FindIbisOffice(override string) (string, error) {
	return findIbis(override, runtime.GOOS, os.Getenv)
}

func findIbis(override, goos string, env func(string) string) (string, error) {
	if override != "" {
		if st, err := os.Stat(override); err != nil || st.IsDir() {
			return "", fmt.Errorf("ibisOffice not found at %q", override)
		}
		return override, nil
	}
	if p, err := exec.LookPath("ibisOffice"); err == nil {
		return p, nil
	}
	for _, p := range ibisCandidates(goos, env) {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("ibisOffice executable not found; set ibis_path in the config")
}

// IbisArgs returns the ibisOffice arguments for MCP mode.
func IbisArgs(allowDir string) []string {
	args := []string{"--mcp", "--running-app"}
	if allowDir != "" {
		args = append(args, "--allow-dir", allowDir)
	}
	return args
}

// endpoint builds a Relay URL for path. wantWS selects ws(s) or http(s).
func endpoint(relayURL, path string, wantWS bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(relayURL))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid relay URL %q", relayURL)
	}
	switch u.Scheme {
	case "http", "ws":
		u.Scheme = map[bool]string{true: "ws", false: "http"}[wantWS]
	case "https", "wss":
		u.Scheme = map[bool]string{true: "wss", false: "https"}[wantWS]
	default:
		return "", fmt.Errorf("invalid relay URL scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	return u.String(), nil
}

// PairResult is the answer of POST /pair.
type PairResult struct {
	Token     string `json:"token"`
	MiraToken string `json:"mira_token,omitempty"`
	User      string `json:"user,omitempty"`
	Device    string `json:"device,omitempty"`
}

// Apply stores the pairing result in c. A legacy code has no MIRA token, so
// the old MIRA fields are cleared.
func (c *Config) Apply(r PairResult) {
	c.DeviceToken = r.Token
	c.MiraToken, c.User, c.Device = r.MiraToken, r.User, r.Device
}

// MiraSetup returns the text to paste into MIRA's MCP Servers form, one field
// per line. It returns false if the config has no MIRA token.
func (c Config) MiraSetup() (string, bool) {
	if c.MiraToken == "" || c.RelayURL == "" {
		return "", false
	}
	u, err := endpoint(c.RelayURL, "/mcp", false)
	if err != nil {
		return "", false
	}
	name := "ibis"
	if c.Device != "" {
		name = "ibis_" + c.Device
	}
	return "Name: " + name + "\nTransport: http\nURL: " + u + "\nAuth token: " + c.MiraToken + "\n", true
}

// Pair exchanges a pairing code for a device token at POST <relay>/pair.
func Pair(ctx context.Context, relayURL, code string) (string, error) {
	r, err := PairFull(ctx, relayURL, code)
	return r.Token, err
}

// PairFull is like Pair but returns the whole answer (MIRA token, names).
func PairFull(ctx context.Context, relayURL, code string) (PairResult, error) {
	var out PairResult
	pairURL, err := endpoint(relayURL, "/pair", false)
	if err != nil {
		return out, err
	}
	body, _ := json.Marshal(map[string]string{"code": strings.TrimSpace(code)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pairURL, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("pairing failed: %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Token == "" {
		return PairResult{}, errors.New("pairing failed: bad response from relay")
	}
	return out, nil
}
