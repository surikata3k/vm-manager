package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakes replaces everything that touches the real machine: config, inventory,
// ~/.ssh, vmrun, terminals and the tray. It records the calls.
type fakes struct {
	mu        sync.Mutex
	vmrun     [][]string
	terminals [][]string
	tray      []string
	ensured   bool
	dir       string
	vms       []VM
	folders   map[string]Folder
}

func (f *fakes) vmrunCalls(first string) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.vmrun {
		if c[0] == first {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakes) lastTerminal(t *testing.T) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.terminals) == 0 {
		t.Fatal("no terminal was opened")
	}
	return f.terminals[len(f.terminals)-1]
}

var fakeVMs = []VM{
	{Name: "Debian", Path: `C:\VMs\Debian\Debian.vmx`, State: StateOff},
	{Name: "Ubuntu", Path: `C:\VMs\Ubuntu\Ubuntu.vmx`, State: StateOn},
}

func setup(t *testing.T) *fakes {
	t.Helper()
	dir := t.TempDir()
	f := &fakes{dir: dir, vms: append([]VM(nil), fakeVMs...), folders: map[string]Folder{}}

	restore := []func(){}
	swap := func(set, reset func()) { set(); restore = append(restore, reset) }

	oldCfg, oldLegacy, oldInv, oldSSH := configPath, legacyConfigPath, inventoryPath, sshDir
	swap(func() {
		configPath = filepath.Join(dir, "vm-manager", "config.json")
		legacyConfigPath = filepath.Join(dir, "vmgestor", "config.json")
		inventoryPath = filepath.Join(dir, "VMware", "inventory.vmls")
		sshDir = filepath.Join(dir, ".ssh")
	}, func() { configPath, legacyConfigPath, inventoryPath, sshDir = oldCfg, oldLegacy, oldInv, oldSSH })

	oldVmrun, oldFind, oldAll, oldFolders := vmrun, findVmrun, allVMsWithState, libraryFolders
	swap(func() {
		findVmrun = func() string { return "vmrun.exe" }
		allVMsWithState = func() []VM { return applyParents(append([]VM(nil), f.vms...)) }
		libraryFolders = func() map[string]Folder { return f.folders }
		vmrun = func(_ time.Duration, args ...string) (int, string) {
			f.mu.Lock()
			f.vmrun = append(f.vmrun, args)
			f.mu.Unlock()
			switch args[0] {
			case "getGuestIPAddress":
				return 0, "192.168.1.50"
			case "listSnapshots":
				return 0, "Total snapshots: 2\nbase\nafter-update"
			case "list":
				return 0, "Total running VMs: 0"
			}
			return 0, ""
		}
	}, func() { vmrun, findVmrun, allVMsWithState, libraryFolders = oldVmrun, oldFind, oldAll, oldFolders })

	oldTerm, oldSend, oldEnsure, oldRefresh := openInNewTerminal, traySend, ensureTray, refreshEvery
	swap(func() {
		openInNewTerminal = func(args []string, title string, newWindow bool) error {
			f.mu.Lock()
			f.terminals = append(f.terminals, args)
			f.mu.Unlock()
			return nil
		}
		traySend = func(c string) bool {
			f.mu.Lock()
			f.tray = append(f.tray, c)
			f.mu.Unlock()
			return true
		}
		ensureTray = func() { f.ensured = true }
		refreshEvery = time.Hour
	}, func() {
		openInNewTerminal, traySend, ensureTray, refreshEvery = oldTerm, oldSend, oldEnsure, oldRefresh
	})
	oldStop, oldVersion, oldAPI, oldExe := stopTray, version, releasesURL, executablePath
	swap(func() {
		stopTray = func() { traySend("quit") }
		releasesURL = "http://127.0.0.1:1/never-called" // tests never reach GitHub
	}, func() { stopTray, version, releasesURL, executablePath = oldStop, oldVersion, oldAPI, oldExe })

	t.Cleanup(func() {
		for i := len(restore) - 1; i >= 0; i-- {
			restore[i]()
		}
	})
	return f
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if strings.Contains(x, s) {
			return true
		}
	}
	return false
}
