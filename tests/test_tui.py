"""Proves de la interfície sense pantalla, amb dades simulades."""
import base64
import json

import pytest

import vmgestor

FAKE_VMS = [("Ubuntu", "C:/VMs/u.vmx", "on"), ("Debian", "C:/VMs/d.vmx", "off")]


@pytest.fixture(autouse=True)
def config_temporal(tmp_path, monkeypatch):
    """Cap prova no ha de tocar el config.json real."""
    cfg = tmp_path / "vmgestor" / "config.json"
    monkeypatch.setattr(vmgestor, "CONFIG", cfg)
    return cfg


@pytest.fixture
def calls(monkeypatch):
    """Registra les crides a vmrun i als terminals nous."""
    rec = {"vmrun": [], "terminal": []}

    def fake_vmrun(*args, **kw):
        rec["vmrun"].append(args)
        if args[0] == "getGuestIPAddress":
            return 0, "192.168.1.50"
        return 0, "Total snapshots: 1\nbase"

    monkeypatch.setattr(vmgestor, "vmrun", fake_vmrun)
    monkeypatch.setattr(vmgestor, "open_in_new_terminal",
                        lambda args, title, new_window=False: rec["terminal"].append(args))
    return rec


@pytest.fixture
def app(monkeypatch, calls):
    monkeypatch.setattr(vmgestor, "all_vms_with_state", lambda: list(FAKE_VMS))
    monkeypatch.setattr(vmgestor, "find_vmrun", lambda: "vmrun.exe")
    monkeypatch.setattr(vmgestor, "tray_send", lambda cmd: True)

    captured = {}
    import textual.app

    def fake_run(self):
        captured["app"] = self

    monkeypatch.setattr(textual.app.App, "run", fake_run)
    vmgestor.run_tui()
    return captured["app"]


async def type_text(pilot, text):
    pilot.app.screen.query_one("Input").value = ""
    await pilot.press(*list(text), "enter")
    await pilot.pause(0.5)


# ── Interfície ──

@pytest.mark.asyncio
async def test_llista_vms(app):
    async with app.run_test() as pilot:
        await pilot.pause(0.5)
        assert app.query_one("DataTable").row_count == 2


@pytest.mark.asyncio
async def test_restaurar_obre_dialeg(app):
    async with app.run_test() as pilot:
        await pilot.pause(0.5)
        await pilot.press("down", "v")
        await pilot.pause(0.5)
        assert type(app.screen).__name__ == "Prompt"


@pytest.mark.asyncio
async def test_clonar_obre_dialeg(app):
    async with app.run_test(size=(120, 40)) as pilot:
        await pilot.pause(0.5)
        await pilot.press("down", "n")
        await pilot.pause(0.5)
        assert type(app.screen).__name__ == "CloneDialog"
        assert app.screen.snaps == ["base"]


@pytest.mark.asyncio
async def test_clonar_des_del_dialeg(app, calls, monkeypatch):
    monkeypatch.setattr(vmgestor, "clone_vm",
                        lambda *a: calls["vmrun"].append(("clone_vm", *a)) or (0, "fet"))
    async with app.run_test(size=(120, 40)) as pilot:
        await pilot.pause(0.5)
        await pilot.press("n")
        await pilot.pause(0.5)
        app.screen.query_one("#snap").value = "base"
        await type_text(pilot, "Clon1")
        await pilot.pause(0.5)
    assert ("clone_vm", "C:/VMs/u.vmx", "Clon1", False, "base") in calls["vmrun"]


@pytest.mark.asyncio
async def test_ssh_desa_usuari_per_vm(app, calls):
    async with app.run_test() as pilot:
        await pilot.pause(0.5)
        await pilot.press("c")
        await pilot.pause(0.5)
        await type_text(pilot, "admin")
        await pilot.pause(0.5)
    assert vmgestor.ssh_user_for("C:/VMs/u.vmx") == "admin"
    assert ["ssh", "admin@192.168.1.50"] in calls["terminal"]


@pytest.mark.asyncio
async def test_ssh_proposa_usuari_desat(app):
    vmgestor.set_ssh_user("C:/VMs/u.vmx", "roger")
    async with app.run_test() as pilot:
        await pilot.pause(0.5)
        await pilot.press("c")
        await pilot.pause(0.5)
        assert app.screen.query_one("Input").value == "roger"


@pytest.mark.asyncio
async def test_copiar_clau_obre_powershell(app, calls):
    async with app.run_test() as pilot:
        await pilot.pause(0.5)
        await pilot.press("k")
        await pilot.pause(0.5)
        await type_text(pilot, "admin")
        await pilot.pause(0.5)
    args = calls["terminal"][-1]
    assert args[:3] == ["powershell", "-NoProfile", "-EncodedCommand"]
    script = base64.b64decode(args[3]).decode("utf-16-le")
    assert "ssh admin@192.168.1.50" in script


# ── Funcions comunes ──

def test_usuari_per_defecte_i_per_vm(config_temporal):
    vmgestor.save_config({"ssh_user": "general"})
    assert vmgestor.ssh_user_for("C:/VMs/u.vmx") == "general"
    vmgestor.set_ssh_user("C:/VMs/u.vmx", "propi")
    assert vmgestor.ssh_user_for("C:/VMs/U.vmx".lower()) == "propi"
    assert vmgestor.ssh_user_for("C:/VMs/d.vmx") == "general"
    assert json.loads(config_temporal.read_text(encoding="utf-8"))["ssh_user"] == "general"


def test_clonar_crida_vmrun_i_desa_a_extra_vms(calls, tmp_path):
    vmx = tmp_path / "VMs" / "Ubuntu" / "Ubuntu.vmx"
    code, _ = vmgestor.clone_vm(str(vmx), "Prova", linked=True, snapshot="base")
    dest = tmp_path / "VMs" / "Prova" / "Prova.vmx"
    assert code == 0
    assert calls["vmrun"][-1] == ("clone", str(vmx), str(dest), "linked",
                                  "-cloneName=Prova", "-snapshot=base")
    assert str(dest) in vmgestor.load_config()["extra_vms"]


def test_clonar_rebutja_noms_i_carpetes_existents(calls, tmp_path):
    vmx = tmp_path / "VMs" / "Ubuntu" / "Ubuntu.vmx"
    assert vmgestor.clone_vm(str(vmx), "a/b", False, None)[0] == 1
    (tmp_path / "VMs" / "Existeix").mkdir(parents=True)
    assert vmgestor.clone_vm(str(vmx), "Existeix", False, None)[0] == 1
    assert calls["vmrun"] == []


def test_script_clau_escapa_cometes():
    script = vmgestor.copy_key_script("admin", "10.0.0.2")
    # la comanda remota va entre cometes simples de PowerShell, amb les internes doblades
    assert "tr -d ''\\r''" in script
    assert "ssh-keygen -t ed25519" in script
