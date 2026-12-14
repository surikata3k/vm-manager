"""
vmgestor.py — Gestor de màquines virtuals de VMware Workstation per terminal,
amb icona a la safata del sistema (Windows).

Ús:
    python vmgestor.py           Obre la interfície (i engega la icona de safata si no hi és)
    pythonw vmgestor.py --tray   Només la icona de safata

Dependències:
    pip install textual pystray pillow

Configuració opcional: %APPDATA%\\vmgestor\\config.json
    {
      "vmrun": "C:\\\\Program Files (x86)\\\\VMware\\\\VMware Workstation\\\\vmrun.exe",
      "ssh_user": "roger",
      "ssh_users": {"d:\\\\vms\\\\debian\\\\debian.vmx": "admin"},
      "extra_vms": ["D:\\\\VMs\\\\Debian\\\\Debian.vmx"]
    }
Les màquines es detecten automàticament de la biblioteca del Workstation
(%APPDATA%\\VMware\\inventory.vmls); "extra_vms" serveix per afegir-ne d'altres
(els clons que es fan des del gestor s'hi afegeixen sols).
"ssh_users" desa l'usuari SSH de cada màquina; es manté sol des del gestor.
"""

import base64
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import threading
from pathlib import Path

APPDATA = Path(os.environ.get("APPDATA", Path.home()))
CONFIG = APPDATA / "vmgestor" / "config.json"
INVENTORY = APPDATA / "VMware" / "inventory.vmls"
VMRUN_CANDIDATES = [
    r"C:\Program Files (x86)\VMware\VMware Workstation\vmrun.exe",
    r"C:\Program Files\VMware\VMware Workstation\vmrun.exe",
]
TRAY_PORT = 47821  # port local per comunicar la interfície amb la safata
NO_WINDOW = getattr(subprocess, "CREATE_NO_WINDOW", 0)
SCRIPT = str(Path(__file__).resolve())


# ───────────────────────── Funcions comunes ─────────────────────────

_config_lock = threading.Lock()


def load_config() -> dict:
    try:
        return json.loads(CONFIG.read_text(encoding="utf-8"))
    except Exception:
        return {}


def save_config(cfg: dict):
    CONFIG.parent.mkdir(parents=True, exist_ok=True)
    tmp = CONFIG.with_suffix(".tmp")
    tmp.write_text(json.dumps(cfg, indent=2, ensure_ascii=False), encoding="utf-8")
    os.replace(tmp, CONFIG)  # escriptura atòmica: mai queda un config.json a mitges


def update_config(change):
    """Llegeix la configuració, hi aplica change(cfg) i la desa."""
    with _config_lock:
        cfg = load_config()
        change(cfg)
        save_config(cfg)


def find_vmrun() -> str | None:
    cfg = load_config().get("vmrun")
    if cfg and Path(cfg).exists():
        return cfg
    found = shutil.which("vmrun")
    if found:
        return found
    for c in VMRUN_CANDIDATES:
        if Path(c).exists():
            return c
    return None


def vmrun(*args, timeout: int = 120) -> tuple[int, str]:
    exe = find_vmrun()
    if not exe:
        return 1, "No s'ha trobat vmrun.exe"
    try:
        r = subprocess.run(
            [exe, "-T", "ws", *args],
            capture_output=True, text=True, timeout=timeout, creationflags=NO_WINDOW,
        )
        return r.returncode, (r.stdout + r.stderr).strip()
    except subprocess.TimeoutExpired:
        return 1, "Temps d'espera esgotat"


def key(vmx: str) -> str:
    return os.path.normcase(os.path.normpath(vmx))


