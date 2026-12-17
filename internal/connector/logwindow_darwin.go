//go:build darwin

package connector

import (
	"github.com/webview/webview_go"
	"os/exec"
	"strconv"
)

func runLogWindow(url string) {
	w := webview.New(false)
	if w == nil {
		_ = exec.Command("open", url).Start()
		return
	}
	defer w.Destroy()
	w.SetTitle("ibis Connector Logs")
	w.SetSize(1000, 700, webview.HintNone)
	w.SetSize(640, 400, webview.HintMin)
	w.Navigate(url)
	showWindow(w.Window())
	w.Run()
}

func focusLogWindow(pid int) error {
	return exec.Command("osascript", "-e", "on run argv", "-e", "tell application \"System Events\" to set frontmost of first process whose unix id is (item 1 of argv as integer) to true", "-e", "end run", strconv.Itoa(pid)).Run()
}
