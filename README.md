# vmgestor

Gestor de màquines virtuals de VMware Workstation per terminal, amb icona a la safata (Windows 11).

## Instal·lació
```powershell
python -m venv .venv
.venv\Scripts\activate
pip install -r requirements.txt
```

## Ús
```powershell
python vmgestor.py
```

| Tecla | Acció | Tecla | Acció |
|---|---|---|---|
| e | Engega (sense finestra) | i | IP |
| a | Atura | c | SSH en una pestanya nova |
| s | Suspèn | o | Obre al Workstation |
| r | Reinicia | u | Actualitza |
| f | Crea una instantània | m | Minimitza a la safata |
| v | Restaura una instantània | q | Surt (també de la safata) |
| n | Clona (completa o enllaçada) | k | Copia la teva clau SSH a la màquina |

- **SSH:** el gestor recorda l'usuari de cada màquina (el darrer que hi has fet servir amb `c` o `k`).
- **Clau SSH (`k`):** si no tens cap clau, en crea una d'ed25519; després la copia a `~/.ssh/authorized_keys`
  de la màquina. La contrasenya te la demana `ssh` al terminal: el gestor no la veu ni la desa.
- **Safata:** cada màquina engegada té "Connecta per SSH" i "Copia la clau SSH" amb l'usuari desat.
- **Clons:** es creen en una carpeta germana de l'original (`<carpeta pare>\<nom>\<nom>.vmx`) i s'afegeixen
  a `extra_vms` perquè surtin a la llista. Un clon enllaçat s'ha de fer a partir d'una instantània.

## Proves
```powershell
pip install -r requirements-dev.txt
pytest
```
