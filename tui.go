package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const appTitle = "VM Manager"

var refreshEvery = 10 * time.Second

// ── Styles (the rest of the palette is in layout.go) ──

var (
	// Same colours as the tray icons.
	stateStyles = map[VMState]lipgloss.Style{
		StateOn:        lipgloss.NewStyle().Foreground(lipgloss.Color("#2EA043")),
		StateSuspended: lipgloss.NewStyle().Foreground(lipgloss.Color("#EB8C14")),
		StateOff:       lipgloss.NewStyle().Foreground(lipgloss.Color("#8A8A8A")),
	}
	stateLabels = map[VMState]string{StateOn: "● running", StateSuspended: "◐ suspended", StateOff: "○ stopped"}
)

const stateWidth = 13

// ── Messages ──

type vmsMsg struct {
	vms     []VM
	folders map[string]Folder
}

type tickMsg struct{}

type noticeMsg struct {
	text    string
	err     bool
	refresh bool // reload the list afterwards
}

// snapshotsMsg carries the snapshots of a VM, to open the clone dialog.
type snapshotsMsg struct {
	vm    VM
	snaps []string
}

type detailsMsg struct {
	key  string
	info VMInfo
	err  error
}

type detailsIPMsg struct {
	key string
	ip  string
	err error
}

// ── Model ──

type mode int

const (
	modeList mode = iota
	modePrompt
	modeClone
	modeDelete
	modeMove
	modeDetails
	modeHelp
)

type promptKind int

const (
	promptSSH promptKind = iota
	promptCopyKey
	promptAdd
)

type notice struct {
	at   time.Time
	text string
	err  bool
}

type cloneForm struct {
	vm      VM
	name    textinput.Model
	linked  bool
	snaps   []string
	snapIdx int // 0 = current state, i > 0 = snaps[i-1]
	focus   int // 0 name, 1 type, 2 source
	err     string
}

func (f cloneForm) snapshot() string {
	if f.snapIdx == 0 {
		return ""
	}
	return f.snaps[f.snapIdx-1]
}

type deleteForm struct {
	vm       VM
	fromDisk bool
	code     string // random 4-digit code to type before deleting from disk
	confirm  textinput.Model
	err      string
}

type moveForm struct {
	vm      VM
	options []moveOption
	idx     int
}

// detailsView is what the details screen shows; info and ip arrive asynchronously.
type detailsView struct {
	vm      VM
	loading bool
	info    VMInfo
	err     error
	ip      string // "" while unknown
	ipErr   error
}

// newDeleteCode returns a random 4-digit code (1000–9999).
var newDeleteCode = func() string { return strconv.Itoa(1000 + rand.IntN(9000)) }

type model struct {
	vms       []VM
	folders   map[string]Folder
	rows      []treeRow
	cursor    int
	offset    int
	collapsed map[string]bool

	mode     mode
	input    textinput.Model
	question string
	kind     promptKind
	target   VM
	clone    cloneForm
	del      deleteForm
	mv       moveForm
	det      detailsView

	newRelease *Release // newer release on GitHub, if any
	updating   bool
	restartExe string // set after an update: main runs it when the TUI closes

	preview        map[string]previewEntry // side panel summaries, by vmKey
	previewLoading map[string]bool

	notices      []notice
	width        int
	height       int
	initialClone string // --clone: open the clone dialog for this .vmx at start
}

func newTextInput(prompt string) textinput.Model {
	in := textinput.New()
	in.Prompt = prompt
	in.CharLimit = 260
	in.Width = 50
	return in
}

func newModel() model {
	return model{input: newTextInput("> "), collapsed: map[string]bool{},
		preview: map[string]previewEntry{}, previewLoading: map[string]bool{}}
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{loadVMs, tick(), checkUpdateCmd}
	if findVmrun() == "" {
		cmds = append(cmds, notify("vmrun.exe not found. Set its path in config.json.", true))
	}
	if m.initialClone != "" {
		cmds = append(cmds, cloneAtStart(m.initialClone))
	}
	return tea.Batch(cmds...)
}