def discover_vms() -> list[tuple[str, str]]:
    """Retorna [(nom, ruta_vmx)] de la biblioteca del Workstation i de la configuració."""
    vms: dict[str, tuple[str, str]] = {}
    if INVENTORY.exists():
        entries: dict[str, dict] = {}
        for line in INVENTORY.read_text(encoding="utf-8", errors="ignore").splitlines():
            m = re.match(r'\s*(vmlist\d+)\.(\w+)\s*=\s*"(.*)"', line)
            if m:
                entries.setdefault(m[1], {})[m[2]] = m[3]
        for e in entries.values():
            vmx = e.get("config", "")
            if vmx.lower().endswith(".vmx") and Path(vmx).exists():
                vms[key(vmx)] = (e.get("DisplayName") or Path(vmx).stem, vmx)
    for vmx in load_config().get("extra_vms", []):
        if Path(vmx).exists():
            vms.setdefault(key(vmx), (Path(vmx).stem, vmx))
    return sorted(vms.values(), key=lambda t: t[0].lower())


def running_vms() -> set[str]:
    code, out = vmrun("list", timeout=30)
    if code:
        return set()
    return {key(l.strip()) for l in out.splitlines()[1:] if l.strip()}


def all_vms_with_state() -> list[tuple[str, str, str]]:
    """Retorna [(nom, vmx, estat)] amb estat = 'on' | 'susp' | 'off'."""
    vms = discover_vms()
    run = running_vms()
    known = {key(v) for _, v in vms}
    for r in run:  # màquines engegades que no són a la biblioteca
        if r not in known:
            vms.append((Path(r).stem, r))
    result = []
    for name, vmx in vms:
        if key(vmx) in run:
            st = "on"
        elif any(Path(vmx).parent.glob("*.vmss")):
            st = "susp"
        else:
            st = "off"
        result.append((name, vmx, st))
    return result


def list_snapshots(vmx: str) -> list[str]:
    code, out = vmrun("listSnapshots", vmx)
    return [l.strip() for l in out.splitlines()[1:] if l.strip()] if code == 0 else []


def open_in_new_terminal(args: list[str], title: str, new_window: bool = False):
    wt = shutil.which("wt")
    if wt:
        win = "new" if new_window else "0"
        subprocess.Popen([wt, "-w", win, "new-tab", "--title", title, *args])
    else:
        subprocess.Popen(args, creationflags=subprocess.CREATE_NEW_CONSOLE)


# ───────────────────────── Clons ─────────────────────────

INVALID_NAME = re.compile(r'[<>:"/\\|?*]')


def clone_target(vmx: str, name: str) -> Path:
    """El clon va en una carpeta germana de la de l'original: <pare>/<nom>/<nom>.vmx"""
    return Path(vmx).parent.parent / name / f"{name}.vmx"


def clone_vm(vmx: str, name: str, linked: bool, snapshot: str | None) -> tuple[int, str]:
    if not name or INVALID_NAME.search(name):
        return 1, "Nom no vàlid"
    dest = clone_target(vmx, name)
    if dest.parent.exists():
        return 1, f"Ja existeix la carpeta {dest.parent}"
    args = ["clone", vmx, str(dest), "linked" if linked else "full", f"-cloneName={name}"]
    if snapshot:
        args.append(f"-snapshot={snapshot}")
    code, out = vmrun(*args, timeout=3600)
    if code == 0:
        # vmrun no l'afegeix a la biblioteca del Workstation: el desem a extra_vms
        def add(cfg):
            extra = cfg.setdefault("extra_vms", [])
            if str(dest) not in extra:
                extra.append(str(dest))
        update_config(add)
        out = out or f"creat a {dest}"
    return code, out


# ───────────────────────── SSH ─────────────────────────

IP_RE = re.compile(r"\d{1,3}(\.\d{1,3}){3}")
USER_RE = re.compile(r"[A-Za-z0-9._-]+")
SSH_DIR = Path.home() / ".ssh"
KEY_NAMES = ["id_ed25519", "id_ecdsa", "id_rsa"]
# S'executa a la màquina: afegeix la clau (rebuda per stdin) sense duplicar-la.
REMOTE_ADD_KEY = (
    "umask 077; mkdir -p ~/.ssh; printf '\\n' >> ~/.ssh/authorized_keys; "
    "tr -d '\\r' >> ~/.ssh/authorized_keys; "
    "sort -u -o ~/.ssh/authorized_keys ~/.ssh/authorized_keys; "
    "chmod 700 ~/.ssh; chmod 600 ~/.ssh/authorized_keys"
)


