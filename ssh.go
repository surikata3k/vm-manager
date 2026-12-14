package main

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
)

var userRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

var (
	sshDir   = filepath.Join(homeDir(), ".ssh")
	keyNames = []string{"id_ed25519", "id_ecdsa", "id_rsa"}
)

// remoteAddKey runs on the guest: it appends the key read from stdin to authorized_keys
// without duplicating it (and without joining it to a last line that has no newline).
const remoteAddKey = `umask 077; mkdir -p ~/.ssh; printf '\n' >> ~/.ssh/authorized_keys; ` +
	`tr -d '\r' >> ~/.ssh/authorized_keys; ` +
	`sort -u -o ~/.ssh/authorized_keys ~/.ssh/authorized_keys; ` +
	`chmod 700 ~/.ssh; chmod 600 ~/.ssh/authorized_keys`

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func defaultSSHUser() string {
	if u := loadConfig().SSHUser; u != "" {
		return u
	}
	if u := os.Getenv("USERNAME"); u != "" {
		return u
	}
	if u, err := user.Current(); err == nil {
		return filepath.Base(u.Username) // DOMAIN\user -> user
	}
	return ""
}

// sshUserFor returns the SSH user saved for this VM, or the default one.
func sshUserFor(vmx string) string {
	if u := loadConfig().SSHUsers[vmKey(vmx)]; u != "" {
		return u
	}
	return defaultSSHUser()
}

func setSSHUser(vmx, u string) error {
	return updateConfig(func(c *Config) {
		if c.SSHUsers == nil {
			c.SSHUsers = map[string]string{}
		}
		c.SSHUsers[vmKey(vmx)] = u
	})
}

func sshConnect(name, u, ip string, newWindow bool) error {
	return openInNewTerminal([]string{"ssh", u + "@" + ip}, "SSH "+name, newWindow)
}

// findSSHKey returns the first public key that exists, or where a new ed25519 one will be created.
func findSSHKey() string {
	for _, n := range keyNames {
		if p := filepath.Join(sshDir, n+".pub"); fileExists(p) {
			return p
		}
	}
	return filepath.Join(sshDir, keyNames[0]+".pub")
}

// psQuote returns a PowerShell string literal.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// copyKeyScript is a PowerShell script that creates a key if needed and copies it to the VM.
// ssh asks for the password in the terminal: the app never sees it.
func copyKeyScript(u, ip string) string {
	pub := findSSHKey()
	priv := strings.TrimSuffix(pub, ".pub")
	target := u + "@" + ip
	return strings.Join([]string{
		"if (-not (Test-Path -LiteralPath " + psQuote(pub) + ")) {",
		"  Write-Host 'You have no SSH key: creating a new one (ed25519).' -ForegroundColor Yellow",
		"  New-Item -ItemType Directory -Force -Path " + psQuote(sshDir) + " | Out-Null",
		"  ssh-keygen -t ed25519 -f " + psQuote(priv),
		"}",
		"if (Test-Path -LiteralPath " + psQuote(pub) + ") {",
		"  Write-Host " + psQuote("Copying your key to "+target+". Type the VM password if asked."),
		"  Get-Content -LiteralPath " + psQuote(pub) + " | ssh " + target + " " + psQuote(remoteAddKey),
		"  if ($LASTEXITCODE -eq 0) {",
		"    Write-Host 'Key copied. You can now log in without a password.' -ForegroundColor Green",
		"  } else {",
		"    Write-Host 'The key could not be copied.' -ForegroundColor Red",
		"  }",
		"} else {",
		"  Write-Host 'No key was created.' -ForegroundColor Red",
		"}",
		"Read-Host 'Press Enter to close'",
	}, "\n")
}

// encodePowerShell encodes a script for -EncodedCommand (base64 of UTF-16LE).
// It avoids quoting problems, and wt taking ';' as its command separator.
func encodePowerShell(script string) string {
	codes := utf16.Encode([]rune(script))
	buf := make([]byte, 2*len(codes))
	for i, c := range codes {
		binary.LittleEndian.PutUint16(buf[2*i:], c)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func copySSHKey(name, u, ip string, newWindow bool) error {
	args := []string{"powershell", "-NoProfile", "-EncodedCommand", encodePowerShell(copyKeyScript(u, ip))}
	return openInNewTerminal(args, "SSH key "+name, newWindow)
}