// ── Commands (they run outside the UI goroutine) ──

func loadVMs() tea.Msg { return vmsMsg{vms: allVMsWithState(), folders: libraryFolders()} }

func tick() tea.Cmd {
	return tea.Tick(refreshEvery, func(time.Time) tea.Msg { return tickMsg{} })
}

func notify(text string, isErr bool) tea.Cmd {
	return func() tea.Msg { return noticeMsg{text: text, err: isErr} }
}

func vmAction(label string, timeout time.Duration, args ...string) tea.Cmd {
	return func() tea.Msg {
		code, out := vmrun(timeout, args...)
		if out == "" {
			out = map[bool]string{true: "done", false: "error"}[code == 0]
		}
		traySend("refresh")
		return noticeMsg{text: label + ": " + out, err: code != 0, refresh: true}
	}
}

func fetchSnapshots(vm VM) tea.Cmd {
	return func() tea.Msg { return snapshotsMsg{vm: vm, snaps: listSnapshots(vm.Path)} }
}

func loadDetails(vm VM) tea.Cmd {
	return func() tea.Msg {
		info, err := vmInfo(vm.Path)
		return detailsMsg{key: vmKey(vm.Path), info: info, err: err}
	}
}

func detailsIP(vm VM) tea.Cmd {
	return func() tea.Msg {
		ip, err := guestIP(vm.Path)
		return detailsIPMsg{key: vmKey(vm.Path), ip: ip, err: err}
	}
}

func cloneAtStart(vmx string) tea.Cmd {
	return func() tea.Msg {
		for _, v := range allVMsWithState() {
			if vmKey(v.Path) == vmKey(vmx) {
				return snapshotsMsg{vm: v, snaps: listSnapshots(v.Path)}
			}
		}
		return noticeMsg{text: "Virtual machine not found: " + vmx, err: true}
	}
}

func cloneCmd(vm VM, name string, linked bool, snapshot string) tea.Cmd {
	return func() tea.Msg {
		code, out := cloneVM(vm, name, linked, snapshot)
		traySend("refresh")
		return noticeMsg{text: "Clone: " + out, err: code != 0, refresh: true}
	}
}

func hideCmd(vm VM) tea.Cmd {
	return func() tea.Msg {
		if err := hideVM(vm.Path); err != nil {
			return noticeMsg{text: "Could not remove " + vm.Name + ": " + err.Error(), err: true}
		}
		traySend("refresh")
		return noticeMsg{text: vm.Name + " removed from the list (its files are kept; add it back with a)", refresh: true}
	}
}

func deleteCmd(vm VM) tea.Cmd {
	return func() tea.Msg {
		code, out := deleteVMFromDisk(vm)
		traySend("refresh")
		return noticeMsg{text: "Delete: " + out, err: code != 0, refresh: true}
	}
}

func moveCmd(vm VM, opt moveOption) tea.Cmd {
	return func() tea.Msg {
		if err := moveVM(vm.Path, opt.id); err != nil {
			return noticeMsg{text: "Could not move " + vm.Name + ": " + err.Error(), err: true}
		}
		traySend("refresh")
		return noticeMsg{text: "Moved " + vm.Name + " to " + strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(opt.label), "▸")), refresh: true}
	}
}

func ipCmd(vm VM) tea.Cmd {
	return func() tea.Msg {
		ip, err := guestIP(vm.Path)
		if err != nil {
			return noticeMsg{text: "IP of " + vm.Name + ": " + err.Error(), err: true}
		}
		return noticeMsg{text: "IP of " + vm.Name + ": " + ip}
	}
}

func sshCmd(vm VM, u string, copyKey bool) tea.Cmd {
	return func() tea.Msg {
		ip, err := guestIP(vm.Path)
		if err != nil {
			return noticeMsg{text: "Could not get the IP: " + err.Error(), err: true}
		}
		if copyKey {
			err = copySSHKey(vm.Name, u, ip, false)
		} else {
			err = sshConnect(vm.Name, u, ip, false)
		}
		if err != nil {
			return noticeMsg{text: "Could not open the terminal: " + err.Error(), err: true}
		}
		return noticeMsg{text: fmt.Sprintf("Opened %s@%s in a new tab", u, ip)}
	}
}

