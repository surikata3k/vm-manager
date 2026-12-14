package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
)

var trayRefreshEvery = 15 * time.Second

type trayApp struct {
	mu        sync.Mutex
	built     bool
	signature string // what the current menu was built from
	vms       []VM
	folders   map[string]Folder
	update    *Release // newer release on GitHub, if any
	ln        net.Listener
}

// runTray shows the tray icon. Binding the port makes it a single instance.
func runTray() {
	ln, err := net.Listen("tcp", trayAddr)
	if err != nil {
		return // a tray icon is already running
	}
	// The tray has no console: errors go to %APPDATA%\vm-manager\tray.log
	os.MkdirAll(filepath.Dir(configPath), 0o755)
	if f, err := os.OpenFile(filepath.Join(filepath.Dir(configPath), "tray.log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(f)
	}
	t := &trayApp{}
	systray.Run(func() { t.ready(ln) }, func() { ln.Close() })
}

func (t *trayApp) ready(ln net.Listener) {
	t.ln = ln
	systray.SetIcon(trayIcon(StateOff))
	systray.SetTitle(appTitle)
	systray.SetTooltip(appTitle)
	systray.SetOnTapped(func() { openUI() }) // left click opens the manager; right click shows the menu
	t.build(nil, nil)
	go t.serve(ln)
	go func() {
		for {
			t.refresh()
			time.Sleep(trayRefreshEvery)
		}
	}()
	go t.watchUpdates()
}

// watchUpdates looks for a new release a minute after starting and then every updateEvery.
func (t *trayApp) watchUpdates() {
	if !updatesEnabled() {
		return
	}
	time.Sleep(time.Minute)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		rel, err := checkForUpdate(ctx)
		cancel()
		if err != nil {
			log.Printf("update check: %v", err)
		} else if rel != nil {
			t.mu.Lock()
			t.update = rel
			vms, folders := t.vms, t.folders
			t.mu.Unlock()
			systray.SetTooltip(fmt.Sprintf("%s — version %s available", appTitle, rel.Version))
			t.build(vms, folders)
		}
		time.Sleep(updateEvery)
	}
}

// installUpdate replaces the .exe and starts the new tray icon in place of this one.
func (t *trayApp) installUpdate(rel Release) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	exe, err := applyUpdate(ctx, rel)
	if err != nil {
		log.Printf("update: %v", err)
		showError(appTitle, "Update failed: "+err.Error())
		return
	}
	t.ln.Close() // free the port for the new tray
	if err := startDetached(exe, "--tray"); err != nil {
		showError(appTitle, "Updated, but the new version did not start: "+err.Error())
	}
	systray.Quit()
}

// serve answers the UI: ping, refresh, quit.
func (t *trayApp) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 64)
		n, _ := conn.Read(buf)
		conn.Close()
		switch strings.TrimSpace(string(buf[:n])) {
		case "quit":
			systray.Quit()
			return
		case "refresh":
			go t.refresh()
		}
	}
}

func (t *trayApp) refresh() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("refresh: %v", r)
		}
	}()
	vms, folders := allVMsWithState(), libraryFolders()
	on, susp := 0, 0
	for _, v := range vms {
		switch v.State {
		case StateOn:
			on++
		case StateSuspended:
			susp++
		}
	}
	systray.SetIcon(trayIcon(overallState(vms)))
	systray.SetTooltip(fmt.Sprintf("%s — %d running, %d suspended", appTitle, on, susp))
	t.mu.Lock()
	t.vms, t.folders = vms, folders
	t.mu.Unlock()
	t.build(vms, folders)
}

// menuSignature changes whenever the menu has to be rebuilt.
func menuSignature(vms []VM, folders map[string]Folder) string {
	var b strings.Builder
	for _, r := range buildTree(vms, folders, nil) {
		if r.folder != nil {
			fmt.Fprintf(&b, "%s%s\n", r.prefix, r.folder.Name)
		} else {
			fmt.Fprintf(&b, "%s%s|%s|%s|%s\n", r.prefix, r.vm.Name, r.vm.Path, r.vm.State, sshUserFor(r.vm.Path))
		}
	}
	return b.String()
}

