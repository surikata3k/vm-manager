package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type VMState string

const (
	StateOn        VMState = "on"
	StateSuspended VMState = "suspended"
	StateOff       VMState = "off"
)

type VM struct {
	Name   string
	Path   string // .vmx file
	State  VMState
	Parent string // ID of the Workstation library folder; "" = top level
}

// Folder is a folder of the Workstation library.
type Folder struct {
	ID     string
	Parent string // "" = top level
	Name   string
}

var vmrunCandidates = []string{
	`C:\Program Files (x86)\VMware\VMware Workstation\vmrun.exe`,
	`C:\Program Files\VMware\VMware Workstation\vmrun.exe`,
}

var inventoryPath = filepath.Join(appData(), "VMware", "inventory.vmls")

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// findVmrun returns the path to vmrun.exe, or "" if it cannot be found.
var findVmrun = func() string {
	if p := loadConfig().Vmrun; p != "" && fileExists(p) {
		return p
	}
	if p, err := exec.LookPath("vmrun"); err == nil {
		return p
	}
	for _, c := range vmrunCandidates {
		if fileExists(c) {
			return c
		}
	}
	return ""
}

// vmrun runs `vmrun -T ws <args>` and returns (exit code, output).
// Always call it outside the UI thread: it can take minutes.
var vmrun = func(timeout time.Duration, args ...string) (int, string) {
	exe := findVmrun()
	if exe == "" {
		return 1, "vmrun.exe not found"
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, append([]string{"-T", "ws"}, args...)...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 1, "timed out"
	}
	if err != nil {
		code := 1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		if text == "" {
			text = err.Error()
		}
		return code, text
	}
	return 0, text
}

// vmKey normalises a .vmx path so it can be compared and used as a map key.
func vmKey(vmx string) string {
	return strings.ToLower(filepath.Clean(vmx))
}

var inventoryLine = regexp.MustCompile(`^\s*(vmlist\d+)\.(\w+)\s*=\s*"(.*)"`)

// parseInventory reads the Workstation library: its VMs (that still exist) and its folders.
func parseInventory() ([]VM, map[string]Folder) {
	folders := map[string]Folder{}
	data, err := os.ReadFile(inventoryPath)
	if err != nil {
		return nil, folders
	}
	entries := map[string]map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		m := inventoryLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		if entries[m[1]] == nil {
			entries[m[1]] = map[string]string{}
		}
		entries[m[1]][m[2]] = m[3]
	}
	var vms []VM
	for _, e := range entries {
		parent := e["ParentID"]
		if parent == "0" {
			parent = ""
		}
		if e["Type"] == "2" || strings.HasPrefix(e["UUID"], "folder:") {
			if id := e["ItemID"]; id != "" {
				name := e["DisplayName"]
				if name == "" {
					name = "Folder"
				}
				folders[id] = Folder{ID: id, Parent: parent, Name: name}
			}
			continue
		}
		vmx := e["config"]
		if !strings.HasSuffix(strings.ToLower(vmx), ".vmx") || !fileExists(vmx) {
			continue
		}
		name := e["DisplayName"]
		if name == "" {
			name = stem(vmx)
		}
		vms = append(vms, VM{Name: name, Path: vmx, Parent: parent})
	}
	return vms, folders
}

// libraryFolders returns the folders of the Workstation library.
var libraryFolders = func() map[string]Folder {
	_, folders := parseInventory()
	return folders
}

// discoverVMs returns the VMs in the Workstation library plus extra_vms from the config.
func discoverVMs() []VM {
	vms := map[string]VM{}
	lib, _ := parseInventory()
	for _, v := range lib {
		vms[vmKey(v.Path)] = v
	}
	cfg := loadConfig()
	for _, vmx := range cfg.ExtraVMs {
		if _, seen := vms[vmKey(vmx)]; !seen && fileExists(vmx) {
			vms[vmKey(vmx)] = VM{Name: stem(vmx), Path: vmx}
		}
	}
	list := make([]VM, 0, len(vms))
	for _, v := range vms {
		list = append(list, v)
	}
	sortVMs(list)
	return list
}

func sortVMs(list []VM) {
	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
}

func stem(p string) string {
	base := filepath.Base(p)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// runningVMs returns the keys of the VMs that `vmrun list` reports as running.
func runningVMs() map[string]string {
	code, out := vmrun(30*time.Second, "list")
	running := map[string]string{}
	if code != 0 {
		return running
	}
	lines := strings.Split(out, "\n")
	for _, l := range lines[1:] { // first line: "Total running VMs: N"
		if l = strings.TrimSpace(l); l != "" {
			running[vmKey(l)] = l
		}
	}
	return running
}

// allVMsWithState returns every known VM (except the hidden ones) with its state:
// on if `vmrun list` shows it, suspended if there is a *.vmss next to it, otherwise off.
var allVMsWithState = func() []VM {
	vms := discoverVMs()
	running := runningVMs()
	known := map[string]bool{}
	for _, v := range vms {
		known[vmKey(v.Path)] = true
	}
	for k, path := range running { // running VMs that are not in the library
		if !known[k] {
			vms = append(vms, VM{Name: stem(path), Path: path})
		}
	}
	vms = applyParents(vms)
	hidden := loadConfig().HiddenVMs
	out := vms[:0]
	for _, v := range vms {
		if hasPath(hidden, v.Path) {
			continue
		}
		switch {
		case running[vmKey(v.Path)] != "":
			v.State = StateOn
		case hasSuspendFile(v.Path):
			v.State = StateSuspended
		default:
			v.State = StateOff
		}
		out = append(out, v)
	}
	sortVMs(out)
	return out
}

func hasSuspendFile(vmx string) bool {
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(vmx), "*.vmss"))
	return len(matches) > 0
}