// ── Update ──

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	return next.(model).withPreview(cmd)
}

func (m model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case previewMsg:
		msg.entry.at = time.Now()
		m.preview[msg.key] = msg.entry
		delete(m.previewLoading, msg.key)
		return m, nil

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.scroll()
		return m, nil

	case vmsMsg:
		m.vms, m.folders = msg.vms, msg.folders
		m.rebuild()
		return m, nil

	case tickMsg:
		return m, tea.Batch(loadVMs, tick())

	case updateAvailableMsg:
		m.newRelease = &msg.rel
		m.addNotice(fmt.Sprintf("Version %s is available (you have %s). Press U to update.", msg.rel.Version, version), false)
		return m, nil

	case updateDoneMsg:
		m.updating = false
		if msg.err != nil {
			m.addNotice("Update failed: "+msg.err.Error(), true)
			return m, nil
		}
		m.restartExe = msg.exe
		return m, tea.Quit

	case noticeMsg:
		m.addNotice(msg.text, msg.err)
		if msg.refresh {
			return m, loadVMs
		}
		return m, nil

	case snapshotsMsg:
		return m.onSnapshots(msg)

	case detailsMsg:
		if msg.key == vmKey(m.det.vm.Path) {
			m.det.loading, m.det.info, m.det.err = false, msg.info, msg.err
		}
		return m, nil

	case detailsIPMsg:
		if msg.key == vmKey(m.det.vm.Path) {
			m.det.ip, m.det.ipErr = msg.ip, msg.err
		}
		return m, nil

	case tea.KeyMsg:
		switch m.mode {
		case modePrompt:
			return m.updatePrompt(msg)
		case modeClone:
			return m.updateClone(msg)
		case modeDelete:
			return m.updateDelete(msg)
		case modeMove:
			return m.updateMove(msg)
		case modeHelp:
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			m.mode = modeList
			return m, nil
		case modeDetails:
			switch msg.String() {
			case "esc", "enter", "backspace", "q":
				m.mode = modeList
			case "ctrl+c":
				return m, tea.Quit
			}
			return m, nil
		default:
			return m.updateList(msg)
		}
	}
	// Anything else (cursor blink…) goes to the text field that is open.
	var cmd tea.Cmd
	switch m.mode {
	case modePrompt:
		m.input, cmd = m.input.Update(msg)
	case modeClone:
		m.clone.name, cmd = m.clone.name.Update(msg)
	case modeDelete:
		m.del.confirm, cmd = m.del.confirm.Update(msg)
	}
	return m, cmd
}

func (m *model) addNotice(text string, isErr bool) {
	m.notices = append(m.notices, notice{at: time.Now(), text: text, err: isErr})
	if len(m.notices) > 4 {
		m.notices = m.notices[len(m.notices)-4:]
	}
}

// rebuild recomputes the tree rows, keeping the cursor on the same item.
func (m *model) rebuild() {
	key := ""
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		key = m.rows[m.cursor].key()
	}
	m.rows = buildTree(m.vms, m.folders, m.collapsed)
	m.cursor = min(m.cursor, len(m.rows)-1)
	for i, r := range m.rows {
		if r.key() == key {
			m.cursor = i
			break
		}
	}
	m.cursor = max(m.cursor, 0)
	m.scroll()
}

// scroll keeps the cursor inside the visible part of the list.
func (m *model) scroll() {
	h := m.listHeight()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+h {
		m.offset = m.cursor - h + 1
	}
	m.offset = max(0, min(m.offset, len(m.rows)-h))
}

func (m *model) move(delta int) {
	if len(m.rows) == 0 {
		return
	}
	m.cursor = max(0, min(len(m.rows)-1, m.cursor+delta))
	m.scroll()
}

func (m model) current() (treeRow, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return treeRow{}, false
	}
	return m.rows[m.cursor], true
}

