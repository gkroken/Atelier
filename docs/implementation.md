# How Atelier is built

A short map for someone new to the code. The why behind each choice is in
[`DECISIONS.md`](DECISIONS.md) (ADR-NNNN below); the details are in
[`design/`](design/) and in each package's doc comment, which this page points to
rather than repeats.

## The pieces

```
                  main host  (atelier.example)          sessions host  (sessions.atelier.example)
Browser ──TLS──►  sign-in, home page, admin pages   ·   /s/<id>/…  the IDE, proxied
                  │                                       │
                  ▼                                       ▼
             ┌──────────────────── atelier (one Go binary, ADR-0002) ────────────────────┐
             │ web ── login (cookies, tickets) ── account (OS lookup) ── limits (policy)   │
             │  │                                                                          │
             │  └── launcher ── proxy (/s/<id>/, Resolve) ── audit (events)               │
             │        │  idle loop · image catalogue · reconcile at startup                 │
             │        ▼                                                                    │
             │      backend ── docker (the only code that talks to the Docker socket)     │
             └─────────┬─────────────────────────────────────────────┬────────────────────┘
                       ▼                                             ▼
                  PostgreSQL (ADR-0009)                 Docker: one container per session
                  sessions, sign-ins, events,           on the atelier-sessions bridge
                  image pulls                            (ICC off, ADR-0015), running as the
                                                        user's account ID with only their
                                                        home mounted (ADR-0005, -0006)
```

One process, one host (ADR-0003, -0007). Atelier terminates TLS itself
(`internal/tlscert`); there is no reverse proxy in front.

## Code map

| Package | What it does |
|---|---|
| `cmd/atelier` | Reads `atelier.yaml`, wires everything together, runs the HTTP server, the idle loop and the image catalogue. |
| `internal/config` | The strict `atelier.yaml` loader (ADR-0018); `schemas/` has the matching JSON schema. |
| `internal/web` | The HTTP front: host routing, CSRF check, sign-in (PAM, OIDC), the home page, New Session, admin pages, the ticket hand-over to the sessions host, and the dashboard's one script (`assets/atelier.js`). |
| `internal/login` | Who is signed in: main-host and sessions-host tokens (only their SHA-256 is stored), single-use tickets, idle and absolute expiry. |
| `internal/account` | A signed-in name → the OS account (getpwnam through NSS, so SSSD), groups included. Never what the person typed. |
| `internal/ratelimit` | Sign-in attempts per name and per address, well under AD's lockout. |
| `internal/limits` | The policy: which profiles (CPU, memory) and how many sessions a user may have, and who is an admin, from groups looked up at every decision (ADR-0013). |
| `internal/launcher` | Starts, suspends, resumes and quits sessions; the idle loop; Keep running; the image catalogue; reconciling containers at startup; the admin views. Its `Resolve` is the single authorization point for session URLs. |
| `internal/proxy` | The reverse proxy at `/s/<id>/`: asks the launcher's `Resolve`, strips identity headers and Atelier's cookies, records user activity for idle detection. |
| `internal/ide` | The IDE definitions (ADR-0008): RStudio, code-server (VS Code), JupyterLab, one file each, as data: image, port, start command, health check, save step, idle hints. Nothing outside this package knows an IDE by name. |
| `internal/backend`, `…/docker` | The launcher's only view of containers (ADR-0003). A `Spec` can only express what the invariants allow: one bind mount, a non-root account ID, no published ports, no privileges. |
| `internal/db` | PostgreSQL: the pool, forward-only migrations (embedded), and the stores behind sessions, sign-ins, events and image pulls. Schema: [`design/schema.md`](design/schema.md). |
| `internal/audit` | Events ("who did what when"), queued so recording never blocks a user; never secrets. |
| `internal/session` | The session ID, which is part of the URL. |
| `images/` | Site images, one Dockerfile per IDE: the upstream image plus the site CA, mirrors and time zone; the VS Code image adds R (Ark, krarkode), Python and Quarto. Built by `scripts/build-images.sh`. |
| `deploy/` | Example and dev `atelier.yaml`, and the host firewall rules (`deploy/firewall`). |

## A request's path

