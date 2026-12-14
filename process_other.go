//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
)

// The app targets Windows; these stubs only let it build (and run the tests) elsewhere.

func hideWindow(cmd *exec.Cmd) {}
func detach(cmd *exec.Cmd)     {}
func newConsole(cmd *exec.Cmd) {}

func showError(title, text string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, text)
}