func (m model) selected() (VM, bool) {
	if r, ok := m.current(); ok && r.vm != nil {
		return *r.vm, true
	}
	return VM{}, false
}

func (m *model) setFolder(id string, collapse bool) {
	m.collapsed[id] = collapse
	m.rebuild()
}

// parentRow is the row of the folder that contains the current row.
func (m model) parentRow() int {
	r, ok := m.current()
	if !ok {
		return -1
	}
	parent := ""
	if r.vm != nil {
		parent = r.vm.Parent
	} else {
		parent = r.folder.Parent
	}
	for i := m.cursor - 1; i >= 0; i-- {
		if f := m.rows[i].folder; f != nil && f.ID == parent {
			return i
		}
	}
	return -1
}

func (m model) updateList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch k {
	case "q":
		traySend("quit")
		return m, tea.Quit
	case "ctrl+c":
		return m, tea.Quit
	case "m":
		ensureTray()
		return m, tea.Quit
	case "u", "f5":
		clear(m.preview)
		return m, loadVMs
	case "U":
		if m.newRelease == nil || m.updating {
			return m, notify("No update available.", false)
		}
		m.updating = true
		m.addNotice(fmt.Sprintf("Downloading version %s…", m.newRelease.Version), false)
		return m, runUpdate(*m.newRelease)
	case "?":
		m.mode = modeHelp
		return m, nil
	case "up":
		m.move(-1)
		return m, nil
	case "down":
		m.move(1)
		return m, nil
	case "pgup":
		m.move(-m.listHeight())
		return m, nil
	case "pgdown":
		m.move(m.listHeight())
		return m, nil
	case "home":
		m.move(-len(m.rows))
		return m, nil
	case "end":
		m.move(len(m.rows))
		return m, nil
	case "a":
		hidden := loadConfig().HiddenVMs
		q := "Path of the .vmx file to add:"
		value := ""
		if len(hidden) > 0 {
			names := make([]string, len(hidden))
			for i, p := range hidden {
				names[i] = stem(p)
			}
			q += "\nRemoved from the list: " + strings.Join(names, ", ")
			value = hidden[0]
		}
		return m.openPrompt(promptAdd, VM{}, q, value)
	}

	// Folders: fold and unfold.
	if r, ok := m.current(); ok && r.folder != nil {
		switch k {
		case "enter", " ":
			m.setFolder(r.folder.ID, !r.collapsed)
			return m, nil
		case "right":
			m.setFolder(r.folder.ID, false)
			return m, nil
		case "left":
			if !r.collapsed {
				m.setFolder(r.folder.ID, true)
				return m, nil
			}
		}
	}
	if k == "left" {
		if i := m.parentRow(); i >= 0 {
			m.cursor = i
			m.scroll()
		}
		return m, nil
	}

	if k == "enter" || k == " " {
		if vm, ok := m.selected(); ok {
			m.det = detailsView{vm: vm, loading: true}
			m.mode = modeDetails
			cmds := []tea.Cmd{loadDetails(vm)}
			if vm.State == StateOn {
				cmds = append(cmds, detailsIP(vm))
			}
			return m, tea.Batch(cmds...)
		}
		return m, nil
	}

	if len(k) != 1 || !strings.Contains("strlfdihko", k) {
		return m, nil
	}
	vm, ok := m.selected()
	if !ok {
		m.addNotice("Select a virtual machine (not a folder)", true)
		return m, nil
	}
	switch k {
	case "s":
		m.addNotice("Starting "+vm.Name+"…", false)
		return m, vmAction("Start", 2*time.Minute, "start", vm.Path, "nogui")
	case "t":
		m.addNotice("Stopping "+vm.Name+"…", false)
		return m, vmAction("Stop", 2*time.Minute, "stop", vm.Path, "soft")
	case "r":
		return m, vmAction("Reset", 2*time.Minute, "reset", vm.Path, "soft")
	case "o":
		return m, vmAction("Open in Workstation", 2*time.Minute, "start", vm.Path, "gui")
	case "l":
		return m, fetchSnapshots(vm)
	case "f":
		opts := folderOptions(m.folders)
		m.mv = moveForm{vm: vm, options: opts}
		for i, o := range opts {
			if o.id == vm.Parent {
				m.mv.idx = i
			}
		}
		m.mode = modeMove
		return m, nil
	case "d":
		m.del = deleteForm{vm: vm, code: newDeleteCode(), confirm: newTextInput("> ")}
		m.del.confirm.CharLimit = 4
		m.mode = modeDelete
		return m, m.del.confirm.Focus()
	case "i":
		m.addNotice("Getting the IP… (needs VMware Tools)", false)
		return m, ipCmd(vm)
	case "h":
		return m.openPrompt(promptSSH, vm, "SSH user for "+vm.Name+":", sshUserFor(vm.Path))
	case "k":
		return m.openPrompt(promptCopyKey, vm, "User on "+vm.Name+" to copy your SSH key to:", sshUserFor(vm.Path))
	}
	return m, nil
}

