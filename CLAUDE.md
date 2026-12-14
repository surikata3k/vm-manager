# VM Manager — terminal UI for VMware Workstation VMs

## Context
- Author: Roger. Works on **Windows 11** with VMware Workstation; often connects to Linux VMs over SSH.
- **Talk to Roger in Catalan.** The app itself is in **English**: UI text, messages, code comments and docs.
- Concise answers, with the context that is needed.

## Goal
A terminal UI to manage VMware Workstation virtual machines (start, stop, reset,
clones, moving in the tree, details, IP, SSH, copying the SSH key), with a system tray icon to keep it at hand.
Suspend, snapshot and revert were removed on purpose (Dec 2026); the suspended *state* is still shown.

## Stack
- Go · [Bubble Tea](https://github.com/charmbracelet/bubbletea) + bubbles + lipgloss (TUI) ·
  [fyne.io/systray](https://github.com/fyne-io/systray) (tray; supports icons on menu items).
- Everything goes through `vmrun.exe -T ws …` (ships with Workstation). No other VMware dependency.
- Single binary `vmmanager.exe` (console subsystem). Was a Python app (`vmgestor.py`) until Dec 2026.

## Files (package main)
- `main.go` — flags: no flag = TUI (+ `ensureTray()`), `--tray` = tray only, `--update`, `--version`;
  `version` is set by GoReleaser (`-X main.version=…`), `dev` otherwise. After an update the TUI returns the
  new .exe and `runAgain` runs it in the same console.
- `update.go` — self-update from GitHub releases (`repoSlug`): latest release via the API, zip
  `vmmanager_windows_<arch>.zip` (no version in the name, so `/releases/latest/download/…` links work),
  SHA-256 checked against `checksums.txt`, running .exe renamed to `.old` (removed on next start) and replaced.
  TUI: notice + header badge, `U` installs. Tray: checks a minute after start and every 6 h, menu item on top.
  Never for `dev` builds; `check_updates: false` in config turns it off.
- `vmware.go` — vmrun, inventory (VMs + library folders), VM state, snapshot list (for clones), guest IP, clones, add/hide/delete.
- `config.go` — `%APPDATA%\vm-manager\config.json`; falls back to the old `vmgestor\config.json`.
- `ssh.go` — SSH user per VM, connecting, copy-key PowerShell script.
- `process.go` (+ `process_windows.go` / `process_other.go`) — new terminal, tray socket, detached start, message box.
- `tree.go` — groups VMs by library folder (`newLibTree`, `buildTree`); used by the TUI list and the tray menu.
- `tui.go` — Bubble Tea model; its own list rendering (tree, colour per state, name column 30–60 wide, no path column).
- `layout.go` — palette (lipgloss AdaptiveColor, light and dark), header, bordered panels (`panel`),
  side preview (≥ 100 columns, cached per VM for `previewTTL`), messages, footer keys and the `?` help.
- `vmxinfo.go` — details screen data: reads the `.vmx` (CPU, memory, firmware, disks, CD/DVD, NICs) and the
  `.vmdk` headers (capacity; used space following `parentFileNameHint` through snapshot deltas; a parent in
  another folder = linked clone, its space is not counted).
- `tray.go` — tray icon and menu. `icon.go` — .ico files drawn in code.

## Architecture
Two independent processes talking over a local socket (`127.0.0.1:47821`):

1. **Tray** (`vmmanager --tray`, started detached with no console)
   - Binding the port makes it a single instance. Refreshes every 15 s.
   - Tray icon: green (any running), orange (suspended, none running), grey. Each VM in the menu has
     a dot of the same colours; library folders are submenus. The menu is only rebuilt when
     VMs/states/users/folders change (`menuSignature`). "Clone…" opens the UI with `--clone <vmx>`.
   - Left click = open the manager. Socket commands: `ping`, `refresh`, `quit`.
   - No console: errors go to message boxes (`showError`) and `%APPDATA%\vm-manager\tray.log`.
2. **UI** (`vmmanager`)
   - Calls `ensureTray()` at start. `m` = "minimise": closes the TUI and leaves the tray. `q` = quit all (sends `quit`).

**Important decision:** the console window is not hidden (ShowWindow/SW_HIDE) because with **Windows
Terminal** as the default terminal it does not work reliably. So "minimise" = close the TUI, and the
tray reopens it with `wt -w new new-tab …` (or `CREATE_NEW_CONSOLE` without `wt`). Do not change this
without discussing it.

## Data sources
- VMs: `%APPDATA%\VMware\inventory.vmls` (`vmlistN.config`, `vmlistN.DisplayName`, `vmlistN.ParentID`)
  + `extra_vms` from the config + whatever `vmrun list` shows, minus `hidden_vms`.
- Library folders: entries with `Type = "2"` (UUID `folder:…`, config `folderN`); `ItemID` is their ID,
  `ParentID` = `0` means top level. Folders with no VMs are not shown.
- State: `on` if in `vmrun list`; `suspended` if there is a `*.vmss` in its folder; otherwise `off`.
- Config keys: `vmrun`, `ssh_user`, `ssh_users` (per VM, key = `vmKey(vmx)`: lower-case clean path),
  `extra_vms` (clones and added VMs: vmrun does not add clones to the Workstation library),
  `vm_parents` (vmKey -> tree folder ID, "" = top level; set by moving with `f` and for clones, which go in
  the original's folder; applied by `applyParents`), `hidden_vms` (removed from the list).
  Always write it with `updateConfig()` (load + change + atomic write).

## SSH
- Connect: `ssh user@ip` in a new tab (`wt`); the IP comes from `getGuestIPAddress`.
- Copy key: PowerShell script passed with `-EncodedCommand` (avoids quoting problems and `wt` taking `;`
  as its separator). Creates an ed25519 key if there is none and pipes it to `remoteAddKey`, which adds
  it to `authorized_keys` without duplicates. `ssh` asks for the password.

## Delete
- `d` opens a dialog: *Remove from the list* (adds to `hidden_vms`, files kept, back with `a`) or
  *Delete from disk* (`vmrun deleteVM`, needs a random 4-digit code typed (`newDeleteCode`) and the VM not running).

## Move
- `f` opens a dialog with the top level and every library folder (empty ones too, `folderOptions`).
  The choice is saved in `vm_parents`: **inventory.vmls is never written** (Workstation rewrites it and
  could lose or clash with our changes), so the move is only visible in this app and its tray menu.

## Releases and website
- Public repo `surikata3k/vm-manager`, licence GPL-3.0.
- **Commit messages: Conventional Commits in English** (`feat:`, `fix:`, `feat!:`…): release-please turns
  them into the release PR, the version number and `CHANGELOG.md`. Merging the release PR publishes the release;
  GoReleaser (`.goreleaser.yaml`, `.github/workflows/release.yml`) builds and uploads the zips + checksums.
- `.github/workflows/ci.yml`: gofmt, vet, tests and a GoReleaser snapshot on Windows.
- `site/` = landing page (static, no build), deployed by `.github/workflows/pages.yml`. Its terminal screenshot
  is real TUI output rendered to HTML; regenerate it if the look changes.
- Asset names are a contract between `.goreleaser.yaml`, `update.go` (`assetName`), `site/` and the README.

## Conventions
- vmrun calls never on the UI goroutine (Bubble Tea commands / goroutines) and always with a timeout.
- Subprocesses with `CREATE_NO_WINDOW` (`hideWindow`) so no console windows pop up.
- Guest commands (`getGuestIPAddress`, …) need VMware Tools / open-vm-tools.
- Never store passwords in plain text (not in config.json, not in history).
- Things that touch the machine are package variables (`vmrun`, `findVmrun`, `allVMsWithState`,
  `libraryFolders`, `openInNewTerminal`, `traySend`, `ensureTray`, paths) so tests can replace them.

## Tests
- `go test ./...`: the TUI is driven through `model.Update` with fakes (`setup()` in `helpers_test.go`);
  also config, inventory, clones, SSH script (parsed by PowerShell), `remoteAddKey` (with `sh`), icons.
- The tray menu and real vmrun calls **can only be tested on Windows with VMware**:
  ask Roger to check them and tell him what to look at.

## Status and to-do
- [x] Go version: TUI + tray, clones, SSH from the tray, SSH user per VM, copy key, coloured tray icons.
- [x] Tree of library folders, rows coloured by state, wider Name column, delete/add, clone from the tray.
- [x] Delete from disk asks for a random 4-digit code; move VMs between tree folders.
- [x] Details screen (enter); removed suspend/snapshot/revert and the path column.
- [x] Releases (release-please + GoReleaser), self-update, GitHub Pages landing page.
- [ ] Code signing (SmartScreen warns about unsigned .exe); winget/Scoop packages.
- [ ] Test on real Windows 11 (tray menu, folders and icons, `wt`, `vmrun`, clones, delete, copy key).
- [ ] Shortcut to start the tray when Windows starts (`shell:startup` folder).
- [ ] Avoid two TUIs open at once (now "Open manager" always opens a new one).
- [ ] Confirmation before a hard stop.