// build rebuilds the menu, but only if something changed, so an open menu is not disturbed.
// Library folders become submenus.
func (t *trayApp) build(vms []VM, folders map[string]Folder) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sig := menuSignature(vms, folders)
	if t.update != nil {
		sig += "update " + t.update.Version
	}
	if t.built && sig == t.signature {
		return
	}
	t.built, t.signature = true, sig

	systray.ResetMenu()
	if rel := t.update; rel != nil {
		r := *rel
		onClick(systray.AddMenuItem("⬆ Update to version "+r.Version, "Download, install and restart"), func() { go t.installUpdate(r) })
	}
	onClick(systray.AddMenuItem("Open manager", "Open the terminal UI"), func() { openUI() })
	systray.AddSeparator()

	if len(vms) == 0 {
		systray.AddMenuItem("(no virtual machines found)", "").Disable()
	}
	tree := newLibTree(vms, folders)
	var addLevel func(parent *systray.MenuItem, folderID string, depth int)
	addLevel = func(parent *systray.MenuItem, folderID string, depth int) {
		add := func(title, tip string) *systray.MenuItem {
			if parent == nil {
				return systray.AddMenuItem(title, tip)
			}
			return parent.AddSubMenuItem(title, tip)
		}
		for _, f := range tree.subfolders[folderID] {
			item := add("📁 "+f.Name, fmt.Sprintf("%d VMs", tree.total[f.ID]))
			if depth < 20 {
				addLevel(item, f.ID, depth+1)
			}
		}
		for _, v := range tree.vms[folderID] {
			t.addVMMenu(add(v.Name, stateLabels[v.State]), v)
		}
	}
	addLevel(nil, "", 0)

	systray.AddSeparator()
	onClick(systray.AddMenuItem("Refresh", ""), t.refresh)
	onClick(systray.AddMenuItem("Quit", "Close the tray icon"), systray.Quit)
}

// addVMMenu fills the submenu of a VM; its dot is green, orange or grey by state.
func (t *trayApp) addVMMenu(parent *systray.MenuItem, v VM) {
	on := v.State == StateOn
	parent.SetIcon(dotIcon(v.State))
	item := func(title string, enabled bool, fn func()) {
		it := parent.AddSubMenuItem(title, "")
		if !enabled {
			it.Disable()
		}
		onClick(it, fn)
	}
	item("Start", !on, t.vmAction(v, "Start", "start", v.Path, "nogui"))
	item("Stop", on, t.vmAction(v, "Stop", "stop", v.Path, "soft"))
	parent.AddSeparator()
	item(fmt.Sprintf("Connect via SSH (%s)", sshUserFor(v.Path)), on, t.sshAction(v, false))
	item("Copy SSH key", on, t.sshAction(v, true))
	parent.AddSeparator()
	item("Clone…", true, func() { openUI("--clone", v.Path) })
	item("Open in Workstation", true, t.vmAction(v, "Workstation", "start", v.Path, "gui"))
}

// onClick runs fn (in its own goroutine) each time the item is clicked.
// The channel is closed when the menu is rebuilt, which ends the goroutine.
func onClick(item *systray.MenuItem, fn func()) {
	go func() {
		for range item.ClickedCh {
			go fn()
		}
	}()
}

func (t *trayApp) vmAction(v VM, label string, args ...string) func() {
	return func() {
		if code, out := vmrun(2*time.Minute, args...); code != 0 {
			showError(appTitle, fmt.Sprintf("%s %s: %s", label, v.Name, out))
		}
		t.refresh()
	}
}

// sshAction connects (or copies the key) with the user saved for the VM.
func (t *trayApp) sshAction(v VM, copyKey bool) func() {
	return func() {
		u := sshUserFor(v.Path)
		if !userRe.MatchString(u) {
			showError(appTitle, "No valid SSH user for "+v.Name+". Set it from the manager (key h).")
			return
		}
		ip, err := guestIP(v.Path)
		if err != nil {
			showError(appTitle, "Could not get the IP of "+v.Name+": "+err.Error())
			return
		}
		if copyKey {
			err = copySSHKey(v.Name, u, ip, true)
		} else {
			err = sshConnect(v.Name, u, ip, true)
		}
		if err != nil {
			showError(appTitle, "Could not open the terminal: "+err.Error())
		}
	}
}

// openUI opens the terminal UI in a new window, with optional arguments (--clone <vmx>).
func openUI(args ...string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if err := openInNewTerminal(append([]string{exe}, args...), appTitle, true); err != nil {
		showError(appTitle, "Could not open the manager: "+err.Error())
	}
}