// onSnapshots opens the clone dialog (a clone can be made from a snapshot).
func (m model) onSnapshots(msg snapshotsMsg) (tea.Model, tea.Cmd) {
	name := newTextInput("")
	name.CharLimit = 80
	name.SetValue(msg.vm.Name + " - clone")
	m.clone = cloneForm{vm: msg.vm, name: name, snaps: msg.snaps}
	m.mode = modeClone
	return m, m.clone.name.Focus()
}

// ── Prompt dialog ──

func (m model) openPrompt(kind promptKind, vm VM, question, value string) (tea.Model, tea.Cmd) {
	m.mode, m.kind, m.target, m.question = modePrompt, kind, vm, question
	m.input.SetValue(value)
	m.input.CursorEnd()
	return m, m.input.Focus()
}

func (m model) updatePrompt(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = modeList
		m.input.Blur()
		return m, nil
	case "enter":
		value := strings.TrimSpace(m.input.Value())
		m.mode = modeList
		m.input.Blur()
		if value == "" {
			return m, nil
		}
		return m.submitPrompt(value)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m model) submitPrompt(value string) (tea.Model, tea.Cmd) {
	vm := m.target
	switch m.kind {
	case promptSSH, promptCopyKey:
		if !userRe.MatchString(value) {
			m.addNotice("Invalid user name", true)
			return m, nil
		}
		if err := setSSHUser(vm.Path, value); err != nil {
			m.addNotice("Could not save the user: "+err.Error(), true)
		}
		m.addNotice("Getting the IP…", false)
		return m, sshCmd(vm, value, m.kind == promptCopyKey)
	case promptAdd:
		path := strings.Trim(value, `"`) // "Copy as path" in Explorer adds quotes
		if err := addVM(path); err != nil {
			m.addNotice("Could not add "+path+": "+err.Error(), true)
			return m, nil
		}
		traySend("refresh")
		m.addNotice("Added "+stem(path), false)
		return m, loadVMs
	}
	return m, nil
}

// ── Clone dialog ──

func (m model) updateClone(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := &m.clone
	switch msg.String() {
	case "esc":
		m.mode = modeList
		return m, nil
	case "tab", "down":
		f.focus = (f.focus + 1) % 3
	case "shift+tab", "up":
		f.focus = (f.focus + 2) % 3
	case "enter":
		name := strings.TrimSpace(f.name.Value())
		switch {
		case !validCloneName(name):
			f.err = `The name cannot be empty or contain < > : " / \ | ? *`
		case f.linked && f.snapshot() == "":
			f.err = "A linked clone must be made from a snapshot"
		default:
			m.mode = modeList
			m.addNotice("Cloning "+f.vm.Name+"… (this can take a few minutes)", false)
			return m, cloneCmd(f.vm, name, f.linked, f.snapshot())
		}
		return m, nil
	case "left", "right", " ":
		if f.focus == 1 {
			f.linked = !f.linked
			return m, nil
		}
		if f.focus == 2 {
			n := len(f.snaps) + 1
			if msg.String() == "left" {
				f.snapIdx = (f.snapIdx + n - 1) % n
			} else {
				f.snapIdx = (f.snapIdx + 1) % n
			}
			return m, nil
		}
	}
	if f.focus == 0 {
		f.name.Focus()
		var cmd tea.Cmd
		f.name, cmd = f.name.Update(msg)
		return m, cmd
	}
	f.name.Blur()
	return m, nil
}

