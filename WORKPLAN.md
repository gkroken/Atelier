# Atelier — Workplan

A self-hosted replacement for Posit Workbench: browser IDE sessions (RStudio, VS Code,
JupyterLab) for many users on a shared server. Decisions referenced as ADR-NNNN are in
[`docs/DECISIONS.md`](docs/DECISIONS.md) and are locked; a track that finds one wrong
stops and escalates.

Status legend: `[ ]` todo · `[~]` in progress · `[x]` done

**Current status (2026-11-29):** spines #0, #1, #1b, #3, #4, #5, #6, #7, #8, #9 and #10 done; #2 done
except trying OIDC against a real provider (the user is fine leaving that); idle
suspension is on for RStudio, JupyterLab and VS Code, with Keep running and the cap on
programs left running. The VS Code site image runs R (Ark, krarkode), Python and Quarto
the Positron way, with VS Code's built-in AI off. A link deep into a session survives
sign-in, and through Resume. The home page updates live, with dialogs. VS Code matches
Positron for R's data viewer and plots and Python environments per project.
Installing: `apt install ./atelier_*.deb` (#11) and docs/install.md; the code:
docs/implementation.md. **Left for v1:** a few small review notes, and what only the
work server can show: sign-in against the real AD (SSSD) and OIDC provider
(scripts/sssd-check.sh and scripts/oidc-check.sh check both against stand-ins), the
bare-metal firewall run, the package on a real Ubuntu server (scripts/deb-check.sh
checks it on a stand-in), and the start-time re-measure.

---

## 1. Definition of Done for v1

v1 is reached when **all** of the following hold:

- A user signs in with their Windows username and password (PAM), or through OIDC when
  that is switched on, and lands on a home page listing their sessions.
- They start an RStudio, VS Code or JupyterLab session from the New Session dialog,
  choosing an image and a resource profile, and it opens in **under 6 s** from an image
  already on the host. Median measured over 20 starts.
- Every session runs as the user's real account ID, sees only that user's home folder, and
  a file written in one session appears in another of theirs without a reload.
- A user runs at least three sessions at once, closes the browser, and rejoins them all
  from another device.
- An idle session is suspended after the admin-set timeout, frees its memory, and resumes
  with its files intact.
- An admin sees every session (user, image, CPU/RAM, age), can suspend or kill any of
  them, manages images and profiles, and a user cannot exceed their profile or their
  session cap.
- An end-to-end smoke script passes for two users and asserts the **deny** cases: user A
  cannot reach user B's session URL, home folder or session list.

## 2. Guiding principles

1. **Build the irreversible things first.** Session identity and URL shape, how account
   IDs are resolved, the home-folder mount layout and the database schema are expensive
   to change once people have sessions. The UI is cheap to change.
2. **Measure startup, don't assume it.** The timings in
   `docs/research/workbench.md` are estimates. Spine #0 measures them; every later change
   that touches the start path re-measures.
3. **One backend interface.** The launcher talks to Docker through an interface narrow
   enough that a Kubernetes backend is an added implementation, not a rewrite (ADR-0003).
4. **No runtime dependency on forge or Skald** in v1 (ADR-0011).
5. **Deny cases get tests.** Every authorization decision has a test that asserts it
   refuses.

## 3. v1 scope

**In:**

- Home page: running and suspended sessions; start, rejoin, suspend, quit; several at once.
- New Session dialog: IDE, image, resource profile, optional name and working folder.
- Sessions survive the browser closing.
- Suspend idle sessions after an admin-set timeout; one click resumes.
- Admin dashboard: all sessions, kill/suspend, images, profiles.
- Limits: resource profiles granted per AD group, and a session cap per user.
- Image management: register an image, pull it when published, retire it without
  breaking running sessions.
- Sign-in: PAM and OIDC (ADR-0005).

**Later (not v1):**

- Publish to Skald from a session
- Background jobs (like Workbench Jobs)
- SSH into sessions, for Positron Desktop or VS Code Desktop (ADR-0012)
- Kubernetes backend and multiple hosts
- A pool of pre-started containers, only if measured startup times turn out to bother people
- Shared project folders, Git credential helper
- Our own VS Code extension with Positron-style panes (ADR-0012)

## 4. Session lifecycle

```
Start (pre-pulled image)                                             about 3–5 s total
  Click ─► Create container ─► Start + mount home ─► IDE boots ─► Browser loads
   0 s        +0.3 s              +0.5 s              +1–2.5 s       +1–1.5 s

States
  Running ──idle timeout──► Suspended ──quit──► Removed
     ▲                         │                   ▲
     └────────resume───────────┘                   │
     └──────────────quit, or admin kills it────────┘
```

- **Suspended** = container stopped and kept; memory freed. RStudio saves the R
  workspace to disk first. code-server and JupyterLab come back with files and settings,
  but anything held only in memory is gone.
- **Removed** = container deleted. Files in the home folder stay. `apt` installs made
  inside a session are lost; R and Python packages in the home folder stay, kept in one
  library folder per image so a package built for one image cannot break another.

## 5. Spine

Dependency-ordered. Each item lists what "done" means.

- [x] **#0 Startup spike.** Go launcher starts an RStudio container as a given account ID
  with that user's home bind-mounted; reverse proxy at `/s/<id>/`, websockets included.
  *Done:* click-to-IDE time measured (20 starts, median and p95) and recorded here; a file
  written in a second container appears in the first; sessions join the ICC-off session
  network (ADR-0015) and a live test shows one session can't connect to another.

  **Measured 2026-11-07** (`ATELIER_DOCKER_LIVE=1 ATELIER_BENCH=20 scripts/test.sh -run
  TestLiveStartupBench ./internal/launcher/`): 20 RStudio starts in a row from
  `rocker/rstudio:4.5` already on the host (RStudio 2026.04.0, R 4.5.3), each timed from
  the call to Start (the click), through the proxy, one scratch home for all 20:

  | Until | Median | p95 | Max |
  |---|---|---|---|
  | rserver passes its health check | 1.24 s | 1.99 s | 2.53 s |
  | main page loaded through `/s/<id>/` | 1.25 s | 1.99 s | 2.54 s |
  | R session up (client_init returned): the IDE is usable | **3.06 s** | **4.58 s** | 5.83 s |

  Not included: the browser parsing and rendering RStudio's JavaScript. Host: the
  developer's WSL2 machine (AMD Ryzen 9 7950X3D, 32 threads, 30 GB, kernel
  6.18.54.1-microsoft-standard-WSL2, Docker 29.9.3, overlayfs, cgroup v2), mostly idle
  (load 0.6). **Owed:** the same 20 starts on the work server, and a check in a real
  browser (`code_review/user-checks/startup-on-work-server.md`).

  Shared home: `TestLiveFileFromSecondSessionSeenInFirst` starts two sessions for one
  account through the launcher; an inotify watch on the home in the first sees a file the
  second writes (0.28 s after the second session was started), which is what RStudio's
  file pane relies on (ADR-0007). Websockets through the proxy are tested against a raw
  upgrade echo (`internal/proxy`); RStudio's own websocket use isn't exercised yet.
