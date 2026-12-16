package connector

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// ErrDialogCancelled is returned when the user closes a dialog.
var ErrDialogCancelled = errors.New("dialog cancelled")

// AskText shows a one-line input box and returns the text.
func AskText(prompt string) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		return runDialog("osascript",
			"-e", "on run argv",
			"-e", `text returned of (display dialog (item 1 of argv) default answer "" with title "ibis Connector")`,
			"-e", "end run", prompt)
	case "windows":
		return runDialog("powershell", "-NoProfile", "-Command",
			"Add-Type -AssemblyName Microsoft.VisualBasic; [Microsoft.VisualBasic.Interaction]::InputBox($env:IBIS_PROMPT, 'ibis Connector')",
			"IBIS_PROMPT="+prompt)
	default:
		return runDialog("zenity", "--entry", "--title=ibis Connector", "--text="+prompt)
	}
}

// AskFolder shows a folder chooser and returns the chosen path.
func AskFolder(prompt string) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		return runDialog("osascript",
			"-e", "on run argv",
			"-e", "POSIX path of (choose folder with prompt (item 1 of argv))",
			"-e", "end run", prompt)
	case "windows":
		return runDialog("powershell", "-NoProfile", "-Command",
			"Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.FolderBrowserDialog; $d.Description = $env:IBIS_PROMPT; if ($d.ShowDialog() -eq 'OK') { $d.SelectedPath } else { exit 1 }",
			"IBIS_PROMPT="+prompt)
	default:
		return runDialog("zenity", "--file-selection", "--directory", "--title="+prompt)
	}
}

// CopyToClipboard puts text on the system clipboard.
func CopyToClipboard(text string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "windows":
		cmd = exec.Command("powershell", "-NoProfile", "-Command", "$input | Set-Clipboard")
	default:
		cmd = exec.Command("xclip", "-selection", "clipboard")
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

// ShowInfo shows a message box with an OK button.
func ShowInfo(msg string) {
	switch runtime.GOOS {
	case "darwin":
		_, _ = runDialog("osascript",
			"-e", "on run argv",
			"-e", `display dialog (item 1 of argv) with title "ibis Connector" buttons {"OK"} default button "OK"`,
			"-e", "end run", msg)
	case "windows":
		_, _ = runDialog("powershell", "-NoProfile", "-Command",
			"Add-Type -AssemblyName System.Windows.Forms; [void][System.Windows.Forms.MessageBox]::Show($env:IBIS_PROMPT, 'ibis Connector'); 'ok'",
			"IBIS_PROMPT="+msg)
	default:
		_, _ = runDialog("zenity", "--info", "--title=ibis Connector", "--text="+msg)
	}
}

// runDialog runs a helper program. For powershell, a trailing "NAME=value"
// argument is passed as an environment variable instead of an argument.
func runDialog(name string, args ...string) (string, error) {
	var env []string
	if name == "powershell" && len(args) > 0 {
		env = []string{args[len(args)-1]}
		args = args[:len(args)-1]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", ErrDialogCancelled
		}
		return "", err
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "", ErrDialogCancelled
	}
	return text, nil
}