// ── Delete dialog ──

func (m model) updateDelete(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := &m.del
	switch msg.String() {
	case "esc":
		m.mode = modeList
		return m, nil
	case "tab", "shift+tab", "up", "down":
		f.fromDisk = !f.fromDisk
		f.err = ""
		return m, nil
	case "enter":
		if !f.fromDisk {
			m.mode = modeList
			return m, hideCmd(f.vm)
		}
		switch {
		case f.vm.State == StateOn:
			f.err = "Stop the virtual machine first"
		case strings.TrimSpace(f.confirm.Value()) != f.code:
			f.err = "The code does not match"
			f.confirm.SetValue("")
		default:
			m.mode = modeList
			m.addNotice("Deleting "+f.vm.Name+" from disk…", false)
			return m, deleteCmd(f.vm)
		}
		return m, nil
	}
	var cmd tea.Cmd
	f.confirm, cmd = f.confirm.Update(msg)
	return m, cmd
}

// ── Move dialog ──

func (m model) updateMove(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := &m.mv
	switch msg.String() {
	case "esc":
		m.mode = modeList
	case "up":
		f.idx = max(0, f.idx-1)
	case "down":
		f.idx = min(len(f.options)-1, f.idx+1)
	case "home":
		f.idx = 0
	case "end":
		f.idx = len(f.options) - 1
	case "enter":
		m.mode = modeList
		opt := f.options[f.idx]
		if opt.id == f.vm.Parent {
			return m, nil
		}
		// Make sure the destination is visible and the cursor follows the VM.
		seen := map[string]bool{}
		for id := opt.id; id != "" && !seen[id]; id = m.folders[id].Parent {
			seen[id] = true
			m.collapsed[id] = false
		}
		return m, moveCmd(f.vm, opt)
	}
	return m, nil
}

func (m model) moveView() string {
	f := m.mv
	lines := []string{lipgloss.NewStyle().Bold(true).Render("Move " + f.vm.Name + " to:"), ""}
	// Show a window of options around the selected one.
	h := max(5, m.listHeight()-4)
	start := max(0, min(f.idx-h/2, len(f.options)-h))
	end := min(len(f.options), start+h)
	for i := start; i < end; i++ {
		o := f.options[i]
		current := ""
		if o.id == f.vm.Parent {
			current = mutedStyle.Render("  (current)")
		}
		if i == f.idx {
			lines = append(lines, focusStyle.Render("› "+o.label)+current)
		} else {
			lines = append(lines, "  "+o.label+current)
		}
	}
	lines = append(lines, "", mutedStyle.Render("Only this app's tree changes, not the Workstation library."),
		"", mutedStyle.Render("↑↓ choose · enter move · esc cancel"))
	return boxStyle.Render(strings.Join(lines, "\n"))
}

// ── View ──

func (m model) View() string {
	header := m.headerView(m.totalWidth())
	switch m.mode {
	case modePrompt:
		box := boxStyle.Render(m.question + "\n\n" + m.input.View() + "\n\n" +
			mutedStyle.Render("enter accept · esc cancel"))
		return header + "\n" + m.center(box)
	case modeClone:
		return header + "\n" + m.center(m.cloneView())
	case modeDelete:
		return header + "\n" + m.center(m.deleteView())
	case modeMove:
		return header + "\n" + m.center(m.moveView())
	case modeDetails:
		return header + "\n" + m.center(m.detailsView())
	case modeHelp:
		return header + "\n" + m.center(m.helpView())
	}

	return m.mainView()
}