- [x] **#1 Same spike for code-server and JupyterLab.** *Done:* all three IDEs behind the
  proxy with no IDE-specific hacks outside one per-IDE definition file (ADR-0008); a live
  test exchanges websocket messages with a real IDE through the launcher and proxy, for
  example JupyterLab's kernel channel (atelier-b5a2831-N1).

  **Done 2026-11-07:** `internal/ide` has `rstudio.go`, `codeserver.go` and `jupyter.go`;
  nothing in the launcher, proxy, backend or session packages names an IDE. (The proxy's
  list of client identity headers to strip includes `X-RStudio-Username`, as a deny-list
  entry, not behaviour.) Live tests through the launcher and proxy on the dev host:
  RStudio (main page, client_init), code-server (workbench page, an asset under the
  prefix, websocket 101), and JupyterLab (`/lab`, a Python kernel started over REST, and a
  `kernel_info_request` answered over the kernel's websocket channel). Healthy after
  about 1.2 s (RStudio median), 0.5 s (code-server) and 1.1 s (JupyterLab), single runs
  for the latter two. Not yet checked in a real browser.
- [x] **#1b Config file** (ADR-0018). `atelier.yaml`: hostnames, listen address, sign-in,
  Docker; loaded strictly, `${NAME}` secrets from the environment, `-config-check`, a JSON
  schema and a worked example. *Done:* tests for an unknown key, an unset variable, a
  missing required field and a bad value, each refused with a message naming the key;
  the example passes `-config-check`; the schema and the Go structs can't drift (a test).
- [~] **#2 Identity.** (2a PAM check + account lookup, TLS, 2b sign-in (main/sessions hosts, tickets, rate limits, dev sign-in) done; 2c OIDC sign-in done (provider package and web sign-in; tried only against a fake provider, not yet a real Keycloak/Entra); 2d firewall: rules, unit and tests in deploy/firewall; verified 2026-11-28 in a privileged container running systemd, its own Docker and nftables (verify-host.sh: every check passes with rocker/rstudio:4.5; the table survives `systemctl reload` and `restart` of nftables; a hand `nft flush ruleset` is undone by the check timer in about 52 s; a deliberate stop stays stopped). A bare-metal run is still owed.) PAM sign-in through `pam_sss` as the `atelier` account (ADR-0017), account ID and groups from the OS (`getpwnam`,
  `getgrouplist`); OIDC sign-in mapping `preferred_username` to the same lookup.
  *Done:* tests for unknown user, disabled user, wrong password, user without an account
  ID; user A denied user B's session. Host firewall rules for the session network
  (ADR-0015 table): only the Atelier process can open connections to sessions, and
  sessions can't open connections to the host or to other containers' published ports.
  Live deny tests: from another host account to a session, from a session to a port
  published on the host, and from a session to a service on the host's 0.0.0.0.
  Main-host endpoints refuse cross-origin writes (ADR-0016 amendment): a POST with a
  valid cookie and `Origin: https://<sessions host>` or `Sec-Fetch-Site: same-site` is
  refused, with a test. Every request whose Host isn't the configured main or sessions
  host (ADR-0016) is refused before routing, against DNS rebinding, with a test
  (atelier-bfa99dc-F1). Session ownership uses the canonical name `getpwnam` returns
  (`pw_name`), never what the user typed: a test signs in to one account under two
  spellings (`alice`, `ALICE` or `alice@corp`) and sees one session list
  (atelier-3b90b60-N3).
