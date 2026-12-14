// VM Manager: a terminal UI to manage VMware Workstation virtual machines,
// with a system tray icon (Windows).
//
//	vmmanager                Opens the terminal UI (and starts the tray icon if it is not running)
//	vmmanager --tray         Only the tray icon
//	vmmanager --clone <vmx>  Opens the terminal UI with the clone dialog for that VM (used by the tray)
//	vmmanager --update       Updates to the latest release from GitHub
//	vmmanager --version      Shows the version
//
// Everything goes through `vmrun -T ws …`, which ships with Workstation.
// Optional settings: %APPDATA%\vm-manager\config.json (see Config).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// version is set when building a release: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	trayOnly := flag.Bool("tray", false, "run only the system tray icon")
	clone := flag.String("clone", "", "open the clone dialog for this .vmx file")
	update := flag.Bool("update", false, "update to the latest release and exit")
	showVersion := flag.Bool("version", false, "show the version and exit")
	flag.Parse()

	switch {
	case *showVersion:
		fmt.Println("vmmanager", version)
		return
	case *update:
		os.Exit(updateFromCLI())
	}
	cleanupOldExe()
	if *trayOnly {
		runTray()
		return
	}
	ensureTray()
	restart, err := runTUI(*clone)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if restart != "" {
		os.Exit(runAgain(restart))
	}
}

// runAgain runs the updated .exe in this same console (Windows has no exec) and returns its exit code.
func runAgain(exe string) int {
	cmd := exec.Command(exe)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			return e.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "Could not start the new version:", err)
		return 1
	}
	return 0
}

func updateFromCLI() int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rel, err := latestRelease(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Could not check for updates:", err)
		return 1
	}
	if !newerThan(rel.Version, version) {
		fmt.Printf("You already have the latest version (%s).\n", version)
		return 0
	}
	fmt.Printf("Updating %s → %s…\n", version, rel.Version)
	if _, err := applyUpdate(ctx, rel); err != nil {
		fmt.Fprintln(os.Stderr, "Update failed:", err)
		return 1
	}
	stopTray() // the tray runs the old version; it starts again with the new one
	fmt.Println("Updated. Start vmmanager again to use the new version.")
	return 0
}
