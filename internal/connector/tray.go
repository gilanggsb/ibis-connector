package connector

import (
	"context"
	"log"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"fyne.io/systray"
)

// Tray status texts.
const (
	TrayConnected = "Connected"
	TrayNoIbis    = "ibisOffice not open"
	TrayOffline   = "Offline"
	TrayNotPaired = "Not paired"
	TrayPaused    = "Disconnected (paused)"
)

// trayStatus maps the link state and the last child state to a tray text.
func trayStatus(link, child string) string {
	switch {
	case link != "connected":
		return TrayOffline
	case child == StatusChildExited || child == StatusStartFailed:
		return TrayNoIbis
	default:
		return TrayConnected
	}
}

// BuildBridge creates a Bridge that runs ibisOffice for cfg.
func BuildBridge(cfg Config) (*Bridge, error) {
	exe, err := FindIbisOffice(cfg.IbisPath)
	if err != nil {
		return nil, err
	}
	args := IbisArgs(cfg.AllowDir)
	child := &Child{NewCmd: func() *exec.Cmd {
		cmd := exec.Command(exe, args...)
		cmd.Stderr = os.Stderr
		return cmd
	}}
	return NewBridge(cfg, child)
}

// Tray is the tray icon app.
type Tray struct {
	CfgPath string
	Cfg     Config

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	link   string
	child  string
	gen    int // bridge generation; callbacks from older bridges are ignored

	viewer     *LogViewer
	bridge     *Bridge // running bridge, nil if none
	statusItem *systray.MenuItem
}

// RunTray shows the tray icon and blocks until the user quits or ctx ends.
func RunTray(ctx context.Context, cfgPath string, cfg Config) {
	t := &Tray{CfgPath: cfgPath, Cfg: cfg, link: "offline"}
	go func() {
		<-ctx.Done()
		systray.Quit()
	}()
	systray.Run(t.onReady, func() {
		t.stopBridge()
		if t.viewer != nil {
			_ = t.viewer.Close()
		}
	})
}

func (t *Tray) onReady() {
	systray.SetIcon(iconBytes())
	systray.SetTooltip("ibis Connector")
	if runtime.GOOS == "darwin" {
		systray.SetTitle("ibis")
	}

	t.statusItem = systray.AddMenuItem("", "Connection status")
	t.statusItem.Disable()
	systray.AddSeparator()
	pairItem := systray.AddMenuItem("Pair with code...", "Enter the 6-digit pairing code")
	folderItem := systray.AddMenuItem("Choose folder...", "Folder ibisOffice may use")
	logsItem := systray.AddMenuItem("Show logs", "Open the recent connector calls")
	openFolderItem := systray.AddMenuItem("Open log folder", "Open connector log files")
	miraItem := systray.AddMenuItem("Copy MIRA setup", "Copy the MIRA MCP server fields")
	pingItem := systray.AddMenuItem("Ping", "Check the relay and ibisOffice")
	loginItem := systray.AddMenuItemCheckbox("Start at login", "Start the Connector at login", false)
	t.mu.Lock()
	connected := !t.Cfg.Paused
	t.mu.Unlock()
	connItem := systray.AddMenuItemCheckbox("Connected", "Switch the connection on or off", connected)
	systray.AddSeparator()
	quitItem := systray.AddMenuItem("Quit", "Quit the Connector")

	auto, err := NewAutostart(t.CfgPath)
	if err != nil {
		log.Printf("tray: autostart: %v", err)
		loginItem.Disable()
	} else if auto.Enabled() {
		loginItem.Check()
	}

	t.refresh()
	t.startBridge()

	go t.menuLoop(auto, pairItem, folderItem, logsItem, openFolderItem, miraItem, pingItem, loginItem, connItem, quitItem)
}

// menuLoop handles menu clicks until the user quits.
func (t *Tray) menuLoop(auto *Autostart, pairItem, folderItem, logsItem, openFolderItem, miraItem, pingItem, loginItem, connItem, quitItem *systray.MenuItem) {
	for {
		select {
		case <-pairItem.ClickedCh:
			t.pairDialog()
		case <-folderItem.ClickedCh:
			t.folderDialog()
		case <-logsItem.ClickedCh:
			t.showLogs()
		case <-openFolderItem.ClickedCh:
			if err := OpenLogFolder(); err != nil {
				log.Printf("tray: open log folder: %v", err)
			}
		case <-miraItem.ClickedCh:
			t.copyMiraSetup(false)
		case <-pingItem.ClickedCh:
			t.pingDialog()
		case <-loginItem.ClickedCh:
			if auto == nil {
				continue
			}
			want := !loginItem.Checked()
			if err := auto.Set(want); err != nil {
				log.Printf("tray: autostart: %v", err)
				continue
			}
			toggle(loginItem, want)
		case <-connItem.ClickedCh:
			want := !connItem.Checked()
			toggle(connItem, want)
			t.setPaused(!want)
		case <-quitItem.ClickedCh:
			systray.Quit()
			return
		}
	}
}

func toggle(item *systray.MenuItem, on bool) {
	if on {
		item.Check()
	} else {
		item.Uncheck()
	}
}

