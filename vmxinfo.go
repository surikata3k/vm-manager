package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// VMInfo is what the details screen shows, read from the .vmx file (and the .vmdk headers).
type VMInfo struct {
	Name           string
	GuestOS        string
	CPUs           int
	CoresPerSocket int
	MemoryMB       int
	Firmware       string // "BIOS" or "UEFI"
	HWVersion      string
	Disks          []Disk
	CDROMs         []Disk
	Networks       []NetAdapter
	USB            bool
	Sound          bool
	SizeOnDisk     int64 // all the files in the VM folder
}

type Disk struct {
	Slot     string // scsi0:0, sata0:1, nvme0:0, ide1:0
	File     string // as written in the .vmx; for CD/DVD "" means the host drive
	Capacity int64  // bytes; 0 if unknown
	Used     int64  // bytes on disk, snapshots included; 0 if unknown
	LinkedTo string // linked clone: base disk in another VM's folder
	Bus      string
}

type NetAdapter struct {
	Name      string // ethernet0
	Type      string // NAT (VMnet8), Bridged, Host-only (VMnet1), VMnet2…
	Device    string // e1000, vmxnet3…
	MAC       string
	Connected bool // connected at power on
}

var vmxLine = regexp.MustCompile(`^\s*([^=#\s]+)\s*=\s*"(.*)"\s*$`)

// readVMX reads a .vmx file into a map with lower-case keys (vmx keys are case-insensitive).
func readVMX(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	kv := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if m := vmxLine.FindStringSubmatch(sc.Text()); m != nil {
			kv[strings.ToLower(m[1])] = m[2]
		}
	}
	return kv, sc.Err()
}

func isTrue(s string) bool { return strings.EqualFold(s, "true") }

var deviceKey = regexp.MustCompile(`^((scsi|sata|nvme|ide)\d+:\d+)\.present$`)
var ethernetKey = regexp.MustCompile(`^(ethernet\d+)\.present$`)

// vmInfo reads the hardware of a VM from its .vmx file.
func vmInfo(vmx string) (VMInfo, error) {
	kv, err := readVMX(vmx)
	if err != nil {
		return VMInfo{}, err
	}
	dir := filepath.Dir(vmx)
	info := VMInfo{
		Name:      kv["displayname"],
		GuestOS:   kv["guestos"],
		CPUs:      atoiOr(kv["numvcpus"], 1),
		MemoryMB:  atoiOr(kv["memsize"], 0),
		Firmware:  "BIOS",
		HWVersion: kv["virtualhw.version"],
		USB:       isTrue(kv["usb.present"]),
		Sound:     isTrue(kv["sound.present"]),
	}
	info.CoresPerSocket = atoiOr(kv["cpuid.corespersocket"], 1)
	if strings.EqualFold(kv["firmware"], "efi") {
		info.Firmware = "UEFI"
	}

	for k, v := range kv {
		if m := deviceKey.FindStringSubmatch(k); m != nil && isTrue(v) {
			slot, bus := m[1], m[2]
			controller := strings.SplitN(slot, ":", 2)[0] // scsi0
			if c, ok := kv[controller+".present"]; ok && !isTrue(c) {
				continue // the controller itself is disabled
			}
			file := kv[slot+".filename"]
			devType := strings.ToLower(kv[slot+".devicetype"])
			switch {
			case strings.Contains(devType, "cdrom"):
				d := Disk{Slot: slot, Bus: bus}
				if devType == "cdrom-image" {
					d.File = file
				}
				info.CDROMs = append(info.CDROMs, d)
			case strings.HasSuffix(strings.ToLower(file), ".vmdk"):
				d := Disk{Slot: slot, Bus: bus, File: file}
				d.Capacity, d.Used, d.LinkedTo = vmdkSize(resolve(dir, file))
				info.Disks = append(info.Disks, d)
			}
		}
		if m := ethernetKey.FindStringSubmatch(k); m != nil && isTrue(v) {
			n := m[1]
			a := NetAdapter{
				Name:      n,
				Type:      networkType(kv[n+".connectiontype"], kv[n+".vnet"]),
				Device:    kv[n+".virtualdev"],
				MAC:       firstNonEmpty(kv[n+".address"], kv[n+".generatedaddress"]),
				Connected: kv[n+".startconnected"] == "" || isTrue(kv[n+".startconnected"]),
			}
			if a.Device == "" {
				a.Device = "e1000"
			}
			info.Networks = append(info.Networks, a)
		}
	}
	sort.Slice(info.Disks, func(i, j int) bool { return info.Disks[i].Slot < info.Disks[j].Slot })
	sort.Slice(info.CDROMs, func(i, j int) bool { return info.CDROMs[i].Slot < info.CDROMs[j].Slot })
	sort.Slice(info.Networks, func(i, j int) bool { return info.Networks[i].Name < info.Networks[j].Name })

	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				info.SizeOnDisk += fi.Size()
			}
		}
		return nil
	})
	return info, nil
}

