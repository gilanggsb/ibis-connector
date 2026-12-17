//go:build !darwin && !windows

package connector

import "os/exec"

func runLogWindow(url string) {
	_ = exec.Command("xdg-open", url).Start()
}

func focusLogWindow(pid int) error { return nil }
