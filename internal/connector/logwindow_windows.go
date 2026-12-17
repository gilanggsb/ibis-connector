//go:build windows

package connector

import (
	webview "github.com/jchv/go-webview2"
	"os/exec"
	"strconv"
)

func runLogWindow(url string) {
	w := webview.New(false)
	if w == nil {
		_ = exec.Command("cmd", "/c", "start", "", url).Start()
		return
	}
	defer w.Destroy()
	w.SetTitle("ibis Connector Logs")
	w.SetSize(1000, 700, webview.HintNone)
	w.SetSize(640, 400, webview.HintMin)
	w.Navigate(url)
	w.Run()
}

func focusLogWindow(pid int) error {
	return exec.Command("powershell", "-NoProfile", "-Command", "(New-Object -ComObject WScript.Shell).AppActivate("+strconv.Itoa(pid)+")").Run()
}