- [x] **#3 Schema.** (Plan in `docs/design/schema.md`, accepted 2026-11-28: profiles,
  grants, images and caps stay in `atelier.yaml`, read-only in the UI; pgx v5; ended
  sessions and events kept 400 days by default, configurable; sign-ins persist as token
  hashes. Done 2026-11-28: migrations 0001-0003, the database config, sessions stored
  and reconciled on startup with a live restart test, shutdown leaves sessions running;
  sign-ins persisted and re-checked against the OS on restart; the audit log (sign-in,
  refusals, sign-out, session start/fail/quit, reconcile) and the daily retention
  prune.) PostgreSQL schema for accounts, sessions, image pulls, logins, events;
  migrations. *Done:* migrations run forward from empty; schema reviewed before anything
  depends on it. On startup Atelier reconciles containers labelled `atelier.session` with
  the stored sessions: it adopts the known ones and removes the rest, including a
  container from a crash between create and registration. A live test kills and restarts
  Atelier and finds its sessions listed and no orphans (atelier-3b90b60-N2).
- [x] **#4 Home page and New Session dialog.** (2026-11-28, first slice, to ui-spec §2,
  §5.2-5.4 without JavaScript: the dashboard with Running and Suspended sections, state
  in words, the actions the availability table allows; a New Session page choosing the
  IDE; confirmation pages for Suspend and Quit naming what is kept. Since: sizes and the
  cap (#6); session names (at start, Rename) and who suspended a session, migration
  0004; the start folder, migration 0005, checked live in all three IDEs. The image
  choice came with #7's catalogue; deep links through sign-in and Resume (2026-11-29). Live updates and dialogs
  (2026-11-29): one same-origin script, internal/web/assets/atelier.js, on the dashboard
  and the admin overview: lists follow changes within 5 s without a reload, keeping
  focus, announced in a polite live region; New session, Rename, Suspend and Quit as
  dialogs; Start opens the session in a new tab. Without JavaScript every page works as
  before. Not built: toasts (the live region says it), the 10 s "Still working…",
  Recently ended, the Details side panel.)