def default_ssh_user() -> str:
    try:
        login = os.getlogin()
    except OSError:
        login = os.environ.get("USERNAME", "")
    return load_config().get("ssh_user") or login


def ssh_user_for(vmx: str) -> str:
    return load_config().get("ssh_users", {}).get(key(vmx)) or default_ssh_user()


def set_ssh_user(vmx: str, user: str):
    update_config(lambda cfg: cfg.setdefault("ssh_users", {}).update({key(vmx): user}))


def guest_ip(vmx: str) -> tuple[str | None, str]:
    """Retorna (ip, "") o (None, missatge d'error). Cal VMware Tools al convidat."""
    code, out = vmrun("getGuestIPAddress", vmx, "-wait", timeout=90)
    if code or not IP_RE.fullmatch(out):
        return None, out or "error"
    return out, ""


def ssh_connect(name: str, user: str, ip: str, new_window: bool = False):
    open_in_new_terminal(["ssh", f"{user}@{ip}"], f"SSH {name}", new_window)


def find_ssh_key() -> Path:
    """La primera clau pública que existeixi, o la ruta on se'n crearà una d'ed25519."""
    for n in KEY_NAMES:
        pub = SSH_DIR / f"{n}.pub"
        if pub.exists():
            return pub
    return SSH_DIR / f"{KEY_NAMES[0]}.pub"


def _ps(s: str) -> str:
    """Cadena literal de PowerShell."""
    return "'" + s.replace("'", "''") + "'"


def copy_key_script(user: str, ip: str) -> str:
    """Script de PowerShell que crea la clau si cal i la copia a la màquina.
    La contrasenya la demana ssh al terminal: el gestor no la veu mai."""
    pub = find_ssh_key()
    priv = pub.with_suffix("")
    return "\n".join([
        f"if (-not (Test-Path -LiteralPath {_ps(str(pub))})) {{",
        "  Write-Host 'No tens cap clau SSH: se''n crearà una de nova (ed25519).' -ForegroundColor Yellow",
        f"  New-Item -ItemType Directory -Force -Path {_ps(str(SSH_DIR))} | Out-Null",
        f"  ssh-keygen -t ed25519 -f {_ps(str(priv))}",
        "}",
        f"if (Test-Path -LiteralPath {_ps(str(pub))}) {{",
        f"  Write-Host {_ps(f'Copiant la clau a {user}@{ip}. Escriu la contrasenya de la màquina si te la demana.')}",
        f"  Get-Content -LiteralPath {_ps(str(pub))} | ssh {user}@{ip} {_ps(REMOTE_ADD_KEY)}",
        "  if ($LASTEXITCODE -eq 0) {",
        "    Write-Host 'Clau copiada. Ja et pots connectar sense contrasenya.' -ForegroundColor Green",
        "  } else {",
        "    Write-Host 'No s''ha pogut copiar la clau.' -ForegroundColor Red",
        "  }",
        "} else {",
        "  Write-Host 'No s''ha creat la clau.' -ForegroundColor Red",
        "}",
        "Read-Host 'Prem Retorn per tancar'",
    ])


def copy_ssh_key(name: str, user: str, ip: str, new_window: bool = False):
    # -EncodedCommand evita problemes de cometes (i que wt prengui els ';' per separadors)
    encoded = base64.b64encode(copy_key_script(user, ip).encode("utf-16-le")).decode()
    open_in_new_terminal(["powershell", "-NoProfile", "-EncodedCommand", encoded],
                         f"Clau SSH {name}", new_window)