func networkType(conn, vnet string) string {
	switch strings.ToLower(conn) {
	case "nat":
		return "NAT (VMnet8)"
	case "hostonly":
		return "Host-only (VMnet1)"
	case "custom":
		if vnet != "" {
			return "Custom (" + vnet + ")"
		}
		return "Custom"
	case "", "bridged":
		return "Bridged"
	}
	return conn
}

func resolve(dir, file string) string {
	if filepath.IsAbs(file) {
		return file
	}
	return filepath.Join(dir, file)
}

var (
	vmdkExtent = regexp.MustCompile(`^\s*(RW|RDONLY|NOACCESS)\s+(\d+)\s+\S+(?:\s+"([^"]*)")?`)
	vmdkParent = regexp.MustCompile(`(?m)^\s*parentFileNameHint\s*=\s*"([^"]*)"`)
)

// vmdkSize returns the capacity and the bytes on disk of a virtual disk, following its chain of
// parents (snapshots keep the changes in a delta disk whose parent is the previous one).
// Parents in the same folder count as used space; a parent in another folder means a linked
// clone, and its path is returned as linkedTo (its space belongs to the other VM).
func vmdkSize(path string) (capacity, used int64, linkedTo string) {
	seen := map[string]bool{}
	for depth := 0; path != "" && depth < 64 && !seen[vmKey(path)]; depth++ {
		seen[vmKey(path)] = true
		c, u, parent := vmdkFile(path)
		if capacity == 0 {
			capacity = c
		}
		used += u
		if parent == "" {
			break
		}
		parent = resolve(filepath.Dir(path), parent)
		if !strings.EqualFold(filepath.Clean(filepath.Dir(parent)), filepath.Clean(filepath.Dir(path))) {
			return capacity, used, parent
		}
		path = parent
	}
	return capacity, used, ""
}

// vmdkFile reads one disk file: monolithic sparse (binary "KDMV" header, with an embedded
// descriptor) or a text descriptor (split or flat disks, extents in 512-byte sectors).
func vmdkFile(path string) (capacity, used int64, parent string) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, ""
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if n >= 44 && string(head[:4]) == "KDMV" {
		capacity = int64(binary.LittleEndian.Uint64(head[12:20])) * 512
		if fi, err := f.Stat(); err == nil {
			used = fi.Size()
		}
		descOffset := int64(binary.LittleEndian.Uint64(head[28:36])) * 512
		descSize := int64(binary.LittleEndian.Uint64(head[36:44])) * 512
		if descOffset > 0 && descSize > 0 && descSize <= 1<<20 {
			desc := make([]byte, descSize)
			if k, _ := f.ReadAt(desc, descOffset); k > 0 {
				if m := vmdkParent.FindSubmatch(desc[:k]); m != nil {
					parent = string(m[1])
				}
			}
		}
		return capacity, used, parent
	}
	rest, _ := io.ReadAll(io.LimitReader(f, 64*1024))
	text := string(append(head, rest...))
	dir := filepath.Dir(path)
	for _, line := range strings.Split(text, "\n") {
		m := vmdkExtent.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		sectors, _ := strconv.ParseInt(m[2], 10, 64)
		capacity += sectors * 512
		if m[3] != "" {
			if fi, err := os.Stat(resolve(dir, m[3])); err == nil {
				used += fi.Size()
			}
		}
	}
	if m := vmdkParent.FindStringSubmatch(text); m != nil {
		parent = m[1]
	}
	return capacity, used, parent
}

func atoiOr(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return n
	}
	return def
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// humanBytes formats a size with binary units: 512 B, 1.5 KB, 40 GB.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	v := float64(n) / float64(div)
	s := strconv.FormatFloat(v, 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return s + " " + string("KMGTPE"[exp]) + "B"
}

// cpuText: "4 vCPUs (2 sockets × 2 cores)".
func (i VMInfo) cpuText() string {
	s := fmt.Sprintf("%d vCPU", i.CPUs)
	if i.CPUs != 1 {
		s += "s"
	}
	if i.CoresPerSocket > 1 && i.CPUs%i.CoresPerSocket == 0 {
		s += fmt.Sprintf(" (%d sockets × %d cores)", i.CPUs/i.CoresPerSocket, i.CoresPerSocket)
	}
	return s
}

func (i VMInfo) memoryText() string {
	if i.MemoryMB <= 0 {
		return "unknown"
	}
	return humanBytes(int64(i.MemoryMB) * 1024 * 1024)
}
