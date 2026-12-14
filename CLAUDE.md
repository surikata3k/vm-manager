# vmgestor — Gestor de VMs de VMware Workstation per terminal

## Context
- Autor: Roger. Treballa en **Windows 11** amb VMware Workstation; es connecta sovint per SSH a màquines Linux.
- **Tot en català**: textos de la interfície, missatges, comentaris i documentació.
- Respostes concises però amb el context necessari.

## Objectiu
Aplicació TUI per gestionar màquines virtuals del VMware Workstation des del terminal
(engegar, aturar, suspendre, reiniciar, instantànies, IP, SSH), amb una icona a la
safata del sistema per tenir-la sempre a mà.

## Stack
- Python 3.10+ · [Textual](https://textual.textualize.io/) (TUI) · `pystray` + `Pillow` (safata)
- Tot es fa a través de `vmrun.exe -T ws …` (ve amb el Workstation). Cap altra dependència de VMware.

## Arquitectura (actualment tot a `vmgestor.py`)
Dos processos independents que es comuniquen per un socket local (`127.0.0.1:47821`):

1. **Safata** (`pythonw vmgestor.py --tray`)
   - Sempre actiu, sense finestra. El `bind` del port fa d'instància única.
   - Refresca l'estat cada 15 s; menú amb accions per VM i "Obre el gestor".
   - Ordres pel socket: `ping`, `refresh`, `quit`.
2. **Interfície** (`python vmgestor.py`)
   - En arrencar crida `ensure_tray()`.
   - `m` = "minimitzar": tanca la TUI i deixa la safata. `q` = surt de tot (envia `quit`).

**Decisió important:** no s'amaga la finestra de consola (ShowWindow/SW_HIDE) perquè amb
**Windows Terminal** com a terminal per defecte no funciona de manera fiable. Per això
"minimitzar" = tancar la TUI, i la safata la torna a obrir amb `wt -w new new-tab …`
(o `CREATE_NEW_CONSOLE` si no hi ha `wt`). No canviar-ho sense comentar-ho.

## Fonts de dades
- VMs: `%APPDATA%\VMware\inventory.vmls` (claus `vmlistN.config` i `vmlistN.DisplayName`)
  + `extra_vms` de la configuració + les que surtin a `vmrun list`.
- Estat: `on` si surt a `vmrun list`; `susp` si hi ha algun `*.vmss` a la carpeta; si no, `off`.
- Configuració opcional: `%APPDATA%\vmgestor\config.json` (`vmrun`, `ssh_user`, `ssh_users`, `extra_vms`).
  - `ssh_users`: usuari SSH per VM, amb la clau `key(vmx)` (ruta normalitzada). El desa la TUI (`c`, `k`).
  - Els clons fets amb `n` s'afegeixen a `extra_vms` (vmrun no els posa a la biblioteca del Workstation).
  - S'escriu amb `update_config()` (lectura + canvi + escriptura atòmica).

## SSH
- Connexió: `ssh usuari@ip` en una pestanya nova (`wt`); la IP surt de `getGuestIPAddress`.
- Copiar la clau: script de PowerShell passat amb `-EncodedCommand` (evita problemes de cometes i que
  `wt` prengui els `;` per separadors). Crea una clau ed25519 si no n'hi ha i l'envia per stdin a
  `REMOTE_ADD_KEY`, que l'afegeix a `authorized_keys` sense duplicar-la. La contrasenya la demana `ssh`.

## Convencions
- Les crides a `vmrun` sempre fora del fil de la UI (`@work(thread=True)`) i amb `timeout`.
- Subprocessos amb `CREATE_NO_WINDOW` perquè no apareguin finestres de consola.
- Les ordres que necessiten el sistema convidat (`getGuestIPAddress`, etc.) requereixen VMware Tools / open-vm-tools.
- No desar mai contrasenyes en text pla (ni a config.json ni a l'historial).

## Proves
- `pytest` (vegeu `tests/`): proven la TUI sense pantalla amb `App.run_test()` i dades simulades
  (es fa monkeypatch de `all_vms_with_state` i `vmrun`).
- La safata i les crides reals a `vmrun` **només es poden provar a Windows amb VMware**:
  demana a Roger que ho comprovi i indica-li què ha de mirar.

## Estat i pendents
- [x] Primera versió funcional (TUI + safata), provada sense pantalla.
- [x] Clonar VMs, SSH des de la safata, usuari SSH per VM i copiar la clau (provat sense pantalla).
- [ ] Provar-ho a Windows 11 real (safata, `wt`, `vmrun`, clons, copiar la clau).
- [ ] Separar en mòduls (`vmrun.py`, `tray.py`, `tui.py`) quan creixi.
- [ ] Accés directe per arrencar la safata en iniciar Windows (carpeta `shell:startup`).
- [ ] Evitar dues TUI obertes alhora (ara, "Obre el gestor" sempre n'obre una de nova).
- [ ] Confirmació abans d'aturar en `hard` o restaurar instantànies.