def tray_send(cmd: str) -> bool:
    try:
        with socket.create_connection(("127.0.0.1", TRAY_PORT), timeout=0.5) as s:
            s.sendall(cmd.encode())
        return True
    except OSError:
        return False


def ensure_tray():
    if tray_send("ping"):
        return
    pyw = Path(sys.executable).with_name("pythonw.exe")
    exe = str(pyw) if pyw.exists() else sys.executable
    flags = NO_WINDOW | getattr(subprocess, "DETACHED_PROCESS", 0) \
        | getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0)
    subprocess.Popen([exe, SCRIPT, "--tray"], creationflags=flags, close_fds=True)


# ───────────────────────── Icona de safata ─────────────────────────

def run_tray():
    import pystray
    from PIL import Image, ImageDraw

    srv = socket.socket()
    try:
        srv.bind(("127.0.0.1", TRAY_PORT))
    except OSError:
        return  # ja hi ha una icona activa
    srv.listen()

    state = {"vms": []}

    def make_image(active: bool):
        img = Image.new("RGBA", (64, 64), (0, 0, 0, 0))
        d = ImageDraw.Draw(img)
        color = (46, 160, 67) if active else (120, 120, 120)
        d.rounded_rectangle((4, 8, 60, 46), radius=6, fill=color)
        d.rectangle((10, 14, 54, 40), fill=(20, 20, 20))
        d.rectangle((24, 48, 40, 54), fill=color)
        d.rectangle((16, 54, 48, 58), fill=color)
        return img

    def refresh():
        state["vms"] = all_vms_with_state()
        n = sum(1 for _, _, s in state["vms"] if s == "on")
        icon.icon = make_image(n > 0)
        icon.title = f"Gestor de VMs — {n} engegada(es)"
        icon.update_menu()

    def bg(*args):
        def task():
            vmrun(*args)
            refresh()
        return lambda: threading.Thread(target=task, daemon=True).start()

    def ssh_action(name, vmx, copy_key=False):
        """Connecta per SSH (o copia la clau) amb l'usuari desat per a la màquina."""
        def task():
            user = ssh_user_for(vmx)
            if not USER_RE.fullmatch(user or ""):
                icon.notify(f"Cap usuari SSH vàlid per a {name}. Indica'l des del gestor (tecla c).",
                            "Gestor de VMs")
                return
            ip, err = guest_ip(vmx)
            if not ip:
                icon.notify(f"No s'ha pogut obtenir la IP de {name}: {err}", "Gestor de VMs")
                return
            if copy_key:
                copy_ssh_key(name, user, ip, new_window=True)
            else:
                ssh_connect(name, user, ip, new_window=True)
        return lambda: threading.Thread(target=task, daemon=True).start()

    def open_ui():
        py = Path(sys.executable).with_name("python.exe")
        open_in_new_terminal([str(py), SCRIPT], "Gestor de VMs", new_window=True)

    def vm_items():
        marks = {"on": "●", "susp": "◐", "off": "○"}
        items = []
        for name, vmx, st in state["vms"]:
            on = st == "on"
            items.append(pystray.MenuItem(f"{marks[st]} {name}", pystray.Menu(
                pystray.MenuItem("Engega", bg("start", vmx, "nogui"), enabled=not on),
                pystray.MenuItem("Atura", bg("stop", vmx, "soft"), enabled=on),
                pystray.MenuItem("Suspèn", bg("suspend", vmx), enabled=on),
                pystray.Menu.SEPARATOR,
                pystray.MenuItem(f"Connecta per SSH ({ssh_user_for(vmx)})",
                                 ssh_action(name, vmx), enabled=on),
                pystray.MenuItem("Copia la clau SSH", ssh_action(name, vmx, copy_key=True),
                                 enabled=on),
                pystray.Menu.SEPARATOR,
                pystray.MenuItem("Obre al Workstation", bg("start", vmx, "gui")),
            )))
        if not items:
            items.append(pystray.MenuItem("(cap màquina trobada)", None, enabled=False))
        return items

    def quit_all():
        icon.stop()

    icon = pystray.Icon(
        "vmgestor", make_image(False), "Gestor de VMs",
        pystray.Menu(
            pystray.MenuItem("Obre el gestor", open_ui, default=True),
            pystray.Menu.SEPARATOR,
            pystray.MenuItem("Màquines", pystray.Menu(lambda: vm_items())),
            pystray.MenuItem("Actualitza", lambda: threading.Thread(target=refresh, daemon=True).start()),
            pystray.Menu.SEPARATOR,
            pystray.MenuItem("Surt", quit_all),
        ),
    )

    def serve():
        while True:
            conn, _ = srv.accept()
            with conn:
                cmd = conn.recv(64).decode(errors="ignore").strip()
            if cmd == "quit":
                icon.stop()
                break
            if cmd == "refresh":
                threading.Thread(target=refresh, daemon=True).start()

    def poll():
        import time
        while True:
            try:
                refresh()
            except Exception:
                pass
            time.sleep(15)

    threading.Thread(target=serve, daemon=True).start()
    threading.Thread(target=poll, daemon=True).start()
    icon.run()


