package main

import (
	"net"
	"os"
	"os/exec"
	"time"
)

const trayAddr = "127.0.0.1:47821" // local port between the UI and the tray icon

// openInNewTerminal opens args in a new Windows Terminal tab (or window),
// or in a new console if Windows Terminal is not installed.
var openInNewTerminal = func(args []string, title string, newWindow bool) error {
	var cmd *exec.Cmd
	if wt, err := exec.LookPath("wt"); err == nil {
		win := "0"
		if newWindow {
			win = "new"
		}
		cmd = exec.Command(wt, append([]string{"-w", win, "new-tab", "--title", title}, args...)...)
	} else {
		cmd = exec.Command(args[0], args[1:]...)
		newConsole(cmd)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// traySend sends a command (ping, refresh, quit) to the tray icon; false if it is not running.
var traySend = func(command string) bool {
	conn, err := net.DialTimeout("tcp", trayAddr, 500*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_, err = conn.Write([]byte(command))
	return err == nil
}

// stopTray asks the tray icon to quit and waits (up to 5 s) until it is gone, so a new one can start.
var stopTray = func() {
	if !traySend("quit") {
		return
	}
	for i := 0; i < 50 && traySend("ping"); i++ {
		time.Sleep(100 * time.Millisecond)
	}
}

// startDetached starts exe with args as a detached process (no console).
func startDetached(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// ensureTray starts the tray icon as a detached process if it is not running yet.
var ensureTray = func() {
	if traySend("ping") {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	startDetached(exe, "--tray")
}