func (r treeRow) label() string {
	if r.folder != nil {
		arrow := "▾ "
		if r.collapsed {
			arrow = "▸ "
		}
		return r.prefix + arrow + r.folder.Name
	}
	return r.prefix + r.vm.Name
}

func (r treeRow) stateText() string {
	if r.folder == nil {
		return stateLabels[r.vm.State]
	}
	if r.running > 0 {
		return fmt.Sprintf("%d/%d running", r.running, r.total)
	}
	return fmt.Sprintf("%d VMs", r.total)
}

func (m model) cloneView() string {
	f := m.clone
	label := func(i int, s string) string {
		if f.focus == i {
			return focusStyle.Render("› " + s)
		}
		return "  " + s
	}
	choice := func(i int, s string) string {
		if f.focus == i {
			return focusStyle.Render("◀ " + s + " ▶")
		}
		return "  " + s
	}
	kind := "Full (independent copy)"
	if f.linked {
		kind = "Linked (small, depends on the original)"
	}
	source := "Current state"
	if s := f.snapshot(); s != "" {
		source = "Snapshot: " + s
	}
	lines := []string{
		lipgloss.NewStyle().Bold(true).Render("Clone " + f.vm.Name),
		"",
		label(0, "Name:"),
		"  " + f.name.View(),
		"",
		label(1, "Type:"),
		choice(1, kind),
		"",
		label(2, "From:"),
		choice(2, source),
	}
	if f.err != "" {
		lines = append(lines, "", errStyle.Render(f.err))
	}
	lines = append(lines, "", mutedStyle.Render("tab/↑↓ move · ←→ change · enter clone · esc cancel"))
	return boxStyle.Render(strings.Join(lines, "\n"))
}

func (m model) deleteView() string {
	f := m.del
	option := func(on bool, title, detail string) string {
		if on {
			return focusStyle.Render("› "+title) + "  " + mutedStyle.Render(detail)
		}
		return "  " + title + "  " + mutedStyle.Render(detail)
	}
	lines := []string{
		lipgloss.NewStyle().Bold(true).Render("Delete " + f.vm.Name),
		"",
		option(!f.fromDisk, "Remove from the list", "files are kept; add it back with a"),
		option(f.fromDisk, "Delete from disk", "deletes all its files; cannot be undone"),
	}
	if f.fromDisk {
		lines = append(lines, "",
			errStyle.Render("All the files of "+f.vm.Name+" will be deleted."),
			errStyle.Render("Linked clones made from it will stop working."),
			"", "Type this code to confirm: "+lipgloss.NewStyle().Bold(true).Render(f.code), f.confirm.View())
	}
	if f.err != "" {
		lines = append(lines, "", errStyle.Render(f.err))
	}
	lines = append(lines, "", mutedStyle.Render("↑↓ choose · enter confirm · esc cancel"))
	return boxStyle.Render(strings.Join(lines, "\n"))
}

// folderPath is "Linux / Servers" for a VM in a nested folder, "(top level)" otherwise.
func (m model) folderPath(id string) string {
	var parts []string
	seen := map[string]bool{}
	for id != "" && !seen[id] {
		f, ok := m.folders[id]
		if !ok {
			break
		}
		seen[id] = true
		parts = append([]string{f.Name}, parts...)
		id = f.Parent
	}
	if len(parts) == 0 {
		return "(top level)"
	}
	return strings.Join(parts, " / ")
}

