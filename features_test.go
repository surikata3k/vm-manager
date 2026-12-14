package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// The real function, captured before setup() replaces it.
var realAllVMsWithState = allVMsWithState

func labels(rows []treeRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.label()
	}
	return out
}

// ── Library folders ──

func TestParseInventoryFolders(t *testing.T) {
	f := setup(t)
	a := filepath.Join(f.dir, "VMs", "A", "A.vmx")
	writeFile(t, a, "")
	writeFile(t, inventoryPath, strings.Join([]string{
		`.encoding = "UTF-8"`,
		`vmlist1.config = "folder1"`,
		`vmlist1.Type = "2"`,
		`vmlist1.DisplayName = "Linux"`,
		`vmlist1.ParentID = "0"`,
		`vmlist1.ItemID = "1"`,
		`vmlist1.UUID = "folder:52 cc"`,
		`vmlist2.config = "folder2"`,
		`vmlist2.Type = "2"`,
		`vmlist2.DisplayName = "Servers"`,
		`vmlist2.ParentID = "1"`,
		`vmlist2.ItemID = "2"`,
		`vmlist3.config = "` + a + `"`,
		`vmlist3.DisplayName = "Alpha"`,
		`vmlist3.ParentID = "2"`,
		`vmlist3.ItemID = "3"`,
		`vmlist4.config = ""`,
	}, "\r\n"))
	vms, folders := parseInventory()
	if len(vms) != 1 || vms[0].Name != "Alpha" || vms[0].Parent != "2" {
		t.Fatalf("vms = %+v", vms)
	}
	if folders["1"].Name != "Linux" || folders["1"].Parent != "" || folders["2"].Parent != "1" {
		t.Fatalf("folders = %+v", folders)
	}
}

func treeFixture() ([]VM, map[string]Folder) {
	folders := map[string]Folder{
		"1": {ID: "1", Name: "Linux"},
		"2": {ID: "2", Parent: "1", Name: "Servers"},
		"3": {ID: "3", Name: "Empty"},
	}
	vms := []VM{
		{Name: "Alpha", Path: `C:\VMs\A.vmx`, Parent: "2", State: StateOn},
		{Name: "Beta", Path: `C:\VMs\B.vmx`, Parent: "1", State: StateOff},
		{Name: "Gamma", Path: `C:\VMs\C.vmx`, State: StateSuspended},
		{Name: "Delta", Path: `C:\VMs\D.vmx`, Parent: "99", State: StateOff}, // folder that no longer exists
	}
	return vms, folders
}