1. **Every request** names one of the two configured hosts. Under any other name (the
   server's address, a short name) nothing is served: a GET or HEAD is redirected to
   the same path on the main host, and anything else gets 421. On the main
   host, a POST must come from the main host's own pages (`Sec-Fetch-Site`, or Origin).
   Pages carry a strict CSP: no inline script, scripts and fetches from the main host
   only.
2. **Sign-in** (`web/web.go`, `web/oidc.go`): the password goes to PAM in process
   (`pam_sss`, ADR-0017), or the OIDC provider vouches; the account then comes from the
   OS. A main-host cookie (`__Host-`, host-only) is set.
3. **Starting a session** (`POST /start`): the launcher asks the policy (profile
   granted? under the cap?) and the image catalogue (a ready image for this IDE?),
   writes the session row, creates the container through the backend, waits for the
   definition's health check, and lists it. On any failure the container is removed.
4. **Opening it** (`GET /open/<id>`): the main host makes a one-minute, single-use
   ticket and redirects to the sessions host, which swaps it for its own cookie and
   lands on `/s/<id>/` (or the deep link `?to=` that `sessionTo` accepts, inside that
   session only). The two hosts never share a cookie (ADR-0016).
5. **Proxying** (`/s/<id>/…`): the proxy calls `launcher.Resolve`, which answers only for
   the session's owner; anyone else, and a session that doesn't exist, get the same
   404. Client identity headers and Atelier's cookies are removed before the request
   reaches the IDE, and an IDE can't set them.

## A session's life

```
 start ──► running ──suspend (button, admin, idle)──► suspended ──resume──► running
              │                                           │
              └──────────── quit / terminate ─────────────┴──► removed
```

- **Running**: the container runs as the user's real account ID, with their home folder
  as its only mount and a CPU and memory limit from their profile.
- **Suspend** (`launcher/suspend.go`, ADR-0010): the definition's save step runs first
  (RStudio: the R workspace; VS Code site image: each Ark R session's workspace). If it
  fails, the suspend is refused and the session keeps running. Then the container is
  stopped and kept: memory freed, files untouched.
- **Resume** counts against the session cap like a start and restarts the same
  container; the IDE restores what its save step kept.
- **Quit** removes the container and runs the definition's cleanup (its per-session
  data folder in the home). Files in the home stay.
- **Atelier restarting** (`launcher/reconcile.go`): sessions are listed from the
  database and matched to containers by label; live ones are adopted (running, or
  suspended), other containers carrying Atelier's label are removed, and a live row
  whose container is gone is ended. Only this instance's containers are touched: each
  database has an instance ID (`atelier.instance` on its containers), so another
  Atelier on the same Docker host, with its own database, keeps its sessions.

## Idle suspension

Details and measurements: [`design/idle.md`](design/idle.md). In short, the launcher's
loop runs once a minute. A running session is idle when, for the whole idle timeout
(4 h by default):

- **nobody used it**: the proxy saw no request outside the definition's `Background`
  paths and no websocket data above `KeepaliveBytes`; for VS Code, whose traffic can't
  tell, the definition's `InputCheck` asks an extension in the container for the time
  of the last real input;
- **and it computed nothing**: CPU under 0.05 cores averaged over 5 minutes;
- **and the IDE isn't busy**: the definition's `BusyCheck` (a kernel running, a
  program in a terminal, a detached job) says no.

Then it suspends through the save step, as the button does. **Keep running** (the
row's menu, up to `limits.keepRunningMax`) holds this off. A session busy only because
a program sits in a terminal is suspended anyway once nobody has used it for 3 idle
timeouts (the program cap, reason `idle-program`).

## Images

Admins list images in `atelier.yaml`; the launcher's catalogue pulls each one when
Atelier starts (ADR-0004) and tracks it as pulling, ready, failed or missing. Only
ready images are offered, so starting a session never waits on a download.
`/admin/images` shows the state, size and pull history, with Retry pull. Site images
come from `images/` and `scripts/build-images.sh`.

## Security invariants and where they hold

| Invariant | Enforced in |
|---|---|
| Sessions run as the user's real account ID, never root or a shared user | `account` (the OS's record), `backend.Spec.Validate` (non-root) |
| A container mounts only its owner's home | `backend.Spec` has one mount field; `launcher` fills it from the account |
| One place decides who reaches a session; deny cases tested | `launcher.Resolve`, called by the proxy for every request |
| Client identity headers stripped; Atelier's cookies never reach an IDE | `proxy` |
| Main and sessions hosts never share a cookie; POSTs only from the main host's pages | `web` (tickets, `__Host-` cookies, `sameOrigin`) |
| Sessions can't reach each other or the host's services; only Atelier reaches a session | the ICC-off bridge (ADR-0015) and the host firewall (`deploy/firewall`) |
| Only the launcher touches the Docker socket | `internal/backend/docker`, used only through `backend.Backend` |
| No password, token or cookie in logs or events | `login` keeps hashes only; `audit` takes no secrets |

## Checks

`scripts/check.sh` (format, vet, build, unit tests, PostgreSQL tests) is the gate for
every commit. `scripts/browser-check.sh` drives the real binary in Chromium (sign-in,
start, open, suspend, resume, quit, admin pages, live updates); `FLOWS=vscode` does
R's data explorer and plots and Python environments in the VS Code image.
`scripts/smoke.sh` checks the v1 Definition of Done with two real accounts, deny cases
included. Tests named `TestLive…` run against the local Docker daemon when asked.