func (m model) detailsView() string {
	d := m.det
	labelStyle := lipgloss.NewStyle().Bold(true).Width(13)
	var lines []string
	row := func(label string, values ...string) {
		for i, v := range values {
			if i > 0 {
				label = ""
			}
			lines = append(lines, labelStyle.Render(label)+v)
		}
	}
	lines = append(lines, lipgloss.NewStyle().Bold(true).Render(d.vm.Name)+"   "+
		stateStyles[d.vm.State].Render(stateLabels[d.vm.State]), "")
	row("Path", d.vm.Path)
	row("Folder", m.folderPath(d.vm.Parent))

	switch {
	case d.loading:
		lines = append(lines, "", mutedStyle.Render("Reading the .vmx file…"))
	case d.err != nil:
		lines = append(lines, "", errStyle.Render("Could not read the .vmx file: "+d.err.Error()))
	default:
		i := d.info
		row("Guest OS", firstNonEmpty(i.GuestOS, "unknown"))
		row("CPU", i.cpuText())
		row("Memory", i.memoryText())
		hw := i.Firmware
		if i.HWVersion != "" {
			hw += " · hardware version " + i.HWVersion
		}
		row("Firmware", hw)

		var disks []string
		for _, dk := range i.Disks {
			s := fmt.Sprintf("%-8s %s", dk.Slot, filepath.Base(dk.File))
			if dk.Capacity > 0 {
				s += "  " + humanBytes(dk.Capacity)
				if dk.Used > 0 {
					s += " (" + humanBytes(dk.Used) + " used)"
				}
			}
			if dk.LinkedTo != "" {
				s += mutedStyle.Render(" · linked clone of " + filepath.Base(filepath.Dir(dk.LinkedTo)))
			}
			disks = append(disks, s)
		}
		if len(disks) == 0 {
			disks = []string{mutedStyle.Render("none")}
		}
		row("Disks", disks...)

		if len(i.CDROMs) > 0 {
			var cds []string
			for _, cd := range i.CDROMs {
				file := "host drive"
				if cd.File != "" {
					file = filepath.Base(cd.File)
				}
				cds = append(cds, fmt.Sprintf("%-8s %s", cd.Slot, file))
			}
			row("CD/DVD", cds...)
		}

		var nets []string
		for _, n := range i.Networks {
			parts := []string{n.Type, n.Device}
			if n.MAC != "" {
				parts = append(parts, n.MAC)
			}
			if !n.Connected {
				parts = append(parts, "not connected at power on")
			}
			nets = append(nets, fmt.Sprintf("%-10s %s", n.Name, strings.Join(parts, " · ")))
		}
		if len(nets) == 0 {
			nets = []string{mutedStyle.Render("none")}
		}
		row("Networks", nets...)

		var other []string
		if i.USB {
			other = append(other, "USB")
		}
		if i.Sound {
			other = append(other, "sound card")
		}
		if len(other) > 0 {
			row("Other", strings.Join(other, ", "))
		}
		row("Size on disk", humanBytes(i.SizeOnDisk))
	}

	ip := mutedStyle.Render("— (only while it is running)")
	if d.vm.State == StateOn {
		switch {
		case d.ip != "":
			ip = d.ip
		case d.ipErr != nil:
			ip = errStyle.Render("unknown: " + d.ipErr.Error())
		default:
			ip = mutedStyle.Render("getting… (needs VMware Tools)")
		}
	}
	row("IP", ip)
	row("SSH user", sshUserFor(d.vm.Path))

	lines = append(lines, "", mutedStyle.Render("esc / enter back"))
	return boxStyle.Render(strings.Join(lines, "\n"))
}

func (m model) center(s string) string {
	if m.width <= 0 || m.height <= 0 {
		return s
	}
	return lipgloss.Place(m.width, m.height-1, lipgloss.Center, lipgloss.Center, s)
}

// runTUI runs the UI; after an update it returns the path of the new .exe to start.
func runTUI(initialClone string) (string, error) {
	m := newModel()
	m.initialClone = initialClone
	final, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
	if fm, ok := final.(model); ok && err == nil {
		return fm.restartExe, nil
	}
	return "", err
}

// ── Updates ──

type updateAvailableMsg struct{ rel Release }

type updateDoneMsg struct {
	exe string
	err error
}

func checkUpdateCmd() tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rel, err := checkForUpdate(ctx)
	if err != nil || rel == nil {
		return nil // no network, rate limit…: try again next start
	}
	return updateAvailableMsg{rel: *rel}
}

func runUpdate(rel Release) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		exe, err := applyUpdate(ctx, rel)
		if err == nil {
			stopTray() // the new version starts its own tray
		}
		return updateDoneMsg{exe: exe, err: err}
	}
}
