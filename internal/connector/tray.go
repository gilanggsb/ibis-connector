package connector

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"os/exec"
	"runtime"
	"sync"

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

	statusItem *systray.MenuItem
}

// RunTray shows the tray icon and blocks until the user quits or ctx ends.
func RunTray(ctx context.Context, cfgPath string, cfg Config) {
	t := &Tray{CfgPath: cfgPath, Cfg: cfg, link: "offline"}
	go func() {
		<-ctx.Done()
		systray.Quit()
	}()
	systray.Run(t.onReady, t.stopBridge)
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
	miraItem := systray.AddMenuItem("Copy MIRA setup", "Copy the MIRA MCP server fields")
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

	go func() {
		for {
			select {
			case <-pairItem.ClickedCh:
				t.pairDialog()
			case <-folderItem.ClickedCh:
				t.folderDialog()
			case <-miraItem.ClickedCh:
				t.copyMiraSetup(false)
			case <-loginItem.ClickedCh:
				if auto == nil {
					continue
				}
				want := !loginItem.Checked()
				if err := auto.Set(want); err != nil {
					log.Printf("tray: autostart: %v", err)
					continue
				}
				if want {
					loginItem.Check()
				} else {
					loginItem.Uncheck()
				}
			case <-connItem.ClickedCh:
				want := !connItem.Checked()
				if want {
					connItem.Check()
				} else {
					connItem.Uncheck()
				}
				t.setPaused(!want)
			case <-quitItem.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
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

func (t *Tray) onStatus(gen int, state, _ string) {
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
	b.OnStatus = func(state, detail string) { t.onStatus(gen, state, detail) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.mu.Lock()
	t.cancel, t.done = cancel, done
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
	t.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// setPaused saves the paused choice and stops or starts the bridge.
func (t *Tray) setPaused(p bool) {
	t.mu.Lock()
	t.Cfg.Paused = p
	cfg := t.Cfg
	t.mu.Unlock()
	if err := cfg.Save(t.CfgPath); err != nil {
		log.Printf("tray: save config: %v", err)
	}
	t.startBridge()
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
	t.mu.Lock()
	t.Cfg.RelayURL = relay
	t.Cfg.Apply(res)
	t.Cfg.Paused = false
	cfg := t.Cfg
	t.mu.Unlock()
	if err := cfg.Save(t.CfgPath); err != nil {
		log.Printf("tray: save config: %v", err)
	}
	t.startBridge()
	t.copyMiraSetup(true)
}

// copyMiraSetup copies the MIRA setup text and tells the user. After pairing
// it stays silent when there is no MIRA token (legacy code).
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

func (t *Tray) folderDialog() {
	dir, err := AskFolder("Choose the folder ibisOffice may use")
	if err != nil {
		return
	}
	t.mu.Lock()
	t.Cfg.AllowDir = dir
	cfg := t.Cfg
	t.mu.Unlock()
	if err := cfg.Save(t.CfgPath); err != nil {
		log.Printf("tray: save config: %v", err)
	}
	t.startBridge()
}

// iconBytes returns a small generated icon: a PNG, or an ICO wrapping the PNG
// on Windows.
func iconBytes() []byte {
	const n = 32
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	blue := color.RGBA{0x1f, 0x6f, 0xeb, 0xff}
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			dx, dy := float64(x)-15.5, float64(y)-15.5
			if dx*dx+dy*dy <= 15*15 {
				img.Set(x, y, blue)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	if runtime.GOOS != "windows" {
		return buf.Bytes()
	}
	var ico bytes.Buffer
	_ = binary.Write(&ico, binary.LittleEndian, []uint16{0, 1, 1})
	ico.Write([]byte{n, n, 0, 0})
	_ = binary.Write(&ico, binary.LittleEndian, []uint16{1, 32})
	_ = binary.Write(&ico, binary.LittleEndian, []uint32{uint32(buf.Len()), 22})
	ico.Write(buf.Bytes())
	return ico.Bytes()
}