# ───────────────────────── Interfície de terminal ─────────────────────────

def run_tui():
    from rich.text import Text
    from textual import work
    from textual.app import App, ComposeResult
    from textual.containers import Horizontal, Vertical
    from textual.screen import ModalScreen
    from textual.widgets import Button, DataTable, Footer, Header, Input, Label, Select

    class Prompt(ModalScreen):
        CSS = """
        Prompt { align: center middle; }
        #box { width: 70; height: auto; border: round $accent; padding: 1 2; background: $panel; }
        """
        BINDINGS = [("escape", "cancel", "Cancel·la")]

        def __init__(self, question: str, default: str = ""):
            super().__init__()
            self.question, self.default = question, default

        def compose(self) -> ComposeResult:
            with Vertical(id="box"):
                yield Label(self.question)
                yield Input(value=self.default)

        def on_input_submitted(self, event: Input.Submitted):
            self.dismiss(event.value.strip() or None)

        def action_cancel(self):
            self.dismiss(None)

    class CloneDialog(ModalScreen):
        CSS = """
        CloneDialog { align: center middle; }
        #box { width: 70; height: auto; border: round $accent; padding: 1 2; background: $panel; }
        #box Label { margin-top: 1; }
        #buttons { height: auto; margin-top: 1; align-horizontal: right; }
        #buttons Button { margin-left: 1; }
        """
        BINDINGS = [("escape", "cancel", "Cancel·la")]

        def __init__(self, vm_name: str, snaps: list[str]):
            super().__init__()
            self.vm_name, self.snaps = vm_name, snaps

        def compose(self) -> ComposeResult:
            with Vertical(id="box"):
                yield Label(Text(f"Clona {self.vm_name}", style="bold"))
                yield Label("Nom del clon:")
                yield Input(value=f"{self.vm_name} - clon", id="name")
                yield Label("Tipus:")
                yield Select([("Completa (còpia independent)", "full"),
                              ("Enllaçada (ocupa poc, depèn de l'original)", "linked")],
                             value="full", allow_blank=False, id="type")
                yield Label("A partir de:")
                yield Select([("Estat actual", "-")] + [(f"Instantània: {s}", s) for s in self.snaps],
                             value="-", allow_blank=False, id="snap")
                with Horizontal(id="buttons"):
                    yield Button("Clona", variant="primary", id="ok")
                    yield Button("Cancel·la", id="cancel")

        def on_button_pressed(self, event: Button.Pressed):
            if event.button.id == "ok":
                self.submit()
            else:
                self.dismiss(None)

        def on_input_submitted(self, event: Input.Submitted):
            self.submit()

        def submit(self):
            name = self.query_one("#name", Input).value.strip()
            linked = self.query_one("#type", Select).value == "linked"
            snap = self.query_one("#snap", Select).value
            snap = None if snap == "-" else snap
            if not name or INVALID_NAME.search(name):
                self.notify('El nom no pot estar buit ni tenir < > : " / \\ | ? *', severity="error")
                return
            if linked and not snap:
                self.notify("Un clon enllaçat s'ha de fer a partir d'una instantània", severity="error")
                return
            self.dismiss({"name": name, "linked": linked, "snapshot": snap})

        def action_cancel(self):
            self.dismiss(None)

    STATES = {
        "on": Text("● engegada", style="bold green"),
        "susp": Text("◐ suspesa", style="yellow"),
        "off": Text("○ aturada", style="dim"),
    }

    class VMGestor(App):
        TITLE = "Gestor de VMs VMware"
        BINDINGS = [
            ("e", "start", "Engega"),
            ("a", "stop", "Atura"),
            ("s", "suspend", "Suspèn"),
            ("r", "reset", "Reinicia"),
            ("f", "snapshot", "Instantània"),
            ("v", "revert", "Restaura"),
            ("n", "clone", "Clona"),
            ("i", "ip", "IP"),
            ("c", "ssh", "SSH"),
            ("k", "copy_key", "Clau SSH"),
            ("o", "gui", "Workstation"),
            ("u", "refresh", "Actualitza"),
            ("m", "minimize", "A la safata"),
            ("q", "quit_all", "Surt"),
        ]

        def compose(self) -> ComposeResult:
            yield Header()
            yield DataTable(cursor_type="row", zebra_stripes=True)
            yield Footer()

        def on_mount(self):
            self.vms: list[tuple[str, str, str]] = []
            self.query_one(DataTable).add_columns("Estat", "Nom", "Fitxer .vmx")
            if not find_vmrun():
                self.notify("No s'ha trobat vmrun.exe. Indica'n la ruta a config.json.",
                            severity="error", timeout=10)
            self.refresh_list()
            self.set_interval(10, self.refresh_list)

        # ── Llista ──
        @work(thread=True, exclusive=True, group="refresh")
        def refresh_list(self):
            vms = all_vms_with_state()
            self.call_from_thread(self._fill, vms)

        def _fill(self, vms):
            table = self.query_one(DataTable)
            row = table.cursor_row
            table.clear()
            self.vms = vms
            for name, vmx, st in vms:
                table.add_row(STATES[st], name, vmx)
            if vms:
                table.move_cursor(row=min(max(row, 0), len(vms) - 1))

        def selected(self):
            if not self.vms:
                self.notify("No hi ha cap màquina seleccionada", severity="warning")
                return None
            return self.vms[self.query_one(DataTable).cursor_row]

        @work(thread=True)
        def run_vm(self, label: str, *args, timeout: int = 120):
            code, out = vmrun(*args, timeout=timeout)
            msg = out or ("fet" if code == 0 else "error")
            self.call_from_thread(self.notify, f"{label}: {msg}",
                                  severity="information" if code == 0 else "error")
            self.call_from_thread(self.refresh_list)
            tray_send("refresh")

        # ── Accions ──
        def action_start(self):
            if vm := self.selected():
                self.notify(f"Engegant {vm[0]}…")
                self.run_vm("Engega", "start", vm[1], "nogui")

        def action_stop(self):
            if vm := self.selected():
                self.notify(f"Aturant {vm[0]}…")
                self.run_vm("Atura", "stop", vm[1], "soft")

        def action_suspend(self):
            if vm := self.selected():
                self.notify(f"Suspenent {vm[0]}…")
                self.run_vm("Suspèn", "suspend", vm[1])

        def action_reset(self):
            if vm := self.selected():
                self.run_vm("Reinicia", "reset", vm[1], "soft")

        def action_gui(self):
            if vm := self.selected():
                self.run_vm("Workstation", "start", vm[1], "gui")

        def action_refresh(self):
            self.refresh_list()

        def action_snapshot(self):
            vm = self.selected()
            if not vm:
                return

            def done(name):
                if name:
                    self.run_vm("Instantània", "snapshot", vm[1], name, timeout=600)

            self.push_screen(Prompt(f"Nom de la instantània per a {vm[0]}:"), done)

        def action_revert(self):
            if vm := self.selected():
                self.revert_worker(vm)

        @work(thread=True)
        def revert_worker(self, vm):
            snaps = list_snapshots(vm[1])
            if not snaps:
                self.call_from_thread(self.notify, f"{vm[0]} no té instantànies", severity="warning")
                return

            def done(name):
                if name:
                    self.run_vm("Restaura", "revertToSnapshot", vm[1], name, timeout=600)

            question = f"Instantànies de {vm[0]}: {', '.join(snaps)}\nQuina vols restaurar?"
            self.call_from_thread(self.push_screen, Prompt(question, snaps[-1]), done)

        def action_ip(self):
            if vm := self.selected():
                self.notify("Obtenint IP… (cal VMware Tools)")
                self.run_vm(f"IP de {vm[0]}", "getGuestIPAddress", vm[1], "-wait", timeout=90)

        # ── Clons ──
        def action_clone(self):
            if vm := self.selected():
                self.clone_dialog_worker(vm)

        @work(thread=True)
        def clone_dialog_worker(self, vm):
            snaps = list_snapshots(vm[1])

            def done(opts):
                if opts:
                    self.notify(f"Clonant {vm[0]}… (pot trigar uns minuts)")
                    self.clone_worker(vm, opts)

            self.call_from_thread(self.push_screen, CloneDialog(vm[0], snaps), done)

        @work(thread=True)
        def clone_worker(self, vm, opts):
            code, out = clone_vm(vm[1], opts["name"], opts["linked"], opts["snapshot"])
            self.call_from_thread(self.notify, f"Clona: {out or 'error'}",
                                  severity="information" if code == 0 else "error",
                                  timeout=10)
            self.call_from_thread(self.refresh_list)
            tray_send("refresh")

        # ── SSH ──
        def ask_ssh_user(self, vm, question: str, then):
            """Demana l'usuari (proposa el desat per a la VM), el desa i crida then(user)."""
            def done(user):
                if not user:
                    return
                if not USER_RE.fullmatch(user):
                    self.notify("Usuari no vàlid", severity="error")
                    return
                set_ssh_user(vm[1], user)
                then(user)

            self.push_screen(Prompt(question, ssh_user_for(vm[1])), done)

        def action_ssh(self):
            if vm := self.selected():
                self.ask_ssh_user(vm, f"Usuari SSH per a {vm[0]}:",
                                  lambda user: self.ssh_worker(vm, user, False))

        def action_copy_key(self):
            if vm := self.selected():
                self.ask_ssh_user(vm, f"Usuari de {vm[0]} on copiar la teva clau SSH:",
                                  lambda user: self.ssh_worker(vm, user, True))

        @work(thread=True)
        def ssh_worker(self, vm, user: str, copy_key: bool):
            self.call_from_thread(self.notify, "Obtenint IP…")
            ip, err = guest_ip(vm[1])
            if not ip:
                self.call_from_thread(self.notify, f"No s'ha pogut obtenir la IP: {err}",
                                      severity="error")
                return
            if copy_key:
                copy_ssh_key(vm[0], user, ip)
            else:
                ssh_connect(vm[0], user, ip)

        def action_minimize(self):
            ensure_tray()
            self.exit()

        def action_quit_all(self):
            tray_send("quit")
            self.exit()

    VMGestor().run()


if __name__ == "__main__":
    if "--tray" in sys.argv:
        run_tray()
    else:
        ensure_tray()
        run_tui()