func listSnapshots(vmx string) []string {
	code, out := vmrun(2*time.Minute, "listSnapshots", vmx)
	if code != 0 {
		return nil
	}
	var snaps []string
	for _, l := range strings.Split(out, "\n")[1:] { // first line: "Total snapshots: N"
		if l = strings.TrimSpace(l); l != "" {
			snaps = append(snaps, l)
		}
	}
	return snaps
}

// guestIP needs VMware Tools / open-vm-tools in the guest.
func guestIP(vmx string) (string, error) {
	code, out := vmrun(90*time.Second, "getGuestIPAddress", vmx, "-wait")
	if code != 0 || !ipRe.MatchString(out) {
		if out == "" {
			out = "unknown error"
		}
		return "", errors.New(out)
	}
	return out, nil
}

var ipRe = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$`)

// ── Clones ──

var invalidName = regexp.MustCompile(`[<>:"/\\|?*]`)

func validCloneName(name string) bool {
	return strings.TrimSpace(name) != "" && !invalidName.MatchString(name)
}

// cloneTarget puts the clone in a sibling folder of the original: <parent>\<name>\<name>.vmx
func cloneTarget(vmx, name string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(vmx)), name, name+".vmx")
}

// cloneVM clones vm (from its current state or from snapshot) and adds it to extra_vms,
// because vmrun does not add clones to the Workstation library. The clone is shown
// in the same library folder as the original.
func cloneVM(vm VM, name string, linked bool, snapshot string) (int, string) {
	if !validCloneName(name) {
		return 1, "invalid name"
	}
	dest := cloneTarget(vm.Path, name)
	if fileExists(filepath.Dir(dest)) {
		return 1, fmt.Sprintf("folder %s already exists", filepath.Dir(dest))
	}
	kind := "full"
	if linked {
		kind = "linked"
	}
	args := []string{"clone", vm.Path, dest, kind, "-cloneName=" + name}
	if snapshot != "" {
		args = append(args, "-snapshot="+snapshot)
	}
	code, out := vmrun(time.Hour, args...)
	if code != 0 {
		return code, out
	}
	err := updateConfig(func(c *Config) {
		if !hasPath(c.ExtraVMs, dest) {
			c.ExtraVMs = append(c.ExtraVMs, dest)
		}
		if vm.Parent != "" {
			if c.VMParents == nil {
				c.VMParents = map[string]string{}
			}
			c.VMParents[vmKey(dest)] = vm.Parent
		}
	})
	if err != nil {
		return 0, fmt.Sprintf("created at %s, but it could not be saved to config.json: %v", dest, err)
	}
	if out == "" {
		out = "created at " + dest
	}
	return 0, out
}

// ── Moving within the tree ──

// applyParents puts each VM in the tree folder chosen in the app (vm_parents), if any.
// The Workstation library itself is not changed.
func applyParents(vms []VM) []VM {
	parents := loadConfig().VMParents
	for i, v := range vms {
		if p, ok := parents[vmKey(v.Path)]; ok {
			vms[i].Parent = p
		}
	}
	return vms
}

// moveVM moves the VM to a library folder ("" = top level) in this app's tree.
func moveVM(vmx, folderID string) error {
	return updateConfig(func(c *Config) {
		if c.VMParents == nil {
			c.VMParents = map[string]string{}
		}
		c.VMParents[vmKey(vmx)] = folderID
	})
}

// ── Adding and removing ──

// hideVM removes the VM from the list without touching its files.
func hideVM(vmx string) error {
	return updateConfig(func(c *Config) {
		c.ExtraVMs = removePath(c.ExtraVMs, vmx)
		if !hasPath(c.HiddenVMs, vmx) {
			c.HiddenVMs = append(c.HiddenVMs, vmx)
		}
	})
}

// addVM adds a .vmx to the list (or shows it again if it was hidden).
func addVM(vmx string) error {
	if !strings.HasSuffix(strings.ToLower(vmx), ".vmx") {
		return errors.New("it is not a .vmx file")
	}
	if !fileExists(vmx) {
		return errors.New("the file does not exist")
	}
	return updateConfig(func(c *Config) {
		c.HiddenVMs = removePath(c.HiddenVMs, vmx)
		if !hasPath(c.ExtraVMs, vmx) {
			c.ExtraVMs = append(c.ExtraVMs, vmx)
		}
	})
}

// deleteVMFromDisk deletes all the files of the VM (vmrun deleteVM). It cannot be undone.
func deleteVMFromDisk(vm VM) (int, string) {
	if vm.State == StateOn {
		return 1, "stop it first"
	}
	code, out := vmrun(10*time.Minute, "deleteVM", vm.Path)
	if code != 0 {
		return code, out
	}
	updateConfig(func(c *Config) {
		c.ExtraVMs = removePath(c.ExtraVMs, vm.Path)
		c.HiddenVMs = removePath(c.HiddenVMs, vm.Path)
		delete(c.SSHUsers, vmKey(vm.Path))
		delete(c.VMParents, vmKey(vm.Path))
	})
	if out == "" {
		out = "deleted " + vm.Name
	}
	return 0, out
}
