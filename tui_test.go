package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	tea "github.com/charmbracelet/bubbletea"
)

// run executes cmd and feeds its messages back into the model, like Bubble Tea does.
// Commands that do not finish quickly (ticks, cursor blink) are dropped.
func run(m tea.Model, cmd tea.Cmd) tea.Model {
	if cmd == nil {
		return m
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	select {
	case msg := <-ch:
		switch msg := msg.(type) {
		case nil, tea.QuitMsg:
			return m
		case tea.BatchMsg:
			for _, c := range msg {
				m = run(m, c)
			}
			return m
		default:
			next, c := m.Update(msg)
			return run(next, c)
		}
	case <-time.After(300 * time.Millisecond):
		return m
	}
}

func keyMsg(k string) tea.KeyMsg {
	types := map[string]tea.KeyType{
		"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab,
		"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
	}
	if t, ok := types[k]; ok {
		return tea.KeyMsg{Type: t}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

func press(m tea.Model, keys ...string) tea.Model {
	for _, k := range keys {
		next, cmd := m.Update(keyMsg(k))
		m = run(next, cmd)
	}
	return m
}

func typeText(m tea.Model, text string) tea.Model {
	mm := m.(model)
	mm.input.SetValue("")
	return press(mm, append(strings.Split(text, ""), "enter")...)
}

func start(t *testing.T) (*fakes, tea.Model) {
	f := setup(t)
	var m tea.Model = newModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = run(m, m.Init())
	return f, m
}

func TestListShowsVMs(t *testing.T) {
	_, m := start(t)
	if n := len(m.(model).rows); n != 2 {
		t.Fatalf("%d rows", n)
	}
	view := m.View()
	for _, s := range []string{"VM Manager", "Debian", "○ stopped", "● running", "all keys", "1 running", "1 stopped"} {
		if !strings.Contains(view, s) {
			t.Errorf("the view does not show %q", s)
		}
	}
}

func TestStartCallsVmrun(t *testing.T) {
	f, m := start(t)
	m = press(m, "down", "s")
	got := f.vmrunCalls("start")
	if len(got) != 1 || got[0][1] != `C:\VMs\Ubuntu\Ubuntu.vmx` || got[0][2] != "nogui" {
		t.Fatalf("vmrun start = %v", got)
	}
	if !contains(f.tray, "refresh") {
		t.Fatal("the tray should be told to refresh")
	}
}

func TestSuspendSnapshotRevertAreGone(t *testing.T) {
	f, m := start(t)
	m = press(m, "down", "p", "n", "v")
	if m.(model).mode != modeList {
		t.Fatal("no dialog should open")
	}
	for _, c := range []string{"suspend", "snapshot", "revertToSnapshot"} {
		if len(f.vmrunCalls(c)) != 0 {
			t.Fatalf("vmrun %s should not be called", c)
		}
	}
	view := m.View()
	for _, s := range []string{"suspend", "snapshot", "revert"} {
		if strings.Contains(view, s) {
			t.Errorf("the help still shows %q", s)
		}
	}
}

func TestListHasNoPathColumn(t *testing.T) {
	_, m := start(t)
	view := m.View()
	if strings.Contains(view, `C:\VMs`) {
		t.Fatalf("the list should not show paths:\n%s", view)
	}
}

func TestCloneDialog(t *testing.T) {
	f, m := start(t)
	m = press(m, "l")
	mm := m.(model)
	if mm.mode != modeClone || len(mm.clone.snaps) != 2 || mm.clone.name.Value() != "Debian - clone" {
		t.Fatalf("clone dialog not open: %+v", mm.clone)
	}
	if !strings.Contains(m.View(), "Clone Debian") {
		t.Fatal(m.View())
	}

	// Linked from the current state is not allowed.
	m = press(m, "tab", "right", "enter")
	if m.(model).clone.err == "" || len(f.vmrunCalls("clone")) != 0 {
		t.Fatal("a linked clone without a snapshot should be refused")
	}

	// Linked from the first snapshot.
	m = press(m, "tab", "right", "enter")
	got := f.vmrunCalls("clone")
	if len(got) != 1 || got[0][3] != "linked" || got[0][5] != "-snapshot=base" || !strings.HasSuffix(got[0][2], `Debian - clone\Debian - clone.vmx`) {
		t.Fatalf("vmrun clone = %v", got)
	}
	if m.(model).mode != modeList {
		t.Fatal("the dialog should close")
	}
}

func TestSSHSavesUserPerVM(t *testing.T) {
	f, m := start(t)
	m = press(m, "down", "h")
	m = typeText(m, "admin")
	if got := sshUserFor(`C:\VMs\Ubuntu\Ubuntu.vmx`); got != "admin" {
		t.Fatalf("saved user = %q", got)
	}
	if got := strings.Join(f.lastTerminal(t), " "); got != "ssh admin@192.168.1.50" {
		t.Fatalf("terminal = %q", got)
	}
	// Next time the saved user is offered.
	m = press(m, "h")
	if v := m.(model).input.Value(); v != "admin" {
		t.Fatalf("offered %q", v)
	}
}

func TestCopyKeyOpensPowerShell(t *testing.T) {
	f, m := start(t)
	m = press(m, "k")
	m = typeText(m, "root")
	args := f.lastTerminal(t)
	if len(args) != 4 || args[0] != "powershell" || args[2] != "-EncodedCommand" {
		t.Fatalf("terminal = %v", args)
	}
	raw, _ := base64.StdEncoding.DecodeString(args[3])
	codes := make([]uint16, len(raw)/2)
	binary.Read(bytes.NewReader(raw), binary.LittleEndian, codes)
	if !strings.Contains(string(utf16.Decode(codes)), "| ssh root@192.168.1.50 ") {
		t.Fatal("the script does not copy the key to root@192.168.1.50")
	}
}

func TestInvalidSSHUserIsRejected(t *testing.T) {
	f, m := start(t)
	m = press(m, "h")
	m = typeText(m, "bad;user")
	if len(f.terminals) != 0 || !strings.Contains(m.View(), "Invalid user name") {
		t.Fatal("an invalid user should be refused")
	}
}

func TestQuitAndMinimize(t *testing.T) {
	f, m := start(t)
	press(m, "m")
	if !f.ensured || contains(f.tray, "quit") {
		t.Fatal("m should keep the tray running")
	}
	press(m, "q")
	if !contains(f.tray, "quit") {
		t.Fatal("q should close the tray too")
	}
}
