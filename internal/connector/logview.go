package connector

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed logweb/*
var logWebFiles embed.FS

// LogViewer serves the authenticated loopback endpoint used by the log window.
type LogViewer struct {
	calls *CallLog
	ping  func(context.Context) PingResult
	ln    net.Listener
	url   string
	mu    sync.Mutex
	cmd   *exec.Cmd
}

func NewLogViewer(calls *CallLog, ping func(context.Context) PingResult) *LogViewer {
	return &LogViewer{calls: calls, ping: ping}
}

func (v *LogViewer) Start() (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ln != nil {
		return v.url, nil
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	v.ln = ln
	v.url = "http://" + ln.Addr().String() + "/" + hex.EncodeToString(token[:]) + "/"
	mux := http.NewServeMux()
	mux.HandleFunc("/", v.handle)
	go func() {
		if err := http.Serve(ln, mux); err != nil && !isClosed(err) {
			log.Printf("log viewer: %v", err)
		}
	}()
	return v.url, nil
}

func (v *LogViewer) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ln == nil {
		return nil
	}
	err := v.ln.Close()
	v.ln = nil
	return err
}

func isClosed(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed)
}

func (v *LogViewer) handle(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	base := v.url
	v.mu.Unlock()
	prefix := strings.TrimPrefix(base, "http://"+r.Host)
	if base == "" || !strings.HasPrefix(prefix, "/") || !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	path := "/" + strings.TrimPrefix(r.URL.Path, prefix)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; style-src 'self'; script-src 'self';")
	switch path {
	case "/", "":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		b, _ := logWebFiles.ReadFile("logweb/index.html")
		_, _ = w.Write(b)
	case "/app.js", "/style.css":
		b, err := logWebFiles.ReadFile("logweb" + path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", map[string]string{"/app.js": "text/javascript; charset=utf-8", "/style.css": "text/css; charset=utf-8"}[path])
		_, _ = w.Write(b)
	case "/api/calls":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v.calls.Recent(0))
	case "/api/ping":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if v.ping == nil {
			http.Error(w, "ping unavailable", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"result": v.ping(ctx).String()})
	default:
		http.NotFound(w, r)
	}
}

func (v *LogViewer) Open() error {
	url, err := v.Start()
	if err != nil {
		return err
	}
	v.mu.Lock()
	if v.cmd != nil && v.cmd.Process != nil {
		pid := v.cmd.Process.Pid
		v.mu.Unlock()
		return focusLogWindow(pid)
	}
	exe, err := os.Executable()
	if err != nil {
		v.mu.Unlock()
		return err
	}
	cmd := exec.Command(exe, "logview", "--url", url)
	if err := cmd.Start(); err != nil {
		v.mu.Unlock()
		return err
	}
	v.cmd = cmd
	v.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		v.mu.Lock()
		if v.cmd == cmd {
			v.cmd = nil
		}
		v.mu.Unlock()
	}()
	return nil
}

func OpenLogFolder() error {
	dir, err := LogDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", dir)
	case "windows":
		cmd = exec.Command("explorer", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	return cmd.Start()
}

// RunLogWindow opens the native viewer subprocess window.
func RunLogWindow(url string) { runLogWindow(url) }
