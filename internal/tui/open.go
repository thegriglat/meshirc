package tui

import (
	"fmt"
	"os/exec"
	"runtime"
	"time"
)

// openWait is how long systemOpen waits for the opener to fail fast (bad
// path, no handler). Openers that stay around (some xdg-open handlers run
// the program in the foreground) are left running.
const openWait = 2 * time.Second

// systemOpen opens path with the default program: open on macOS, xdg-open
// on Linux and BSD, rundll32 url.dll,FileProtocolHandler on Windows (unlike
// cmd /c start it needs no quoting of &, ^ or % in names). The opener
// gets no terminal: stdin/stdout/stderr are the null device, so it cannot
// draw over the UI.
func systemOpen(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s: %w", cmd.Path, err)
		}
	case <-time.After(openWait):
	}
	return nil
}
