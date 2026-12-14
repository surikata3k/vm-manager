package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const sampleVMX = `.encoding = "UTF-8"
displayName = "Ubuntu Server"
guestOS = "ubuntu-64"
virtualHW.version = "21"
numvcpus = "4"
cpuid.coresPerSocket = "2"
memsize = "4096"
firmware = "efi"
scsi0.present = "TRUE"
scsi0:0.present = "TRUE"
scsi0:0.fileName = "Ubuntu.vmdk"
nvme0.present = "TRUE"
nvme0:0.present = "TRUE"
nvme0:0.fileName = "Data.vmdk"
sata0.present = "TRUE"
sata0:1.present = "TRUE"
sata0:1.deviceType = "cdrom-image"
sata0:1.fileName = "D:\ISO\ubuntu-24.04.iso"
ide1:0.present = "TRUE"
ide1:0.deviceType = "atapi-cdrom"
ide2.present = "FALSE"
ide2:0.present = "TRUE"
ide2:0.fileName = "Ignored.vmdk"
Ethernet0.present = "TRUE"
ethernet0.connectionType = "nat"
ethernet0.virtualDev = "vmxnet3"
ethernet0.generatedAddress = "00:0c:29:aa:bb:cc"
ethernet1.present = "TRUE"
ethernet1.connectionType = "custom"
ethernet1.vnet = "VMnet2"
ethernet1.startConnected = "FALSE"
ethernet2.present = "FALSE"
usb.present = "TRUE"
`

// writeSampleVM creates a VM folder with a .vmx, a monolithic sparse disk (binary header)
// and a split disk (text descriptor with two extents).
func writeSampleVM(t *testing.T, dir string) string {
	t.Helper()
	vmx := filepath.Join(dir, "Ubuntu.vmx")
	writeFile(t, vmx, strings.ReplaceAll(sampleVMX, "\n", "\r\n"))

	header := make([]byte, 512)
	copy(header, "KDMV")
	binary.LittleEndian.PutUint64(header[12:], 40*1024*1024*1024/512) // 40 GB
	if err := os.WriteFile(filepath.Join(dir, "Ubuntu.vmdk"), append(header, make([]byte, 1536)...), 0o644); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(dir, "Data.vmdk"), `# Disk DescriptorFile
version=1
createType="twoGbMaxExtentSparse"
RW 4194304 SPARSE "Data-s001.vmdk"
RW 2097152 SPARSE "Data-s002.vmdk"
`)
	writeFile(t, filepath.Join(dir, "Data-s001.vmdk"), strings.Repeat("x", 1000))
	writeFile(t, filepath.Join(dir, "Data-s002.vmdk"), strings.Repeat("x", 24))
	return vmx
}