func TestBuildTree(t *testing.T) {
	vms, folders := treeFixture()
	got := labels(buildTree(vms, folders, nil))
	want := []string{"▾ Linux", "├─ ▾ Servers", "│  └─ Alpha", "└─ Beta", "Delta", "Gamma"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("tree:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	rows := buildTree(vms, folders, nil)
	if rows[0].total != 2 || rows[0].running != 1 || rows[0].stateText() != "1/2 running" {
		t.Fatalf("Linux counts: %+v", rows[0])
	}

	got = labels(buildTree(vms, folders, map[string]bool{"1": true}))
	if strings.Join(got, "|") != "▸ Linux|Delta|Gamma" {
		t.Fatalf("collapsed: %v", got)
	}
}

func TestBuildTreeSurvivesFolderLoops(t *testing.T) {
	folders := map[string]Folder{"1": {ID: "1", Parent: "2", Name: "A"}, "2": {ID: "2", Parent: "1", Name: "B"}}
	rows := buildTree([]VM{{Name: "X", Path: `C:\x.vmx`, Parent: "1"}}, folders, nil)
	if !strings.Contains(strings.Join(labels(rows), "|"), "X") {
		t.Fatalf("the VM must still be shown: %v", labels(rows))
	}
}

func TestTUIFoldsFolders(t *testing.T) {
	f := setup(t)
	f.vms, f.folders = treeFixture()
	var m tea.Model = newModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = run(m, m.Init())
	if n := len(m.(model).rows); n != 6 {
		t.Fatalf("%d rows", n)
	}
	m = press(m, "enter") // cursor on "Linux"
	if got := labels(m.(model).rows); strings.Join(got, "|") != "▸ Linux|Delta|Gamma" {
		t.Fatalf("after enter: %v", got)
	}
	m = press(m, "right", "down", "down", "left") // expand, go to Alpha, back to its folder
	if r, _ := m.(model).current(); r.folder == nil || r.folder.Name != "Servers" {
		t.Fatalf("left should go to the parent folder, got %+v", r)
	}
	m = press(m, "s")
	if len(f.vmrunCalls("start")) != 0 || !strings.Contains(m.View(), "not a folder") {
		t.Fatal("actions on a folder should be refused")
	}
	// The cursor stays on the same item after a refresh.
	m = press(m, "down")
	m = run(m, loadVMs)
	if vm, ok := m.(model).selected(); !ok || vm.Name != "Alpha" {
		t.Fatalf("cursor moved to %+v", vm)
	}
}

// ── Colours and name width ──

func TestRowsAreColouredByState(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(termenv.Ascii)
	_, m := start(t)
	for _, line := range strings.Split(m.View(), "\n") {
		switch {
		case strings.Contains(line, "Ubuntu") && !strings.Contains(line, "38;2;46;160;67"):
			t.Errorf("a running VM should be green: %q", line)
		case strings.Contains(line, "Debian") && !strings.Contains(line, "38;2;138;138;138"):
			t.Errorf("a stopped VM should be grey: %q", line)
		}
	}
}

func TestNameColumnFitsLongNames(t *testing.T) {
	f := setup(t)
	long := strings.Repeat("N", 45)
	f.vms = []VM{{Name: long, Path: `C:\VMs\L.vmx`, State: StateOff}}
	var m tea.Model = newModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	m = run(m, m.Init())
	if w := m.(model).nameWidth(); w < 47 {
		t.Fatalf("name column %d is too narrow for a 45-character name", w)
	}
	if !strings.Contains(m.View(), long) {
		t.Fatal("the long name should be shown whole")
	}
}

// ── Delete and add ──

func typeConfirm(m tea.Model, text string) tea.Model {
	mm := m.(model)
	mm.del.confirm.SetValue(text)
	return press(mm, "enter")
}

func TestDeleteRemovesFromListOnly(t *testing.T) {
	f, m := start(t)
	m = press(m, "d")
	if m.(model).mode != modeDelete || !strings.Contains(m.View(), "Remove from the list") {
		t.Fatal("the delete dialog should open")
	}
	m = press(m, "enter")
	if !hasPath(loadConfig().HiddenVMs, fakeVMs[0].Path) || len(f.vmrunCalls("deleteVM")) != 0 {
		t.Fatal("it should only be hidden, not deleted")
	}
}

func TestDeleteCodeIsRandomFourDigits(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		c := newDeleteCode()
		if len(c) != 4 || c[0] == '0' || strings.Trim(c, "0123456789") != "" {
			t.Fatalf("bad code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 10 {
		t.Fatal("the codes do not look random")
	}
}

func TestDeleteFromDiskNeedsTheCode(t *testing.T) {
	f, m := start(t)
	setSSHUser(fakeVMs[0].Path, "admin")
	m = press(m, "d", "down")
	code := m.(model).del.code
	if !strings.Contains(m.View(), code) {
		t.Fatal("the dialog should show the code")
	}
	m = typeConfirm(m, "Debian") // the name is not enough any more
	if len(f.vmrunCalls("deleteVM")) != 0 || m.(model).del.err == "" {
		t.Fatal("a wrong code must not delete anything")
	}
	m = typeConfirm(m, code)
	got := f.vmrunCalls("deleteVM")
	if len(got) != 1 || got[0][1] != fakeVMs[0].Path {
		t.Fatalf("vmrun deleteVM = %v", got)
	}
	if _, ok := loadConfig().SSHUsers[vmKey(fakeVMs[0].Path)]; ok {
		t.Fatal("the saved SSH user should be forgotten")
	}
}

func TestDeleteFromDiskRefusesRunningVM(t *testing.T) {
	f, m := start(t)
	m = press(m, "down", "d", "down") // Ubuntu is running
	m = typeConfirm(m, m.(model).del.code)
	if len(f.vmrunCalls("deleteVM")) != 0 || !strings.Contains(m.(model).del.err, "Stop") {
		t.Fatal("a running VM must not be deleted")
	}
}

func TestHiddenVMsAndAddBack(t *testing.T) {
	f := setup(t)
	a := filepath.Join(f.dir, "VMs", "A", "A.vmx")
	b := filepath.Join(f.dir, "VMs", "B", "B.vmx")
	writeFile(t, a, "")
	writeFile(t, b, "")
	saveConfig(Config{ExtraVMs: []string{a, b}})

	hideVM(a)
	if vms := realAllVMsWithState(); len(vms) != 1 || vms[0].Name != "B" {
		t.Fatalf("hidden VM still listed: %+v", vms)
	}
	// Adding it back from the UI: the hidden one is offered.
	f.vms = nil
	var m tea.Model = newModel()
	m = press(m, "a")
	if v := m.(model).input.Value(); v != a {
		t.Fatalf("offered %q", v)
	}
	m = press(m, "enter")
	if vms := realAllVMsWithState(); len(vms) != 2 {
		t.Fatalf("not added back: %+v", vms)
	}
	if err := addVM(filepath.Join(f.dir, "nope.vmx")); err == nil {
		t.Fatal("a missing file should be refused")
	}
}

// ── Clone from the tray ──

func TestCloneFlagOpensDialog(t *testing.T) {
	setup(t)
	m := newModel()
	m.initialClone = strings.ToUpper(fakeVMs[1].Path)
	var tm tea.Model = m
	tm = run(tm, tm.Init())
	mm := tm.(model)
	if mm.mode != modeClone || mm.clone.vm.Name != "Ubuntu" {
		t.Fatalf("mode %v, vm %+v", mm.mode, mm.clone.vm)
	}
}

// ── Moving within the tree ──

func TestFolderOptions(t *testing.T) {
	_, folders := treeFixture()
	var got []string
	for _, o := range folderOptions(folders) {
		got = append(got, o.label)
	}
	// Empty folders are offered too: you may want to move a VM into one.
	want := "(top level)|▸ Empty|▸ Linux|   ▸ Servers"
	if strings.Join(got, "|") != want {
		t.Fatalf("options = %q", strings.Join(got, "|"))
	}
}

func TestMoveVMBetweenFolders(t *testing.T) {
	f := setup(t)
	f.vms, f.folders = treeFixture()
	var m tea.Model = newModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = run(m, m.Init())

	// Gamma (top level) → Servers.
	m = press(m, "end", "f")
	mm := m.(model)
	if mm.mode != modeMove || mm.mv.vm.Name != "Gamma" || mm.mv.options[mm.mv.idx].id != "" {
		t.Fatalf("move dialog: mode %v, %+v", mm.mode, mm.mv)
	}
	if !strings.Contains(m.View(), "(current)") {
		t.Fatal("the current folder should be marked")
	}
	m = press(m, "down", "down", "down", "enter")
	if p, ok := loadConfig().VMParents[vmKey(`C:\VMs\C.vmx`)]; !ok || p != "2" {
		t.Fatalf("vm_parents = %v", loadConfig().VMParents)
	}
	got := strings.Join(labels(m.(model).rows), "|")
	if got != "▾ Linux|├─ ▾ Servers|│  ├─ Alpha|│  └─ Gamma|└─ Beta|Delta" {
		t.Fatalf("tree after move: %s", got)
	}
	if vm, _ := m.(model).selected(); vm.Name != "Gamma" {
		t.Fatalf("the cursor should follow the moved VM, it is on %+v", vm)
	}

	// Back to the top level; into an empty folder it shows up there.
	m = press(m, "f", "home", "enter")
	if p := loadConfig().VMParents[vmKey(`C:\VMs\C.vmx`)]; p != "" {
		t.Fatalf("expected top level, got %q", p)
	}
	m = press(m, "f", "down", "enter") // Empty
	if got := strings.Join(labels(m.(model).rows), "|"); !strings.Contains(got, "▾ Empty|└─ Gamma") {
		t.Fatalf("tree: %s", got)
	}
}

func TestMoveOverridesTheLibraryFolder(t *testing.T) {
	f := setup(t)
	a := filepath.Join(f.dir, "VMs", "A", "A.vmx")
	writeFile(t, a, "")
	writeFile(t, inventoryPath, `vmlist1.config = "`+a+`"`+"\n"+`vmlist1.ParentID = "5"`)
	if vms := realAllVMsWithState(); len(vms) != 1 || vms[0].Parent != "5" {
		t.Fatalf("%+v", vms)
	}
	moveVM(a, "")
	if vms := realAllVMsWithState(); vms[0].Parent != "" {
		t.Fatalf("the move should win over the library folder: %+v", vms)
	}
	data, _ := os.ReadFile(inventoryPath)
	if !strings.Contains(string(data), `ParentID = "5"`) {
		t.Fatal("inventory.vmls must not be changed")
	}
}