- [x] **#5 Suspend and resume**, idle detection per IDE. (2026-11-28: launcher Suspend/
  Resume, suspended sessions kept across restarts, RStudio's suspend step; the live
  test keeps an R variable through suspend and resume. A save step that fails refuses
  the suspend, leaving the session running (atelier-0740cf8-N1). Web: Suspend and
  Resume on the home page; opening a suspended session, from /open or its own URL,
  offers Resume rather than resuming on a GET. Then (all done since): the code-server/Jupyter steps,
  idle detection (docs/design/idle.md, accepted 2026-11-28: an open tab alone doesn't
  keep a session awake). 2026-11-29, 5a: the idle mechanism, off for every IDE until
  5b validates it live: limits.idleTimeout (default 4h, "never"), the proxy's
  activity record (requests outside the definition's Background, websocket data from
  the browser above KeepaliveBytes a minute), CPU from Docker stats averaged over
  5 min against 0.05 cores, suspend through the save step, session_idle_skipped when
  it fails. 5b: measured live (docs/design/idle.md, "Measured"); on for RStudio only,
  with TestLiveRStudioIdle. VS Code and JupyterLab stay off: no save step, and their
  traffic can't separate use from idle (needs their save steps, and Jupyter's own
  last_activity). 5d (2026-11-29): on for JupyterLab too, with TestLiveJupyterLabIdle:
  image healthchecks off (Jupyter's was all its idle CPU), Background entries per
  method, websocket control frames not counted, and a BusyCheck (kernel busy, or a
  process under a kernel or terminal, or a detached job) run before idle suspends
  only. 5e (2026-11-29): on for VS Code too, from an extension reporting real input
  (as Workbench does), not traffic: Definition.InputCheck and Files, a BusyCheck,
  and an R hook in the site image for typing at the R prompt (docs/design/idle.md).
  5c (part): "Suspends after 4 h idle" on the running row, the admin details (with
  the time) and /admin/access (which IDEs). Keep running (2026-11-29, migration 0007,
  limits.keepRunningMax): from the row's menu, until a cap, 7 days by default. The cap on
  programs left running (2026-11-29, migration 0008): a session busy only because a
  program sits in a terminal is suspended after 3 idle timeouts unused. Started early while #3 waited
  on the user: sessions run under Docker's init, so a stop signal reaches the IDE and
  orphans are reaped; quitting removes the per-session data folder through the
  definition's Cleanup, run in the container as the user; neither yet checked with the
  RStudio or code-server images. Idle, decided 2026-11-28: a session is idle only when
  the proxy has carried no traffic for it AND its CPU stays under ~5%, so a long-running
  job with the tab closed isn't suspended.) *Done:* a suspend hook in each
  definition saves the IDE's state before the container stops, and Stop doesn't wait out
  its timeout (today rserver as PID 1 ignores SIGTERM: Stop(10 s) ends in SIGKILL with no
  workspace saved, atelier-10f7686-N1); a live test suspends and resumes RStudio with the
  workspace intact. Quitting a session removes its per-session data folder in the home
  (RStudio's `~/.local/share/rstudio/atelier/<id>`, code-server's
  `~/.local/share/code-server/atelier/<id>`), through a cleanup step in the definition,
  with a test (atelier-83f3ee9-N1).
- [x] **#6 Limits.** Profiles per group, session cap per user, enforced in the launcher.
  (Done 2026-11-28: limits section in atelier.yaml; CPU and memory limits on containers,
  no swap; the launcher enforces granted profiles and the cap on start and resume, the
  policy resolving groups from the OS each time; the New Session page offers the
  granted sizes, and both pages show "N of M running" and the notice at the cap. Owed
  on a real SSSD host: with sssd stopped, a group-granted profile must fail with "try
  again", not "isn't available" (atelier-fc0aa0b-N1). The admin view of limits is #7.)
- [x] **#7 Admin dashboard and image management**, including pull-on-publish.
  (2026-11-28: admin.groups (D3), decided by the launcher at every request; the
  session overview with suspend and terminate. The image catalogue (D4) in
  atelier.yaml, pulled on publish at startup, sessions start only from ready images;
  the image choice in New Session; /admin/images with Retry pull (D5); /admin/access,
  read-only, with Check a user from the launcher's own Grant; the config source line.
  Session details (/admin/sessions/<id>) with the timeline from the events table.
  2026-11-29: CPU (5-min average) and memory against the session's size on its
  details, read once a minute for every running session. The terminate message and
  the owner's notice (migration 0006). The last 50 lines of a session's output, behind
  admin.showSessionOutput (off by default; every view recorded). Image details
  (/admin/images/<name>, 2026-11-29): size on disk, build date, the configuration entry,
  the full error and digest, the sessions using it and the pull history.)
- [x] **#8 Smoke script** for the Definition of Done, two users, deny cases. (Done
  2026-11-29: scripts/smoke.sh, 39 checks. A stand-in server in Docker (ubuntu:24.04,
  the host's network and Docker) with real accounts alice and bob signing in through
  PAM; real code-server and JupyterLab sessions. It checks the account ID, home-only
  mounts and cross-session files; bob denied alice's session URL, /open, quit, home
  folder, session list and /admin; cap and profile limits; rejoining three sessions
  from a fresh browser; an admin suspend that stops the container, and resume with
  files intact. It prints the start-to-IDE times; the 20-start median and idle
  suspension are measured elsewhere (spine #0, TestLiveRStudioIdle). Stand-in: on the
  work server pam_sss replaces the shadow-group access the stand-in needs.)

- [x] **#9 VS Code like Positron, before v1 ships** (the user, 2026-11-29). Check what
  Positron does first and match it.
  - [x] R data viewer and plots: `View(df)` opens a table panel, plots show in a plots
    pane, through Atelier's proxy. (2026-11-29: krarkode already does both, over Ark's
    comms as Positron does, and they work through the proxy unchanged: "Data: x" with
    filters, stats and export; "Ark Plots" beside the editor with history, zoom and
    Save. Checked by FLOWS=vscode scripts/browser-check.sh.)
  - [x] Python environments per project: create or select a venv (python3-venv is in
    the image), and the Python extension finds it again after a suspend and resume.
    (2026-11-29: the Python extension already does it the Positron way: *Create
    Environment* makes `.venv` in the folder and selects it; it stays selected through
    a suspend, a new session on the folder picks it by itself, and new terminals
    activate it. The image adds python-is-python3, so `python` works in a terminal
    outside a venv too, and python.terminal.activateEnvInCurrentTerminal, so a terminal
    opened right after a resume, before the extension is up, gets the venv as well. Checked by FLOWS=vscode scripts/browser-check.sh.)
- [x] **#10 Installation guide**: how a site admin installs Atelier on their own
  server and hooks up authentication (AD through SSSD and pam_sss; SSO through OIDC,
  with Keycloak and Entra ID). docs/install.md, each step checked against a stand-in
  where one exists: scripts/sssd-check.sh (SSSD 2.9, pam_sss, LDAP standing in for
  AD), scripts/oidc-check.sh (Keycloak 26.0), the firewall check; what waits for the
  work server is marked. Beside it, docs/implementation.md maps the code for
  contributors. (atelier-afdd3d2-F1: #10 was first taken as the code map.)
- [x] **#11 Ubuntu package** (the user's choice, 2026-11-29: the work server runs
  Ubuntu). scripts/build-deb.sh builds atelier_<version>_amd64.deb with dpkg-deb (no
  new tool): the program, the service and firewall units, the PAM file, the docs. It
  makes the atelier account and adds it to docker (said in the output and the guide:
  Atelier can't start sessions without it), turns the firewall on, and starts Atelier
  once atelier.yaml exists. scripts/deb-check.sh installs, upgrades, removes,
  reinstalls and purges it on an Ubuntu 24.04 stand-in booting systemd. Releases on
  GitHub carry the package.
- [~] **#12 One environment across the IDEs** (the user's request, 2026-11-29: "users
  should have a seamless switch between all IDEs"). Packages a user installs land in
  their home folder, per account, and stay. (a) R: the VS Code image is now built on
  the RStudio image's base, so both run the same R on the same Ubuntu and share one
  personal library; scripts/r-library-check.sh installs compiled packages in each and
  loads them in the other (before: different R and Debian, stringi failing with
  "libicui18n.so.74: cannot open shared object file"). Both images share one R
  environment (images/r-setup.sh: system libraries with headers, knitr and rmarkdown;
  a test keeps the block identical); scripts/r-packages-check.sh installs a list or a
  project's packages and loads each in both (a team's real project: 117 CRAN packages,
  all load; before the system libraries, 11 failed: odbc, RPostgres, sf, igraph and
  what depends on them). Done. (b) Python: JupyterLab on
  the same base and Python as VS Code, so ~/.local and project .venvs work in both.
  (c) The first install.packages() doesn't ask about a personal library: the images
  make it and put it first (images/r-setup.sh, 5), so a user's newer copy of a package
  the image has also loads; a bare pip install in VS Code says how to make a project
  environment instead of Ubuntu's "apt install python3-xyz" (images/code-server/
  externally-managed). scripts/r-library-check.sh checks both. Done.

## 6. Non-goals for v1

Kubernetes, multi-host, HA; browser Positron (ADR-0012); Workbench API compatibility;
background jobs; any forge or Skald integration.

## 7. Open questions

Answered by the user on 2026-11-29 unless marked otherwise.

- [~] AD: most likely joined through SSSD; proceed on that. Still to confirm on the
  server (`realm list`, `id <user>`, `/etc/pam.d/rstudio`), and that a new host would
  map users to the same IDs.
- [x] Size: a medium host, 20-60 users, about 64 CPUs and 256 GB. The example
  atelier.yaml gets profiles to match (small 2 CPU/8 GB for everyone, large 8 CPU/32 GB
  for a power group) and 3 sessions per person.
- [x] Homes stay on the server's local disk (one host, ADR-0007). NFS only if a second
  host is ever needed.
- [x] TLS: Atelier handles it itself, with the certificate files in atelier.yaml. No
  reverse proxy, so no trusted-front-proxy setting is needed (atelier-fa69e6c-N4).
- [x] ADR-0016 confirmed with a subdomain (2026-11-07).
- [x] Hostnames: two names, e.g. atelier.<domain> and sessions.atelier.<domain>, with
  one certificate from the internal CA covering both.
- [x] Session images: Dockerfiles in this repo (images/), one per IDE, built on the
  server and published through /admin/images. Built 2026-11-29: images/<ide>/Dockerfile
  (the definition's image plus the site CA, CRAN or pip mirror, time zone) and
  scripts/build-images.sh, which prints the images: lines for atelier.yaml. The VS Code
  image also has R 4.5 and krarkode (an R console, plots, variables and help on Posit's
  Ark kernel), the user's request of 2026-11-29, and Python 3.13 with VS Code's Python
  extension and debugger (after v1's main work, the user's request). R works the
  Positron way there: "R File" in New File, running R code starts an Ark session if
  there is none and runs in the console last opened, and a suspend saves each Ark
  session's workspace, which the next session of that name gets back. Quarto 1.11
  is preinstalled with its extension, rendering R and Python chunks. Building them with Forge comes in a later
  version, once Forge has matured.
- [x] Migration: a pilot group uses Atelier alongside Workbench for 2-4 weeks, then
  everyone switches on a set day.
- [x] The name: checked 2026-11-29. No other self-hosted browser-IDE or session project
  is called Atelier. InterSystems once had an Eclipse IDE of that name (another
  market), and a few small Docker Hub images use it. Publish images under the
  organisation's own registry path.
- [x] Licence: Apache-2.0 (the user's choice, 2026-11-29, as Skald; it was "proprietary,
  internal use, for now" before the first public release).
- [x] Two Atelier instances on one Docker host (found 2026-12-06; the user chose the
  proposal, 2026-12-06): each database has an instance ID (migration 0009), the
  containers an Atelier starts carry it (`atelier.instance`), and startup settles only
  its own (and, from before the label, those with a live row of its own). A dev copy
  or a test run beside an installed Atelier leaves its sessions alone, so
  scripts/browser-check.sh no longer refuses to run beside one. Still one Atelier per
  database (HA is not v1).
- [x] "unknown host" (found 2026-12-06; the user chose the proposal, 2026-12-06): a
  GET or HEAD for any name but `server.mainHost` or `sessionsHost` (the server's
  address, a short name) is redirected to the same path on mainHost; nothing is
  served under the other name. Other methods, and a request with no Host, still get
  421, which now says where Atelier is.
- [ ] Managed data credentials (wanted by the user, 2026-12-08; after v1): short-lived
  database credentials in sessions through Kerberos, Entra tokens or an Atelier-signed
  session identity (Vault), with the old password files kept. Parked 2026-12-11 (the
  user: "not a proven need yet"). Design note with the decisions and their alternatives:
  `docs/design/managed-credentials.md`. Nothing built until the user says so.