func TestVMInfo(t *testing.T) {
	vmx := writeSampleVM(t, t.TempDir())
	i, err := vmInfo(vmx)
	if err != nil {
		t.Fatal(err)
	}
	if i.Name != "Ubuntu Server" || i.GuestOS != "ubuntu-64" || i.HWVersion != "21" || i.Firmware != "UEFI" {
		t.Fatalf("%+v", i)
	}
	if i.cpuText() != "4 vCPUs (2 sockets × 2 cores)" || i.memoryText() != "4 GB" {
		t.Fatalf("cpu %q, memory %q", i.cpuText(), i.memoryText())
	}
	if len(i.Disks) != 2 {
		t.Fatalf("disks = %+v (the disk on a disabled controller must be skipped)", i.Disks)
	}
	if d := i.Disks[0]; d.Slot != "nvme0:0" || d.Capacity != 3*1024*1024*1024 || d.Used != 1024 {
		t.Fatalf("split disk = %+v", d)
	}
	if d := i.Disks[1]; d.Slot != "scsi0:0" || d.Capacity != 40*1024*1024*1024 || d.Used != 2048 {
		t.Fatalf("sparse disk = %+v", d)
	}
	if len(i.CDROMs) != 2 || i.CDROMs[0].File != "" || !strings.HasSuffix(i.CDROMs[1].File, "ubuntu-24.04.iso") {
		t.Fatalf("cdroms = %+v", i.CDROMs)
	}
	if len(i.Networks) != 2 {
		t.Fatalf("networks = %+v", i.Networks)
	}
	if n := i.Networks[0]; n.Type != "NAT (VMnet8)" || n.Device != "vmxnet3" || n.MAC != "00:0c:29:aa:bb:cc" || !n.Connected {
		t.Fatalf("ethernet0 = %+v", n)
	}
	if n := i.Networks[1]; n.Type != "Custom (VMnet2)" || n.Device != "e1000" || n.Connected {
		t.Fatalf("ethernet1 = %+v", n)
	}
	if !i.USB || i.Sound || i.SizeOnDisk < 3000 {
		t.Fatalf("usb %v, sound %v, size %d", i.USB, i.Sound, i.SizeOnDisk)
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{512: "512 B", 1536: "1.5 KB", 40 << 30: "40 GB", 12_345_678_901: "11.5 GB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestEnterShowsDetails(t *testing.T) {
	f := setup(t)
	vmx := writeSampleVM(t, filepath.Join(f.dir, "VMs", "Ubuntu"))
	f.vms = []VM{{Name: "Ubuntu", Path: vmx, State: StateOn}}
	setSSHUser(vmx, "admin")
	var m tea.Model = newModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 45})
	m = run(m, m.Init())

	m = press(m, "enter")
	if m.(model).mode != modeDetails {
		t.Fatal("enter on a VM should open its details")
	}
	view := m.View()
	for _, s := range []string{vmx, "(top level)", "ubuntu-64", "4 vCPUs", "4 GB", "UEFI",
		"scsi0:0", "Ubuntu.vmdk", "40 GB", "ubuntu-24.04.iso", "host drive",
		"NAT (VMnet8)", "vmxnet3", "Custom (VMnet2)", "not connected at power on", "USB",
		"192.168.1.50", "admin"} {
		if !strings.Contains(view, s) {
			t.Errorf("details do not show %q", s)
		}
	}
	m = press(m, "esc")
	if m.(model).mode != modeList {
		t.Fatal("esc should go back to the list")
	}
}

func TestDetailsOfMissingVMX(t *testing.T) {
	f := setup(t)
	f.vms = []VM{{Name: "Gone", Path: filepath.Join(f.dir, "gone.vmx"), State: StateOff}}
	var m tea.Model = newModel()
	m = run(m, m.Init())
	m = press(m, "enter")
	if v := m.View(); !strings.Contains(v, "Could not read the .vmx file") || !strings.Contains(v, "only while it is running") {
		t.Fatal(v)
	}
	if len(f.vmrunCalls("getGuestIPAddress")) != 0 {
		t.Fatal("no IP lookup for a stopped VM")
	}
}

func TestEnterOnFolderStillFolds(t *testing.T) {
	f := setup(t)
	f.vms, f.folders = treeFixture()
	var m tea.Model = newModel()
	m = run(m, m.Init())
	m = press(m, "enter")
	if mm := m.(model); mm.mode != modeList || !mm.rows[0].collapsed {
		t.Fatal("enter on a folder should fold it, not open details")
	}
}

