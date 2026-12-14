# VM Manager

[![CI](https://github.com/surikata3k/vm-manager/actions/workflows/ci.yml/badge.svg)](https://github.com/surikata3k/vm-manager/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/surikata3k/vm-manager?sort=semver)](https://github.com/surikata3k/vm-manager/releases/latest)
[![License: GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-blue)](LICENSE)

Terminal UI to manage VMware Workstation virtual machines, with a system tray icon (Windows 10/11).

**Website:** https://surikata3k.com/vm-manager/

## Install
1. Download [vmmanager_windows_amd64.zip](https://github.com/surikata3k/vm-manager/releases/latest/download/vmmanager_windows_amd64.zip)
   ([ARM64](https://github.com/surikata3k/vm-manager/releases/latest/download/vmmanager_windows_arm64.zip)) from the
   [latest release](https://github.com/surikata3k/vm-manager/releases/latest).
2. Unzip `vmmanager.exe` into a folder of your own (for example `%LOCALAPPDATA%\Programs\vm-manager`).
3. Run it from a terminal (Windows Terminal recommended).

The program is not code-signed yet, so SmartScreen may warn the first time (*More info → Run anyway*).
Releases are built by GitHub Actions from this code, with `checksums.txt` and build provenance:
`gh attestation verify vmmanager_windows_amd64.zip --repo surikata3k/vm-manager`.

Needs VMware Workstation (it uses its `vmrun.exe`). Getting a guest's IP needs VMware Tools / open-vm-tools.

## Usage
```powershell
.\vmmanager.exe
```
This opens the terminal UI and starts the tray icon if it is not running yet.

| Command | |
|---|---|
| `vmmanager --tray` | only the tray icon |
| `vmmanager --update` | update to the latest release |
| `vmmanager --version` | show the version |

| Key | Action | Key | Action |
|---|---|---|---|
| enter | Details of the VM (or fold a folder) | i | Show the IP |
| s | Start (no window) | h | SSH in a new tab |
| t | Stop | k | Copy your SSH key to the VM |
| r | Reset | o | Open the VM in the VMware Workstation window |
| l | Clone (full or linked) | a | Add a VM (or one removed from the list) |
| f | Move to another folder of the tree | ← → | Fold or unfold a folder |
| d | Delete (from the list or from disk) | u / F5 | Refresh |
| U | Update (when a new version is out) | m | Minimise to the tray |
| ? | All the keys | q | Quit (tray icon too) |

- **Layout:** a header with how many VMs are running, suspended and stopped; the list in a panel and,
  when the terminal is at least 100 columns wide, a side panel with a summary of the selected VM;
  the last messages and the main keys at the bottom (`?` shows them all). Colours adapt to light and dark terminals.
- **List:** a tree with the folders of the Workstation library. Each VM is coloured by state: green running,
  orange suspended, grey stopped. Folders show how many VMs they hold and how many are running.
  The Name column widens to fit the longest name (up to 60 columns). Paths are in the details.
- **Details (`enter` on a VM):** path, library folder, guest OS, CPUs, memory, firmware, disks (capacity and
  space used, snapshots included; marks linked clones), CD/DVD, network adapters (type, device, MAC),
  USB/sound, size on disk, IP (while running) and the saved SSH user. Read from the `.vmx` and `.vmdk` files.
- **Delete (`d`):** choose *Remove from the list* (files kept; bring it back with `a`) or *Delete from disk*
  (`vmrun deleteVM`: all its files, cannot be undone; you have to type a random 4-digit code, and it must be stopped).
- **Move (`f`):** pick a folder of the library (or the top level) to move the VM to. Only this app's tree
  changes (saved in `vm_parents`); the Workstation library is not touched.
- **Tray icon:** green if any VM is running, orange if some are suspended (and none running), grey otherwise.
  Left click opens the manager; right click shows the menu, with the library folders as submenus and,
  for each VM, a green, orange or grey dot and the actions Start, Stop, Connect via SSH,
  Copy SSH key, Clone… (opens the manager with the clone dialog) and Open in Workstation.
- **SSH:** the app remembers the user for each VM (the last one used with `h` or `k`); the tray uses it.
- **Copy SSH key (`k`):** creates an ed25519 key if you have none, then adds it to `~/.ssh/authorized_keys`
  on the VM. `ssh` asks for the password in the terminal: the app never sees or stores it.
- **Clones:** created in a sibling folder of the original (`<parent folder>\<name>\<name>.vmx`) and added
  to `extra_vms` so they show up in the list, in the same library folder as the original.
  A linked clone must be made from a snapshot.
- Getting the IP (and so SSH) needs VMware Tools / open-vm-tools in the guest.

## Updates
At start the manager asks GitHub for the latest release (github.com, not the API, so there is no hourly limit) (the tray does too, a minute after starting and
then every 6 hours). If there is a newer one, the header shows `⬆ x.y.z` and the tray menu
*Update to version x.y.z*. Press `U` (or click it): it downloads the zip for your architecture, checks its
SHA-256 against the release's `checksums.txt`, replaces `vmmanager.exe` (the old one is kept as `.old`
until the next start) and restarts, tray included. Nothing is installed without asking.
Turn the check off with `"check_updates": false` in `config.json`. Development builds (`version = dev`) never update.

## Configuration (optional)
`%APPDATA%\vm-manager\config.json`:
```json
{
  "vmrun": "C:\\Program Files (x86)\\VMware\\VMware Workstation\\vmrun.exe",
  "ssh_user": "roger",
  "extra_vms": ["D:\\VMs\\Debian\\Debian.vmx"]
}
```
VMs are found automatically in the Workstation library. `ssh_users` (per VM), the clones and added VMs
in `extra_vms`, `vm_parents` (the tree folder of moved VMs and clones) and `hidden_vms` (removed from the list) are
maintained by the app. If there is no file yet, the old `%APPDATA%\vmgestor\config.json`
is read. Tray errors are logged to `%APPDATA%\vm-manager\tray.log`.

## Build from source
Requires [Go](https://go.dev/dl/) 1.27 or later (see go.mod).
```powershell
go build -o vmmanager.exe .
go test ./...
```

## Releases (maintainers)
Releases publish themselves from the commit messages, which follow
[Conventional Commits](https://www.conventionalcommits.org/): `fix: …` → patch, `feat: …` → minor,
`feat!: …` or `BREAKING CHANGE:` → major; `docs:`, `chore:`, `test:`, `ci:` do not make a release.

1. Every push to `main` makes [release-please](https://github.com/googleapis/release-please) open or update
   a *release PR* with the next version and `CHANGELOG.md`.
2. Merging that PR creates the tag and the GitHub release; [GoReleaser](https://goreleaser.com) then builds
   `vmmanager_windows_amd64.zip`, `vmmanager_windows_arm64.zip` and `checksums.txt` and uploads them
   (`.github/workflows/release.yml`, `.goreleaser.yaml`). The apps out there pick it up as an update.

Try the release build locally with `goreleaser release --snapshot --clean` (files in `dist/`).
The website is `site/` and deploys to GitHub Pages on every push to `main` that changes it.

## License
[GPL-3.0](LICENSE). Not affiliated with Broadcom or VMware.
