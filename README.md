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

<p align="center"><img src="docs/screenshots/new-session.png" width="480" alt="Atelier's New session dialog: VS Code, JupyterLab or RStudio, an image, resources, a name and a folder"></p>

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
only its own containers. A database restored from another Atelier's dump keeps that
one's ID: give the copy its own before starting it,
`UPDATE instance SET id = replace(gen_random_uuid()::text, '-', '');`.

## Session images

[`images/`](images/) has one Dockerfile per IDE: the IDE's upstream image plus your
site's CA certificates, package mirrors and time zone. Put the CA in
[`images/ca/`](images/ca/README.md) and run `scripts/build-images.sh` on the server; it
prints the `images:` section for `atelier.yaml`. Publishing an image there pulls it
onto the host before anyone can start a session from it.

The **VS Code** image is set up to work like Positron, through Atelier's fork of
krarkode ([gkroken/krarkode](https://github.com/gkroken/krarkode)) and Posit's Ark
kernel:

![VS Code in Atelier: an R script, R's Console tab, and the Session side bar with Variables and a plot](docs/screenshots/vscode-r.png)

- **R 4.5 in a Console** tab next to the Terminal, with a session picker and new,
  restart and rename buttons. Ctrl+Enter runs the line or statement. A **Session** side
  bar on the right holds Variables, Plots and Viewer. Help works.
- **Python in the same Console**, next to R sessions (the "+" asks which). A
  project's `.venv`, made with *Python: Create Environment*, is its Python from then
  on: in the editor, in new terminals, through a suspend and in later sessions.
  Variables follows it, matplotlib figures go to Plots, Plotly, Altair and Bokeh to
  the Viewer (Altair needs `vl-convert-python` to bundle its JavaScript), and `?name`
  prints help. VS Code's Python extension and debugger are there too.
- **A data explorer** for R data frames (`View()`) and pandas or polars DataFrames
  and Series (`%view df`, or the table button in Variables): sort, filter, column
  stats, export. Its **Code** button turns the filters and sorting into dplyr,
  pandas or polars code.

  ![The data explorer: mtcars sorted by mpg](docs/screenshots/data-explorer.png)

- **Jupyter notebooks** (`.ipynb`) run without the Jupyter extension: Ark for an R
  notebook, ipykernel in the project's `.venv` for a Python one (offered for install
  from the site's package mirror), picked by itself. Plots, tables and errors show in
  the notebook and are saved with it. Interrupt, Restart and `input()` work. While a
  notebook is the active editor, Variables shows its variables (its name in the
  view's title), and the Console session's again when a script is in front. An R
  notebook starts the project's R, as a new Console session does.

  ![An R notebook: a model's coefficients and a plot inline](docs/screenshots/notebook.png)

- **A Connections pane** in the Session side bar lists R's open database connections
  without help from the code that made them: a DBI connection or pool in the global
  environment shows by itself, named after its variable, even when a package's
  function made it and returned it. Schemas, tables, views and columns open on demand
  (from the catalog for PostgreSQL and Oracle); Preview opens a table in the data
  explorer, and its dplyr code or `SELECT` can be copied. `dbDisconnect()` takes it out.

  ![Connections: a PostgreSQL connection made inside a function, open to a table's columns, with the table previewed in the data explorer](docs/screenshots/connections.png)

- **R's debugger** in VS Code's debug UI, as in Positron: breakpoints in R files (F9),
  `browser()`, `debug()` and `debugonce()`. When R stops, the line is marked and Run
  and Debug shows the call stack and each frame's variables; the toolbar steps,
  continues or stops, and the steps show in the Console as R's own `n`, `s`, `c`.
  Breakpoints work in code run with Ctrl+Enter and in `source()`. No toolbar while R
  just runs. Errors and Warnings in Breakpoints stop R where they happen.

  ![R stopped at a breakpoint: line 4 marked, the function's variables and call stack in Run and Debug, and `n` at the Browse prompt in the Console](docs/screenshots/debugger.png)

- **R package development**: testthat tests in the Test Explorer, each `test_that()`,
  `describe()` and `it()` with a run button in the gutter. Tests run in an R process of
  their own, so the Console's session is left alone, and devtools isn't needed. Any
  single test runs alone, and failures show at their line with the message. RStudio's
  package keys work in an R file's editor and in the Console: Load All (Ctrl+Shift+L),
  Document (Ctrl+Shift+D), Test (Ctrl+Shift+T), Check (Ctrl+Shift+E) and Install
  (Ctrl+Shift+B). They are also in an **R Package** menu on the editor's title bar.
  Check puts R CMD check's notes, warnings and errors in Problems, at the line they
  name. Install reloads the package in the running session, so your objects stay.
  "Open Test File" goes from `R/x.R` to its tests and back, and sets testthat up when a
  package has none. In a browser tab, Ctrl+Shift+T reopens a closed tab instead; use
  the menu, or Ctrl+; A.

  ![testthat in the Test Explorer: passed, failed, errored and skipped tests, nested describe() and it(), and failures at their lines](docs/screenshots/testthat.png)

- **Background jobs**, as in RStudio: *R: Source as Background Job* (the editor's run
  menu, or right-click an .R file) runs a script in its own R, so the Console stays
  free. It can start with a copy of the Console's objects and copy its own back when it
  succeeds. Jobs are listed in a Background Jobs view in the Session side bar, each
  with its output in a terminal of its own, and keep running through a browser reload.
  Packages that report progress through rstudioapi's job functions show it there too.
- **R versions**: the status bar shows the running R's version. Clicking it picks
  another R for the project and starts a session on it; the project keeps that choice,
  in your home, through reloads and new sessions.
  A project whose `renv.lock` records an installed R version starts that one. The
  image has one R; `R_EXTRA_VERSIONS="4.4.3 4.3.3"` adds Posit's builds of those
  versions in `/opt/R/<version>` when it is built, each with the image's R settings
  and its own user library.
- **Shiny apps** open in an editor tab beside the code, with a link to open them in a
  browser tab. The Viewer's "Open Viewer in Editor" gives anything else room.
- **Quarto** renders R and Python, and its *Run Cell* sends R and Python cells to the
  Console.
- **Web servers** started in a terminal (`python -m http.server`, Streamlit, Quarto)
  are offered at their `/proxy/<port>/` address. The kernels' own ports are not, so
  the Ports view lists only what users started.
- **When R asks something and waits**, VS Code answers as Positron does: `readline()`
  and `menu()` read from the console, a password prompt (`keyring::key_set`,
  `askForPassword`) opens a masked input box, and "save all" (`devtools::load_all()`
  and friends) saves modified files.
- **Suspend and resume:** the R workspace is saved on suspend and comes back on
  resume. A Python session's objects are not (Positron doesn't save them either).

VS Code's built-in AI features are off by default. `R=0`, `PYTHON=0` or `QUARTO=0`
leave a part out when the image is built.

Quarto's *Run Cell* normally runs R cells only through the R extension, and Python
cells only through the Jupyter extension. The image has neither, so it edits Quarto's
extension when it is built
([`images/code-server/quarto-cells.js`](images/code-server/quarto-cells.js)) to send
those cells to the Console instead. A user who installs the real R or Jupyter
extension gets Quarto's usual behaviour back: its cells go to that extension. That is
not needed for notebooks, which run without it.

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
FLOWS=vscode scripts/browser-check.sh  # the VS Code image: Console, data explorer and Code, plots, venvs, notebooks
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