func TestDiskChainWithSnapshotAndLinkedClone(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "Base")
	clone := filepath.Join(root, "Clone")
	// The base VM: a split disk.
	writeFile(t, filepath.Join(base, "Base.vmdk"), "createType=\"twoGbMaxExtentSparse\"\nRW 2097152 SPARSE \"Base-s001.vmdk\"\n")
	writeFile(t, filepath.Join(base, "Base-s001.vmdk"), strings.Repeat("b", 5000))
	// The linked clone: a delta on the base, then a snapshot delta on top, both in its own folder.
	writeFile(t, filepath.Join(clone, "Clone.vmdk"), "parentCID=1\nparentFileNameHint=\""+filepath.Join(base, "Base.vmdk")+"\"\n"+
		"RW 2097152 SPARSE \"Clone-s001.vmdk\"\n")
	writeFile(t, filepath.Join(clone, "Clone-s001.vmdk"), strings.Repeat("c", 300))
	writeFile(t, filepath.Join(clone, "Clone-000001.vmdk"), "parentFileNameHint=\"Clone.vmdk\"\nRW 2097152 SPARSE \"Clone-000001-s001.vmdk\"\n")
	writeFile(t, filepath.Join(clone, "Clone-000001-s001.vmdk"), strings.Repeat("d", 20))

	capacity, used, linked := vmdkSize(filepath.Join(clone, "Clone-000001.vmdk"))
	if capacity != 1<<30 || used != 320 || !strings.HasSuffix(linked, filepath.Join("Base", "Base.vmdk")) {
		t.Fatalf("capacity %d, used %d (snapshot + its parent, not the base), linked %q", capacity, used, linked)
	}
	if c, u, l := vmdkSize(filepath.Join(base, "Base.vmdk")); c != 1<<30 || u != 5000 || l != "" {
		t.Fatalf("base: %d %d %q", c, u, l)
	}
}

func TestHelpScreenListsAllKeys(t *testing.T) {
	_, m := start(t)
	m = press(m, "?")
	if m.(model).mode != modeHelp {
		t.Fatal("? should open the help")
	}
	view := m.View()
	for _, s := range []string{"Power", "Connect", "copy SSH key", "open in Workstation", "move to a folder"} {
		if !strings.Contains(view, s) {
			t.Errorf("the help does not show %q", s)
		}
	}
	for _, s := range []string{"suspend", "snapshot", "revert"} {
		if strings.Contains(view, s) {
			t.Errorf("the help still shows %q", s)
		}
	}
	m = press(m, "x")
	if m.(model).mode != modeList {
		t.Fatal("any key should close the help")
	}
}

func TestPreviewPanelFollowsTheCursor(t *testing.T) {
	f := setup(t)
	vmx := writeSampleVM(t, filepath.Join(f.dir, "VMs", "Ubuntu"))
	f.vms = []VM{{Name: "Alpha", Path: vmx, State: StateOn}, {Name: "Beta", Path: filepath.Join(f.dir, "none.vmx"), State: StateOff}}
	var m tea.Model = newModel()
	m, _ = m.Update(tea.WindowSizeMsg{Width: 130, Height: 30})
	m = run(m, m.Init())
	view := m.View()
	for _, s := range []string{"4 vCPUs", "4 GB", "2 disks, 43 GB · 3 KB used", "NAT (VMnet8) +1", "enter for all the details"} {
		if !strings.Contains(view, s) {
			t.Errorf("the preview does not show %q", s)
		}
	}
	m = press(m, "down")
	if v := m.View(); !strings.Contains(v, "Could not read") || strings.Contains(v, "4 vCPUs") {
		t.Fatal("the preview should follow the cursor to Beta")
	}

	// Narrow terminals: no side panel, and no .vmx is read for it.
	f2 := setup(t)
	var n tea.Model = newModel()
	n, _ = n.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	n = run(n, n.Init())
	if strings.Contains(n.View(), "enter for all the details") || len(n.(model).preview) != 0 {
		t.Fatal("no preview panel below 100 columns")
	}
	_ = f2
}

func TestEveryLineFitsTheTerminal(t *testing.T) {
	f := setup(t)
	f.vms, f.folders = treeFixture()
	f.vms[0].Name = strings.Repeat("Very long virtual machine name ", 4)
	for _, w := range []int{60, 80, 100, 140, 200} {
		var m tea.Model = newModel()
		m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		m = run(m, m.Init())
		m = press(m, "down", "down")
		lines := strings.Split(m.View(), "\n")
		if len(lines) > 30 {
			t.Errorf("width %d: %d lines for a 30-line terminal", w, len(lines))
		}
		for _, l := range lines {
			if lipgloss.Width(l) > w {
				t.Errorf("width %d: line of %d columns: %q", w, lipgloss.Width(l), l)
				break
			}
		}
	}
}
