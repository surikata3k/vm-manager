package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Config is the optional %APPDATA%\vm-manager\config.json file.
//
//	{
//	  "vmrun": "C:\\Program Files (x86)\\VMware\\VMware Workstation\\vmrun.exe",
//	  "ssh_user": "roger",
//	  "ssh_users": {"d:\\vms\\debian\\debian.vmx": "admin"},
//	  "extra_vms": ["D:\\VMs\\Debian\\Debian.vmx"]
//	}
//
// ssh_users, extra_vms, vm_parents and hidden_vms are maintained by the app
// (SSH user per VM, clones and added VMs, the tree folder of moved VMs and clones, VMs removed from the list).
type Config struct {
	Vmrun     string            `json:"vmrun,omitempty"`
	SSHUser   string            `json:"ssh_user,omitempty"`
	SSHUsers  map[string]string `json:"ssh_users,omitempty"`
	ExtraVMs  []string          `json:"extra_vms,omitempty"`
	VMParents map[string]string `json:"vm_parents,omitempty"` // vmKey -> library folder ID ("" = top level)
	HiddenVMs []string          `json:"hidden_vms,omitempty"`
	// CheckUpdates: false turns off looking for new releases on GitHub (default on).
	CheckUpdates *bool `json:"check_updates,omitempty"`
}

// removePath returns list without the entries that point to vmx.
func removePath(list []string, vmx string) []string {
	out := list[:0:0]
	for _, p := range list {
		if vmKey(p) != vmKey(vmx) {
			out = append(out, p)
		}
	}
	return out
}

func hasPath(list []string, vmx string) bool {
	for _, p := range list {
		if vmKey(p) == vmKey(vmx) {
			return true
		}
	}
	return false
}

var (
	configPath = filepath.Join(appData(), "vm-manager", "config.json")
	// Config file of the earlier Python version (vmgestor); read if there is no new one yet.
	legacyConfigPath = filepath.Join(appData(), "vmgestor", "config.json")
	configMu         sync.Mutex
)

func appData() string {
	if d := os.Getenv("APPDATA"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return home
}

func loadConfig() Config {
	for _, p := range []string{configPath, legacyConfigPath} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var c Config
		if json.Unmarshal(data, &c) == nil {
			return c
		}
	}
	return Config{}
}

func saveConfig(c Config) error {
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := configPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, configPath) // atomic: never leaves a half-written config.json
}

// updateConfig loads the config, applies change and saves it.
func updateConfig(change func(*Config)) error {
	configMu.Lock()
	defer configMu.Unlock()
	c := loadConfig()
	change(&c)
	return saveConfig(c)
}
