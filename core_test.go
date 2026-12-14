package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestConfigSaveAndLegacyFallback(t *testing.T) {
	setup(t)
	writeFile(t, legacyConfigPath, `{"ssh_user": "old"}`)
	if got := loadConfig().SSHUser; got != "old" {
		t.Fatalf("the old Python config should be read when there is no new one, got %q", got)
	}
	if err := updateConfig(func(c *Config) { c.SSHUser = "new" }); err != nil {
		t.Fatal(err)
	}
	if got := loadConfig().SSHUser; got != "new" {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(configPath); err != nil {
		t.Fatal("the config should be saved to the new path")
	}
}

func TestDiscoverVMs(t *testing.T) {
	f := setup(t)
	a := filepath.Join(f.dir, "VMs", "A", "A.vmx")
	b := filepath.Join(f.dir, "VMs", "B", "B.vmx")
	writeFile(t, a, "")
	writeFile(t, b, "")
	writeFile(t, inventoryPath, strings.Join([]string{
		`vmlist1.config = "` + a + `"`,
		`vmlist1.DisplayName = "Zeta server"`,
		`vmlist2.config = "C:\missing\gone.vmx"`,
		`vmlist2.DisplayName = "Gone"`,
	}, "\r\n"))
	writeFile(t, configPath, `{"extra_vms": [`+jsonString(b)+`, `+jsonString(a)+`]}`)

	vms := discoverVMs()
	if len(vms) != 2 || vms[0].Name != "B" || vms[1].Name != "Zeta server" {
		t.Fatalf("unexpected VMs: %+v", vms)
	}
}

func jsonString(s string) string { return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"` }

func TestCloneCallsVmrunAndSavesExtraVM(t *testing.T) {
	f := setup(t)
	vmx := filepath.Join(f.dir, "VMs", "Ubuntu", "Ubuntu.vmx")
	code, _ := cloneVM(VM{Name: "Ubuntu", Path: vmx, Parent: "7"}, "Test", true, "base")
	if code != 0 {
		t.Fatal("clone failed")
	}
	dest := filepath.Join(f.dir, "VMs", "Test", "Test.vmx")
	want := []string{"clone", vmx, dest, "linked", "-cloneName=Test", "-snapshot=base"}
	got := f.vmrunCalls("clone")
	if len(got) != 1 || strings.Join(got[0], "|") != strings.Join(want, "|") {
		t.Fatalf("vmrun called with %v, want %v", got, want)
	}
	if extra := loadConfig().ExtraVMs; len(extra) != 1 || extra[0] != dest {
		t.Fatalf("extra_vms = %v", extra)
	}
	if p := loadConfig().VMParents[vmKey(dest)]; p != "7" {
		t.Fatalf("the clone should go in the folder of the original, got %q", p)
	}
}

func TestCloneRejectsBadNamesAndExistingFolders(t *testing.T) {
	f := setup(t)
	vmx := filepath.Join(f.dir, "VMs", "Ubuntu", "Ubuntu.vmx")
	if code, _ := cloneVM(VM{Path: vmx}, "a/b", false, ""); code == 0 {
		t.Fatal("a name with / should be rejected")
	}
	os.MkdirAll(filepath.Join(f.dir, "VMs", "Exists"), 0o755)
	if code, _ := cloneVM(VM{Path: vmx}, "Exists", false, ""); code == 0 {
		t.Fatal("an existing folder should be rejected")
	}
	if len(f.vmrunCalls("clone")) != 0 {
		t.Fatal("vmrun should not be called")
	}
}

func TestSSHUserPerVM(t *testing.T) {
	setup(t)
	saveConfig(Config{SSHUser: "general"})
	if got := sshUserFor(`C:\VMs\U.vmx`); got != "general" {
		t.Fatalf("got %q", got)
	}
	setSSHUser(`C:\VMs\U.vmx`, "own")
	if got := sshUserFor(`c:/vms/u.vmx`); got != "own" {
		t.Fatalf("the per-VM user should match regardless of case and slashes, got %q", got)
	}
	if got := sshUserFor(`C:\VMs\D.vmx`); got != "general" {
		t.Fatalf("got %q", got)
	}
}

func TestCopyKeyScriptQuoting(t *testing.T) {
	setup(t)
	s := copyKeyScript("admin", "10.0.0.2")
	if !strings.Contains(s, `tr -d ''\r''`) {
		t.Fatal("the quotes inside the remote command must be doubled for PowerShell")
	}
	if !strings.Contains(s, "ssh-keygen -t ed25519") || !strings.Contains(s, "| ssh admin@10.0.0.2 '") {
		t.Fatal(s)
	}
	// Round trip of -EncodedCommand.
	raw, _ := base64.StdEncoding.DecodeString(encodePowerShell("é ✓"))
	codes := make([]uint16, len(raw)/2)
	binary.Read(bytes.NewReader(raw), binary.LittleEndian, codes)
	if string(utf16.Decode(codes)) != "é ✓" {
		t.Fatal("bad UTF-16LE encoding")
	}
}

func TestCopyKeyScriptParsesInPowerShell(t *testing.T) {
	ps, err := exec.LookPath("powershell")
	if err != nil {
		t.Skip("no PowerShell")
	}
	setup(t)
	path := filepath.Join(t.TempDir(), "k.ps1")
	writeFile(t, path, "\ufeff"+copyKeyScript("admin", "10.0.0.2"))
	out, err := exec.Command(ps, "-NoProfile", "-Command",
		`$e=$null; [void][System.Management.Automation.Language.Parser]::ParseFile('`+path+`',[ref]$null,[ref]$e); $e.Count`).Output()
	if err != nil || strings.TrimSpace(string(out)) != "0" {
		t.Fatalf("PowerShell parse errors: %s %v", out, err)
	}
}

func TestRemoteAddKey(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".ssh", "authorized_keys"), "ssh-rsa AAAA old") // no final newline
	for i := 0; i < 2; i++ {
		cmd := exec.Command(sh, "-c", remoteAddKey)
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader("ssh-ed25519 BBBB new\r\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	data, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	got := strings.Fields(strings.ReplaceAll(string(data), "\n", " | "))
	text := string(data)
	if strings.Count(text, "BBBB") != 1 || !strings.Contains(text, "ssh-rsa AAAA old\n") || strings.Contains(text, "\r") {
		t.Fatalf("authorized_keys = %q (%v)", text, got)
	}
}

func TestIcons(t *testing.T) {
	if overallState(fakeVMs) != StateOn {
		t.Fatal("any running VM should make it green")
	}
	if overallState([]VM{{State: StateOff}, {State: StateSuspended}}) != StateSuspended {
		t.Fatal("suspended without running should make it orange")
	}
	if overallState(nil) != StateOff {
		t.Fatal("nothing should make it grey")
	}
	for _, s := range []VMState{StateOn, StateSuspended, StateOff} {
		ico := dotIcon(s)
		if binary.LittleEndian.Uint16(ico[2:]) != 1 || binary.LittleEndian.Uint16(ico[4:]) != 2 {
			t.Fatal("bad .ico header")
		}
		// First entry: 16×16, 32 bpp, data right after the directory.
		if ico[6] != 16 || binary.LittleEndian.Uint16(ico[12:]) != 32 || binary.LittleEndian.Uint32(ico[18:]) != 6+16*2 {
			t.Fatal("bad .ico directory")
		}
		size := binary.LittleEndian.Uint32(ico[14:])
		if size != 40+16*16*4+4*16 {
			t.Fatalf("bad bitmap size %d", size)
		}
	}
	// Centre pixel of the 16×16 dot has the state colour (BGRA, bottom-up rows).
	ico := dotIcon(StateSuspended)
	px := 6 + 32 + 40 + (8*16+8)*4
	if c := stateColors[StateSuspended]; ico[px] != c.B || ico[px+1] != c.G || ico[px+2] != c.R || ico[px+3] != 255 {
		t.Fatalf("centre pixel = %v", ico[px:px+4])
	}
}