func (t *Tray) refresh() {
	t.mu.Lock()
	paired := t.Cfg.RelayURL != "" && t.Cfg.DeviceToken != ""
	paused := t.Cfg.Paused
	text := trayStatus(t.link, t.child)
	t.mu.Unlock()
	if !paired {
		text = TrayNotPaired
	} else if paused {
		text = TrayPaused
	}
	t.statusItem.SetTitle("Status: " + text)
	systray.SetTooltip("ibis Connector: " + text)
}

func (t *Tray) onStatus(gen int, state string) {
	t.mu.Lock()
	if gen != t.gen {
		t.mu.Unlock()
		return
	}
	switch state {
	case StatusChildExited, StatusStartFailed:
		t.child = state
	case "connected":
		t.link, t.child = state, ""
	default:
		t.link = state
	}
	t.mu.Unlock()
	t.refresh()
}

// startBridge starts the bridge if the config is complete.
func (t *Tray) startBridge() {
	t.stopBridge()
	t.mu.Lock()
	cfg := t.Cfg
	t.gen++
	gen := t.gen
	t.link, t.child = "offline", ""
	t.mu.Unlock()
	t.refresh()
	if cfg.Paused || cfg.RelayURL == "" || cfg.DeviceToken == "" {
		return
	}
	b, err := BuildBridge(cfg)
	if err != nil {
		log.Printf("tray: %v", err)
		return
	}
	b.OnStatus = func(state, _ string) { t.onStatus(gen, state) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.mu.Lock()
	t.cancel, t.done = cancel, done
	t.bridge = b
	t.mu.Unlock()
	go func() {
		defer close(done)
		_ = b.Run(ctx)
	}()
}

// stopBridge stops the running bridge and waits for it (and the child) to end.
func (t *Tray) stopBridge() {
	t.mu.Lock()
	cancel, done := t.cancel, t.done
	t.cancel, t.done = nil, nil
	t.bridge = nil
	t.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// update applies fn to the config under the lock, saves it, and restarts the
// bridge. A save error is logged and the bridge is not restarted.
func (t *Tray) update(fn func(*Config)) {
	t.mu.Lock()
	fn(&t.Cfg)
	cfg := t.Cfg
	t.mu.Unlock()
	if err := cfg.Save(t.CfgPath); err != nil {
		log.Printf("tray: save config: %v", err)
		return
	}
	t.startBridge()
}

// setPaused saves the paused choice and stops or starts the bridge.
func (t *Tray) setPaused(p bool) {
	t.update(func(c *Config) { c.Paused = p })
}

func (t *Tray) pairDialog() {
	t.mu.Lock()
	relay := t.Cfg.RelayURL
	t.mu.Unlock()
	if relay == "" {
		u, err := AskText("Relay URL (for example https://relay.example.com):")
		if err != nil {
			return
		}
		relay = u
	}
	code, err := AskText("Pairing code (6 digits):")
	if err != nil {
		return
	}
	res, err := PairFull(context.Background(), relay, code)
	if err != nil {
		log.Printf("tray: %v", err)
		_, _ = AskText("Pairing failed: " + err.Error() + "\nPress OK or Cancel to close.")
		return
	}
	t.update(func(c *Config) {
		c.RelayURL = relay
		c.Apply(res)
		c.Paused = false
	})
	t.copyMiraSetup(true)
}

// copyMiraSetup copies the MIRA setup text and tells the user. After pairing
// it stays silent when there is no MIRA token.
func (t *Tray) copyMiraSetup(afterPair bool) {
	t.mu.Lock()
	cfg := t.Cfg
	t.mu.Unlock()
	text, ok := cfg.MiraSetup()
	if !ok {
		if !afterPair {
			ShowInfo("No MIRA setup yet. Pair this device with a code from your admin first.")
		}
		return
	}
	if err := CopyToClipboard(text); err != nil {
		log.Printf("tray: clipboard: %v", err)
		ShowInfo("Paste these fields in MIRA, MCP Servers:\n\n" + text)
		return
	}
	ShowInfo("MIRA setup copied. Paste each line in MIRA, MCP Servers:\n\n" + text)
}

// pingDialog runs Bridge.Ping and shows the result. The dialog blocks, so the
// ping runs first and only then the result is shown.
func (t *Tray) pingDialog() {
	t.mu.Lock()
	b := t.bridge
	t.mu.Unlock()
	if b == nil {
		ShowInfo("Ping failed: the connector is not running (not paired or paused).")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ShowInfo("Ping result\n\n" + b.Ping(ctx).String())
}

func (t *Tray) folderDialog() {
	dir, err := AskFolder("Choose the folder ibisOffice may use")
	if err != nil {
		return
	}
	t.update(func(c *Config) { c.AllowDir = dir })
}

func (t *Tray) showLogs() {
	if t.viewer == nil {
		t.viewer = NewLogViewer(DefaultCalls(), func(ctx context.Context) PingResult {
			t.mu.Lock()
			b := t.bridge
			t.mu.Unlock()
			if b == nil {
				return PingResult{RelayErr: "connector is not running", IbisErr: "connector is not running"}
			}
			return b.Ping(ctx)
		})
	}
	if err := t.viewer.Open(); err != nil {
		log.Printf("tray: show logs: %v", err)
	}
}
