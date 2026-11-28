# Product design

**Status:** draft for review (2026-11-28). Nothing here is approved implementation. The
screen-level detail is in [`ui-spec.md`](ui-spec.md); a standalone prompt for mockups is
in [`claude-design-prompt.md`](claude-design-prompt.md). Architecture is in
[`../DECISIONS.md`](../DECISIONS.md) and is referenced, not restated.

Every behaviour below is marked with where it stands:

- **Built**: in the code today (commit `cab2260`).
- **Planned**: in WORKPLAN v1 or an ADR, not built yet.
- **Proposed**: recommended here, needs your agreement (see [section 10](#10-decisions-needed-before-implementation)).
- **Unverified**: depends on IDE behaviour nobody has checked yet. The UI must not
  promise it until a live test does.

---

## 1. Who it is for

**Researchers and analysts** (the users). Statisticians, epidemiologists, data analysts
and students who work in R and Python every day. They know their IDE well and the server
not at all. They want to get to RStudio, VS Code or JupyterLab quickly, keep several open,
and trust that their files are safe. They do not know or care what a container is.

**Research IT staff** (the administrators). One to three people who run the server. They
already maintain `atelier.yaml` in git (ADR-0018). In Atelier they need to answer
operational questions quickly: who is using what, why a session failed, why an image is
not offered, why a user cannot pick a profile. They change configuration through a
reviewed commit, not through the UI.

Administrators are also users: they run their own sessions from the same dashboard.

## 2. The problem and the pilot

Posit Workbench gives the organisation browser IDEs on a shared server, at a licence cost
and with limits on how it can be run (see [`../research/workbench.md`](../research/workbench.md)).
Atelier replaces it with a self-hosted service that starts sessions in a few seconds,
isolates them per user (ADR-0003, ADR-0005, ADR-0006), and is configured as code
(ADR-0018).

**First pilot: success criteria** (proposed)

The pilot is 5–10 volunteer users from at least two groups, for four weeks, with
Workbench still available as a fallback.

1. Pilot users do at least 80 % of their day-to-day IDE work in Atelier by week three,
   self-reported weekly.
2. Median click-to-usable start under 6 s from a pulled image, measured on the work
   server (WORKPLAN DoD), and no start silently hangs: every start ends in *Running* or a
   stated failure within 90 s.
3. No saved file is ever lost, and no user reaches another user's session, home folder or
   session list (deny cases from spine #8 pass on the pilot host).
4. Every failed start, suspension and termination shown to a pilot user carries a reason
   they could act on without asking IT. Measured by reviewing support requests: none of
   the form "what does this mean?".
5. Users understand what suspend and quit keep: in a short end-of-pilot survey, at least
   8 of 10 answer correctly what happens to unsaved editor changes on quit.
6. An administrator answers "who is using the Large profile right now?" and "why didn't
   this session start?" from the admin pages alone, without a shell.

**Gate before real users join:** the host firewall (spine #2d, live deny tests on a real
host) and sign-in against the real identity provider (OIDC with the organisation's
Keycloak or Entra, PAM through SSSD on the work server) must have passed. Both are
outstanding today.

## 3. v1 scope

**In** (WORKPLAN §3, narrowed by the approved configuration-only decision):

- Sign-in with password (PAM) and/or OIDC; sign-ins persist across Atelier restarts
  until they expire or the user signs out (approved).
- Session dashboard: running, starting and suspended sessions; open, suspend, resume,
  quit; several sessions at once; return after closing the browser or from another
  device.
- New Session dialog: IDE, image, permitted resource profile, optional name, optional
  working folder.
- Clear start progress, failure reasons and retry.
- Idle sessions suspended after a configured timeout; one action resumes.
- Limits: profiles granted per group, a cap on concurrent sessions per user (ADR-0013).
- Administration: all sessions with owner, IDE, image, state, age, CPU and memory;
  inspect, suspend or terminate any session; image catalogue with pull state and errors;
  read-only profiles, grants, caps and timeouts.
- Ended-session history and audit events kept for 400 days by default, configurable
  (approved). Pruning never touches home folders or live sessions.

**Out of v1** (explicit):

- Editing images, profiles, grants, caps or timeouts in the UI. `atelier.yaml` owns them
  (approved; ADR-0018).
- Administrators opening or viewing inside another user's session. Security invariant;
  not offered.
- Administrators starting or resuming sessions on a user's behalf.
- An audit-log browser. Events are recorded (schema proposal) and queryable in
  PostgreSQL; a UI for them comes later.
- Sharing sessions, collaboration, project folders shared between users.
- Usage charts, billing, quotas on disk.
- Background jobs, SSH access, Positron panes (ADR-0012), forge or Skald integration
  (ADR-0011).
- Kubernetes, multiple hosts, HA (ADR-0003).
- Bulk actions ("suspend all"), scheduled sessions, session templates.
- Detecting unsaved changes inside an IDE before suspend or quit (see [§6](#6-what-survives-each-action)).

## 4. Principal journeys

### Users

**U1. Start working.** Sign in → dashboard → *New session* → pick IDE (defaults to the
last one used), image (defaults to the last one used for that IDE), profile (defaults to
the smallest granted) → optional name and folder → *Start*. A new tab shows progress and
becomes the IDE when ready, typically in 3–5 s. The dashboard tab lists the session as
*Starting*, then *Running*.

**U2. Come back.** The user closed the laptop yesterday. They open Atelier (or a bookmarked
session link) on another machine, sign in if their sign-in expired, and see their
sessions. Running ones open straight away; suspended ones show *Resume*.

**U3. Juggle several sessions.** Two RStudio sessions on different projects and one VS
Code session for git, all on the same home folder (ADR-0007). Each opens in its own tab;
clicking *Open* again returns to the existing tab rather than opening a duplicate.

**U4. Free resources.** The user suspends a session they will return to next week and
quits one they are done with. Each confirmation says, for that IDE, what is kept and what
is lost.

**U5. Recover from a failed start.** The start fails (image problem, IDE did not respond,
cap reached, server problem). The progress tab and the dashboard say what happened in plain
words, offer *Try again* with the same choices, and show technical details on demand.

**U6. Sign-in expires mid-work.** A session tab stops responding because the sign-in
expired (24 h idle or 7 days maximum, as built). Reloading takes the user through sign-in
and back to the same session. Nothing in the session is lost by this.

### Administrators

**A1. Look at the server now.** *Administration → Sessions*: every live session, sortable
by memory or age, filterable by user, state, IDE, image and profile.

**A2. Deal with a problem session.** Open a session's details (owner, image digest,
profile and limits it got, timeline, current CPU and memory), then suspend or terminate
it, optionally with a message the owner will see.

**A3. Publish or retire an image.** Edit `atelier.yaml` in git, review, deploy, apply (see
[§8](#8-configuration-managed-administration)). *Administration → Images* shows the new
image *Pulling*, then *Ready* (now offered to users) or *Failed* with the error. A retired
image disappears from the New Session dialog; sessions using it are listed and keep running.

**A4. Answer "why can't I pick Large?".** *Administration → Profiles & access* shows which
groups have which profiles, and a lookup that shows, for one user name, their groups, the
profiles they get and their session cap.

## 5. Information architecture

Two areas, one product. All pages live on the main host (ADR-0016); IDEs live on the
sessions host and open in their own tabs.

```
Main host
├── /signin                         Sign in (password, OIDC, or both)
├── /                               Sessions (the dashboard)          ← home
│   └── New session (dialog)
├── /open/<id>                      Session gateway: progress, suspended, ended, then
│                                   hands over to the IDE on the sessions host
└── /admin                          Administration (admins only)
    ├── /admin/sessions             All sessions                      ← admin home
    │   └── /admin/sessions/<id>    Session details and actions
    ├── /admin/images               Image catalogue
    │   └── /admin/images/<name>    Image details
    └── /admin/access               Profiles, group grants, caps, timeouts, user lookup

Sessions host
└── /s/<id>/                        The IDE (built; ADR-0016)
```

**Navigation.** A slim top bar on every main-host page: product name (links to `/`),
*Sessions*, *Administration* (shown only to administrators), and a user menu (name, how
they signed in, *Sign out*). Administration has a secondary tab row: *Sessions*,
*Images*, *Profiles & access*. There is no left sidebar: the user side has one page.

**The gateway `/open/<id>`** (proposed, extends the built `/open/<id>` redirect). Every
way into a session goes through it: the dashboard's *Open*, a bookmark, a link from the
sessions host when the browser is not signed in there (built). It shows the right thing
for the session's state: a progress view while starting or resuming, a resume prompt
when suspended, an explanation when ended or failed, and a redirect into the IDE when
running. A session that does not exist and a session belonging to someone else get the
same "not found" page (security invariant). The proxy should also send a page load for a
session that is not running back to the gateway instead of a bare 404 (proposed).

## 6. Session lifecycle

### States (user-facing names)

| State | Meaning | Schema state |
|---|---|---|
| **Starting** | Container being created and IDE booting | `starting` |
| **Running** | IDE up; can be opened | `running` |
| **Suspending** | Saving state and stopping | `stopping` (target suspended) |
| **Suspended** | Stopped, memory freed, container kept (ADR-0010) | `suspended` |
| **Resuming** | Starting again from the kept container | `starting` (from suspended) |
| **Quitting** | Running cleanup and removing the container | `stopping` (target ended) |
| **Ended** | Gone; kept in history with a reason | `ended` + `end_reason` |

The schema proposal has one `stopping` state; the UI needs to know whether the target is
*suspended* or *ended*, and whether `starting` is a fresh start or a resume, to show the
right words. Either add a `target` column or derive it from the last event (proposed;
see D9).

### Transitions

```
            start                 ready
  (new) ───────────► Starting ───────────► Running ◄──────────────┐
                        │                   │   │                 │ ready
                        │ fails / timeout   │   │ suspend (user,  │
                        ▼                   │   │ idle, admin)    │
                     Ended (failed)         │   ▼                 │
                                            │ Suspending ──► Suspended ──► Resuming
                                            │                   │              │ fails
                 quit (user) / terminate    │                   │ quit /       ▼
                 (admin)                    ▼                   │ terminate   Suspended
                                       Quitting ◄───────────────┘            (with error)
                                            │
                                            ▼
                                     Ended (quit | admin)
```

- A failed **start** ends the session (`failed`); the container is removed (built:
  "On any failure the container is removed"). Retrying creates a new session with the
  same choices.
- A failed **resume** leaves the session *Suspended* with the error shown, so the user
  can try again or quit. It does not end it: the container and its state are still
  there. (Proposed.)
- Atelier restarting does not change any session's state once spine #3 reconciles
  containers on startup (planned). Today shutdown quits every session (built,
  `QuitAll`): an interim behaviour the pilot must not ship with.
- A container that disappears outside Atelier (deleted by hand) ends the session as
  `orphan`; the user sees "This session was removed from the server".

### Four ways a session stops being in front of you

| | **Disconnect** | **Suspend** | **Quit** | **Terminate** (admin) |
|---|---|---|---|---|
| What the person did | Closed the tab, lost network, laptop slept, signed out, sign-in expired | Chose *Suspend*; or the idle timeout ran out; or an admin suspended it | Chose *Quit* | An admin chose *Terminate* |
| Session after | Still **Running** | **Suspended** | **Ended** | **Ended** |
| Memory and CPU | Still held | Freed | Freed | Freed |
| Counts against the cap | Yes | No (proposed, D2) | No | No |
| Can be continued | Yes, *Open* | Yes, *Resume* (about a fresh start's time) | No; start a new one | No; start a new one |
| Confirmation | None | Yes, with IDE-specific consequences | Yes, stronger (destructive) | Yes, for the admin; the owner sees a notice afterwards |

Signing out ends access from that browser, not the sessions. The user menu says so.

## 7. What survives each action

Files saved in the home folder survive everything, always: no Atelier action deletes a
user's own files (ADR-0006; quit removes only the per-session data folder below). The
rest depends on the IDE and is partly unverified.

| | Disconnect | Suspend | Quit / Terminate |
|---|---|---|---|
| Files saved in the home folder | Kept | Kept | Kept |
| R and Python packages installed in the home library | Kept | Kept | Kept |
| Shared IDE settings, keybindings, VS Code extensions | Kept | Kept | Kept (built: only per-session data is cleaned) |
| Software installed in the container outside home (`apt`, system pip) | Kept | Kept (container kept) | **Lost** (WORKPLAN §4) |
| Running computations, R/Python processes, Jupyter kernels | Keep running | **Lost**: processes are stopped | **Lost** |
| Variables in memory (R environment, kernel state) | Kept | RStudio: **saved and restored** (planned, #5 suspend hook; *unverified*). VS Code, JupyterLab: **lost** | **Lost**. R's own "save workspace on exit" may write `.RData` to the working folder, depending on the user's R settings (*unverified* with Atelier's stop path) |
| Unsaved editor changes | Kept in the running IDE | RStudio: expected kept in its session state (*unverified*). VS Code: kept only if hot-exit backups were written before the stop (*unverified*). JupyterLab: changes since the last autosave (default 2 min) lost (*unverified*) | **Lost**. Quit deletes the per-session data folder where RStudio and VS Code keep them (built: `Cleanup` in `rstudio.go`, `codeserver.go`) |
| Open tabs, panes, console history, window layout | Kept | Kept (same per-session data folder) | **Lost** with the per-session data folder |
| Session name, IDE, image and profile | Kept | Kept | Kept in history only |

Consequences for the product:

1. Quit copy says plainly that unsaved changes, in-memory data and the session's open
   tabs are not kept, and asks the user to save first. It does not claim Atelier can tell
   whether anything is unsaved.
2. Suspend copy is IDE-specific and conservative until the live tests in #5 pass: for
   RStudio, "Your R environment and open files are saved and restored" only once a live
   test shows it; until then, "Save your work first: running code stops."
3. Idle suspension stops running code. That makes the definition of idle a product
   decision, not a detail (D1).
4. The persistence table goes into user help, linked from the confirmations.

**Open IDE questions** (to be answered by live tests in spine #5, not by this document):
does RStudio's suspend hook preserve unsaved source documents and the environment; does
code-server write hot-exit backups on SIGTERM; does `.RData` get written on quit; how
JupyterLab behaves when its kernel disappears under an open notebook on resume.

## 8. Configuration-managed administration

`atelier.yaml` owns the image catalogue, profiles, group grants, session caps and the idle
timeout (ADR-0018, approved for v1). The database holds only runtime state and history
(schema proposal). In the UI:

- Every configuration-owned object carries a **Config** badge and a short line: "Managed
  in atelier.yaml. Change it there, then apply." There are no edit, add or delete
  controls for them, and no disabled ones that imply editing is coming.
- Each admin page shows where configuration came from and when: "Loaded from
  `/etc/atelier/atelier.yaml` on 28 Nov 2026 at 09:12 · revision `3f9a1c2`" (the file's
  hash; proposed). Administrators can then check that what they merged is what runs.
- Operational actions stay: suspend and terminate sessions; **retry a failed image pull**
  (proposed, D5: it changes no configuration, only re-attempts what the file already
  asks for).

**How a change is applied** (proposed, D6). v1: edit the file, `atelier -config-check`,
deploy, restart Atelier. Once spine #3 reconciles sessions on startup and sign-ins
persist (approved), a restart costs users a few seconds of unreachable IDEs and nothing
else. A reload without restart (SIGHUP) can come later. On apply:

- A new image starts pulling (ADR-0004). It appears in the New Session dialog only when
  *Ready*.
- A removed image is **retired**: hidden from the dialog; running sessions keep it;
  suspended sessions on it can still resume while the image is on the host (proposed,
  D8). The images page keeps listing it as *Retired* while any session uses it.
- A changed profile affects only new sessions. A session keeps the limits it started with
  (schema: the row copies the profile's name and limits). The admin details page shows
  "Profile has changed since this session started" when they differ.
- A removed grant stops the user starting new sessions with that profile. Existing
  sessions continue and can resume (proposed, D8).
- A lower cap does not stop running sessions; it blocks new starts and resumes until the
  user is below it.

**Who is an administrator** is not yet in the configuration. Proposed (D3): a list of
groups in `atelier.yaml`, resolved from the OS at sign-in like every other group
(ADR-0005).

## 9. Implemented, planned, unresolved

| Area | Built today | Planned for v1 | Unresolved |
|---|---|---|---|
| Sign-in | PAM, OIDC (fake provider only), combined page, dev sign-in, rate limits, tickets to the sessions host; in-memory sign-ins (24 h idle, 7 d max) | Persisted sign-ins (approved), real IdP acceptance | Admin group key (D3) |
| Dashboard | Plain list with IDE and start time, Quit | Full dashboard, states, suspend/resume | Async start (D10) |
| Start | Synchronous: the POST waits for health (60 s), then redirects | Image and profile choice, name, folder | Image ↔ IDE mapping (D4) |
| Images | One fixed image per IDE definition | Catalogue in config, pull on publish (ADR-0004), retire | Retry pull (D5) |
| Suspend/resume | Not built; docker-init and cleanup groundwork | ADR-0010, idle timeout, RStudio save hook | Idle definition (D1); IDE persistence (§7) |
| Limits | None | Profiles per group, per-user cap (ADR-0013) | What the cap counts (D2); cap shape (D7) |
| Persistence | None; shutdown quits all sessions | PostgreSQL (ADR-0009), pgx v5 (approved), reconcile on start | — |
| Admin | None | All of §4 A1–A4 | — |
| History | None | 400-day retention (approved) | — |

## 10. Decisions needed before implementation

Ordered by how much they change the design. Each has a recommendation; the UI spec and
mockup prompt assume the recommendation.

**D1. What counts as idle.** *Decided 2026-11-28, refined in `docs/design/idle.md`,
which governs where they differ: an open tab's background polling and heartbeats don't
count as activity, and the CPU threshold is 0.05 cores, not a share of the limit.*
*Original recommendation:* a session is idle when no browser has had
it open (no HTTP or websocket traffic through the proxy) **and** its CPU use has stayed
below 5 % of its limit, both for the whole timeout (default 4 h). Proxy traffic alone
would suspend an overnight model fit the moment the user closes the laptop, losing it.
Show "Suspends after 4 h idle" on each running session, and on the details page the time
it would suspend. *Alternative:* traffic only (simpler, will lose long jobs).

**D2. What the session cap counts.** *Recommendation:* running and starting sessions only.
Suspended sessions hold no memory, and counting them forces users to quit (and lose state)
to start something new. Resuming a session is a start for this purpose and is refused at
the cap. *Alternative:* count all live sessions (simpler; harsher). If suspended sessions
piling up becomes a disk problem, add a separate cap on suspended sessions later.

**D3. Who is an administrator.** *Decided 2026-11-28, built in spine #7:*
`admin.groups: [atelier-admins]` in `atelier.yaml`, checked from OS groups at every
request rather than at sign-in, so removing someone from the group takes effect at once;
a failed lookup is never a yes. *Original recommendation:* checked at sign-in from OS
groups; denial tests like every other authorization decision.

**D4. How images relate to IDEs.** Today each IDE definition names one image.
*Recommendation:* each catalogue entry in `atelier.yaml` lists the IDEs it provides
(`ides: [rstudio, code-server]`), plus a display name and description. The dialog filters
images by the chosen IDE.

**D5. Retry pull from the UI.** *Recommendation:* yes, for images in *Failed*, as an
operational action logged as an event. It never adds, edits or removes catalogue entries.
*Alternative:* retry only by re-applying configuration.

**D6. How configuration changes are applied.** *Recommendation:* restart in v1 (cheap
after spine #3); show the loaded revision in the admin pages. Reload-without-restart
later.

**D7. How caps are expressed.** *Recommendation:* a default cap plus optional per-group
caps; a user in several groups gets the highest. Shown in *Profiles & access* and in the
user lookup.

**D8. Retired images and removed grants.** *Recommendation:* suspended sessions may
resume on a retired image (while it is still on the host) and with a profile the user
has since lost. Administrators can terminate them if needed. Atelier must not prune an
image that a kept container uses.

**D9. Lifecycle target in the schema.** *Recommendation:* add what a `stopping` or
`starting` session is heading for (or derive it from events) so the UI can say
*Suspending* vs *Quitting* and *Starting* vs *Resuming*. Touches the schema before it
ships, so needs your OK per CLAUDE.md.

**D10. Asynchronous start.** *Recommendation:* starting returns at once with the new
session ID; progress shows on `/open/<id>` and the dashboard. Needed for the progress,
failure and retry states. The `/start` form still works without JavaScript by redirecting
to the gateway.

**Smaller defaults** (adopted unless you object):

- Sessions open in a new tab named after the session, so *Open* returns to an existing
  tab.
- Admin termination takes an optional message shown to the owner on their dashboard.
- Users see sessions that ended *without their action* (failed, terminated, removed)
  under "Recently ended" for 24 hours; their own quits are not listed.
- Failure details show the last 50 lines of the container's output to the owner and to
  administrators.
- The working folder must already exist inside the home folder. Jupyter's file browser
  still shows the whole home; it starts in the chosen folder.
- Users can rename their sessions.
- Suspended sessions never expire on their own in v1 (retention never deletes live or
  suspended sessions, approved). Their age is shown prominently to admins.

**Repository follow-ups** (not changed by this task): WORKPLAN's status line and spine #3
still describe Q1–Q4 as waiting; DoD bullet 6 says admins "manage images and profiles",
which now means via `atelier.yaml`; the approvals in the brief should be recorded (an ADR
amendment or `schema.md`). `README.md` still says "No code yet".

## 11. From prototype to v1

Each stage is usable on its own and ends with something a person can try.

**Stage 0: groundwork (spine #2d, #3).** Live firewall deny tests on a real host; real IdP
sign-in; schema with D9; migrations; persisted sign-ins; reconcile on startup (removes
the `QuitAll`-on-shutdown interim); admin group (D3). *Exit:* restart Atelier with
sessions running and find them all listed and reachable.

**Stage 1: pilot-ready (spine #4, parts of #5–#7).**
- Asynchronous start and the `/open/<id>` gateway (D10) with progress and failure states.
- Dashboard with states, Open, Quit with confirmation, Recently ended.
- New Session dialog with IDE, image (from config, D4, only *Ready*), profile (granted
  ones), name and folder.
- Images pulled on apply; catalogue page read-only.
- Grants and cap enforced in the launcher (D2, D7).
- Manual suspend and resume, with conservative copy.
- Admin session overview and details, suspend and terminate.
- *Exit:* pilot criteria 2–3 measured on the work server; firewall and IdP gates passed.

**Stage 2: pilot.** Four weeks, 5–10 users. Idle suspension switched on (D1) after the
first week, once manual suspend is trusted. Collect support questions and the survey.

**Stage 3: complete v1 (rest of #5–#8).**
- Live-tested IDE persistence (§7) and copy updated to match what is proven.
- Retry pull (D5), image details, *Profiles & access* with user lookup.
- Retention job (400 days).
- Accessibility pass (keyboard, screen reader, contrast) against the UI spec.
- Smoke script for two users with deny cases (spine #8).
- *Exit:* WORKPLAN Definition of Done.
