# Atelier

Self-hosted browser IDE sessions for R and Python: RStudio, VS Code and JupyterLab,
several at once per user, on a shared server. A replacement for Posit Workbench, built
alongside [forge](https://github.com/gkroken/forge) (replaces Package Manager) and
[Skald](https://github.com/gkroken/Skald) (replaces Connect).

**Status: working toward v1.** Sign-in (PAM, OIDC), sessions in all three IDEs, idle
suspension and resume, resource limits, the admin dashboard and image management all
run, and `scripts/smoke.sh` checks the v1 Definition of Done for two users, deny cases
included. What is left for v1 is in [`WORKPLAN.md`](WORKPLAN.md); the locked decisions,
with their reasons, are in [`docs/DECISIONS.md`](docs/DECISIONS.md).

**Installing** on an Ubuntu server: the `.deb` from
[Releases](https://github.com/gkroken/Atelier/releases) (or `scripts/build-deb.sh`),
then [`docs/install.md`](docs/install.md).

## How it works

- **One Go binary.** It handles sign-in (PAM or OIDC), launches sessions, proxies each
  session at `/s/<id>/`, and serves the home page and admin dashboard. Its state lives in
  PostgreSQL.
- **Every session is its own container** on a single Docker host. Images are pulled
  onto the host when an admin publishes them, so starting a session takes about 3–5
  seconds and never waits on a download.
- **Sessions run as you.** The container runs under your real Linux account ID (from
  the host's AD/SSSD), and only your home folder is mounted into it. All your sessions
  share that home, so a file saved in VS Code shows up at once in your RStudio session.
- **Idle sessions are suspended.** After an admin-set idle time the container is
  stopped to free memory, and it restarts when you resume. Your files are untouched.

```
Browser ──► Atelier (Go) ──► Docker host
             │  sign-in: PAM / OIDC, IDs from the OS      ┌──────────┬──────────┬──────────┐
             │  launcher · proxy /s/<id>/ · UI            │ RStudio  │ VS Code  │ Jupyter  │
             ▼                                            └────┬─────┴────┬─────┴────┬─────┘
          PostgreSQL                                           └── /home/<user> (host or NFS)
```

## Try it on a development machine

Needs Go, gcc, `libpam0g-dev`, Docker (your account in the `docker` group) and the
`postgres:16` image.

```bash
scripts/dev-db.sh        # PostgreSQL on 127.0.0.1:5433, data kept in a Docker volume
go build -o atelier ./cmd/atelier
./atelier -config deploy/config/atelier.dev.yaml
```

Open <http://localhost:8080/> and sign in as your own account with the password
Atelier prints at startup (development sign-in: no PAM, no real password, a new
password each start; refused beyond loopback). Sessions open on `sessions.localhost:8080`, which browsers send to this
machine without a DNS entry. A session mounts your real home folder. For a server,
start from [`deploy/config/atelier.example.yaml`](deploy/config/atelier.example.yaml).

A development copy can share a Docker host with an installed Atelier or with the
browser checks, as long as each has its own database. Each database has its own
instance ID, the session containers carry it, and at startup each Atelier settles
only its own containers.

## Session images

[`images/`](images/) has one Dockerfile per IDE: the IDE's upstream image plus your
site's CA certificates, package mirrors and time zone. Put the CA in
[`images/ca/`](images/ca/README.md) and run `scripts/build-images.sh` on the server; it
prints the `images:` section for `atelier.yaml`. Publishing an image there pulls it
onto the host before anyone can start a session from it.

The **VS Code** image is set up to work like Positron: R 4.5 with Posit's Ark kernel
through krarkode (a Console tab next to the Terminal, with a session picker and
new, restart and rename buttons; a "Session" side bar on the right with Variables,
Plots and Viewer, opened when a session starts; `View()` opens a data explorer tab;
help; Shiny apps in an editor tab, with a link to open them in a browser tab, and
the Viewer's "Open Viewer in Editor" for anything else that needs room; `browser()`
shows its `Browse[1]>` prompt in the Console; Quarto's
Run Cell sends R cells to the Console; the R workspace is saved on suspend and comes
back on resume), Python 3 with VS Code's Python extension and debugger (a
project's `.venv`, made with *Python: Create Environment*, is its Python from then on,
in the editor and in new terminals, through a suspend and in later sessions), and
Quarto rendering R and Python. Python runs in the Console too, next to R sessions:
the Console's "+" asks R or Python, Ctrl+Enter or Shift+Enter in a `.py` file runs the
line or statement there, Variables follows it, matplotlib figures go to Plots and
Plotly figures to the Viewer, `?name` prints help, and a pandas or polars DataFrame
or Series opens in the same data explorer as R's (`%view df`, or the table button in
Variables). The data explorer's **Code** turns its filters and sorting into code: dplyr
for R, pandas or polars for Python. Jupyter notebooks (`.ipynb`) run without the Jupyter
extension, as in Positron: Ark for an R notebook, ipykernel in the project's `.venv` for
a Python one, picked by itself; plots, tables and errors show in the notebook, and
saving keeps them. It uses the project's Python (its `.venv`) and offers to
install ipykernel into it, from the site's package mirror. Altair, Bokeh and other interactive
output go to the Viewer too (Altair needs `vl-convert-python` in the environment to
bundle its JavaScript). A Python session's objects are not saved on suspend (Positron
doesn't either). VS Code's built-in AI features are off by default. A web server
started in a terminal (`python -m http.server`, Streamlit, Quarto) is offered at its
`/proxy/<port>/` address with VS Code's "open in browser" notice; the kernels' own ports
are not, so the Ports view lists only what users started.
`R=0`, `PYTHON=0` or `QUARTO=0` leave a part out.

When R asks something and waits, VS Code answers as Positron does: `readline()` and
`menu()` read from the console, a password prompt (`keyring::key_set`,
`askForPassword`) opens a masked input box, and "save all" (`devtools::load_all()` and
friends) saves modified files. This comes from Atelier's fork of krarkode
([gkroken/krarkode](https://github.com/gkroken/krarkode)).

Quarto's *Run Cell* runs R cells only through the R extension and Python cells only
through the Jupyter extension, neither of which the image has. The image edits
Quarto's extension when it is built
([`images/code-server/quarto-cells.js`](images/code-server/quarto-cells.js)) so that
without them, R and Python cells go to the Console. A user who installs the real R or
Jupyter extension (for notebooks, say) gets Quarto's usual behaviour back: its cells go
to that extension.

It is built on the RStudio image's own base (`rocker/rstudio`), and both images share
one R environment ([`images/r-setup.sh`](images/r-setup.sh)): the same R on the same
Ubuntu, the system libraries common packages need (curl, OpenSSL, libxml2,
GDAL/GEOS/PROJ, ODBC, PostgreSQL, fonts…), and the same built-in packages. An R
package a user installs in one IDE, into their home folder, loads in the other.
`scripts/r-library-check.sh` checks that both ways; `scripts/r-packages-check.sh`
installs a list of packages, or everything a project uses, and loads each in both.

## Checks

```bash
scripts/check.sh          # fmt, vet, build and unit tests
scripts/db-test.sh        # tests against PostgreSQL
scripts/browser-check.sh  # sign in, start, open, suspend, resume, quit in Chromium
FLOWS=vscode scripts/browser-check.sh  # the VS Code image: R's data explorer and plots, Python venvs
FLOWS=shiny scripts/browser-check.sh   # a Shiny app runs and answers in RStudio and in VS Code
scripts/smoke.sh          # the v1 Definition of Done, two users, deny cases (~2 min)
scripts/sssd-check.sh     # password sign-in through SSSD and pam_sss, groups from the directory
scripts/oidc-check.sh     # single sign-on through Keycloak
scripts/r-library-check.sh  # R packages installed in RStudio load in VS Code, and back
scripts/r-packages-check.sh [list|project]  # a project's R packages install and load in both
scripts/build-deb.sh      # the Ubuntu package, in dist/
scripts/deb-check.sh      # install, upgrade, remove and purge it on a systemd stand-in
```

Each prints one line on success and only failures otherwise; full logs go to `.logs/`.

## Documentation

| | |
|---|---|
| [`WORKPLAN.md`](WORKPLAN.md) | Scope, v1 features, spine of work items, open questions |
| [`docs/install.md`](docs/install.md) | Installing Atelier on your server: Docker, PostgreSQL, TLS, AD through SSSD, single sign-on, firewall, images, upgrades |
| [`docs/implementation.md`](docs/implementation.md) | How Atelier is built: components, request path, session life, idle, images, security invariants |
| [`docs/DECISIONS.md`](docs/DECISIONS.md) | Architecture decisions and why |
| [`docs/design/`](docs/design/) | Schema, idle detection, UI spec |
| [`docs/research/workbench.md`](docs/research/workbench.md) | How Workbench works, and session startup timings |
| [`docs/research/positron.md`](docs/research/positron.md) | Positron licensing and the paths we have |
| [`CLAUDE.md`](CLAUDE.md) | Guidance for Claude Code in this repo |

## License

[Apache License 2.0](LICENSE). Third-party parts and their licences are listed in
[`NOTICE`](NOTICE).
