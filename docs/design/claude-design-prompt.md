# Prompt for Claude's design tool

**Status:** draft (2026-11-28). Paste everything between the two rules below into the
design tool. It is self-contained: it does not need this repository. It follows
[`product-design.md`](product-design.md) and [`ui-spec.md`](ui-spec.md), including their
recommended answers to open decisions; if those change, update this prompt. Mockups it
produces are proposals for review, not approved designs.

---

Design the user and administrator interface for **Atelier**, a self-hosted web service
where researchers open RStudio, VS Code (code-server) and JupyterLab in their browser on a
shared server. It replaces Posit Workbench inside one organisation. Please produce
high-fidelity desktop mockups of the screens listed below, plus narrow-screen
adaptations, as one coherent design system. If you can make connected flows or clickable
prototypes, link the screens so the main journeys can be clicked through; every screen
must also work as a static mockup.

These mockups are proposals for review. Where you make a consequential design choice, or
where something below is uncertain, say so in a short note beside the screen.

## 1. What Atelier is

- People sign in with their organisation account (user name and password, or a single
  sign-on button, or both, depending on how the server is configured).
- They start **sessions**. A session is one IDE (RStudio, VS Code or JupyterLab) running
  on the server with a chosen **image** (a prepared software environment, e.g. "R 4.5 +
  Python 3.12") and a **resource profile** (e.g. "Medium: 4 CPUs, 16 GB memory").
- Each session opens in **its own browser tab**. Atelier's own pages (sign-in, the
  session dashboard, administration) are the frame around those tabs. Do not draw the
  inside of the IDEs beyond, at most, a simple placeholder showing that a tab opened.
- All of a person's sessions see the same **home folder**, so a file saved in VS Code
  appears in their RStudio session.
- Sessions keep running when the browser closes; people come back later, from any
  device.
- Idle sessions are **suspended** automatically after 4 hours: memory is freed and the
  session can be **resumed** later, which takes a few seconds.
- People **quit** sessions they no longer need. Administrators can **suspend** or
  **terminate** anyone's session.

## 2. People

**Ingrid Solberg** (user name `isolberg`), epidemiologist in the Biostatistics group. Works
in R all day, uses VS Code for git and the occasional Python notebook. Runs three or four
sessions at once on different projects. Not interested in servers; wants to get back to
her work quickly and to trust that her files are safe.

**Tomas Berg** (`tberg`), data analyst. Mostly JupyterLab and VS Code with Python. Often
on a laptop between meetings; sometimes checks his sessions from his phone.

**Kari Nilsen** (`knilsen`), Research IT. One of two administrators. Maintains the
server's configuration file in git. In Atelier she needs to see who is using what, find
out why something failed, and suspend or terminate sessions when needed. She also runs
her own sessions from the same dashboard.

The organisation is the fictional **Fjordvik Institute of Public Health**. The service is
at `atelier.fjordvik.example`. The single sign-on provider is called **Fjordvik ID**.
Support is "Research IT".

## 3. Constraints you must respect

1. **Configuration is managed in a file, not in the UI.** Images, resource profiles, which
   groups may use which profiles, session limits and the idle timeout are all set in a
   configuration file (`atelier.yaml`) that administrators edit in git and apply by
   restarting Atelier. In the UI these are **read-only**: show them clearly with a small
   "Config" badge and a line such as "Managed in atelier.yaml. Edit the file, check it
   with `atelier -config-check`, and restart Atelier." Do **not** draw add, edit, delete,
   or disabled-edit controls for them.
2. **Operational actions are available:** users open, suspend, resume, rename and quit
   their own sessions; administrators suspend or terminate any session and may **retry a
   failed image pull**. (Retry is a proposal; mark it as such in your notes.)
3. **Administrators cannot open or look inside another user's session.** Do not draw
   "open", "connect" or "view as user" for admins.
4. **Do not imply features exist that don't:** no usage charts, billing, sharing or
   collaboration, project templates, a marketplace, Kubernetes or multi-server views,
   audit-log browser, or session scheduling.
5. **Be honest about what is kept.** See section 7. Never promise that unsaved work
   survives quitting.
6. **No vendor logos.** Represent IDEs with neutral monogram tiles: `R` for RStudio,
   `{ }` for VS Code, `J` for JupyterLab, each with the IDE name in text.
7. **No infrastructure jargon on user screens:** not "container", "pod", "digest",
   "health check", "OOM". Admin screens may show image references and digests, labelled
   plainly.

## 4. Visual direction

- Calm, clear and practical, for researchers and analysts. A quiet, well-lit workroom:
  paper-like warm neutral backgrounds (around `#FAF9F7`), white panels, ink-coloured
  text (`#1F2328`), muted grey metadata (`#5B6169`), one calm accent (deep teal,
  `#2F5D62`) for primary buttons, links and focus rings.
- Status colours, always paired with an icon and a word: running green (`#2E7D4F`), busy
  amber-brown (`#8A6D1A`) for starting/resuming/suspending/quitting/pulling, suspended
  neutral grey (not alarming), problems red (`#B3261E`). The "Config" badge is a small
  indigo-on-pale-lavender pill.
- System UI font stack, 15 px body; tabular numerals for times and resource numbers;
  monospace only for paths, image references and log output.
- 4 px spacing grid, 8 px radius panels, 6 px radius buttons, thin 1 px borders rather
  than heavy shadows. Generous but not wasteful density: a person with ten sessions
  should see them all without scrolling on a 1440 × 900 screen.
- No decorative illustrations, gradients, gauges or charts. Empty states use a small line
  icon at most.
- Accessible: WCAG 2.2 AA contrast, visible focus rings, status never by colour alone,
  touch targets ≥ 44 px on narrow screens.

## 5. Navigation and shared components

- **Top bar** on every page (56 px): "Atelier" wordmark (plain text, links home),
  *Sessions*, *Administration* (only for administrators), and on the right a user menu
  showing the user name. The menu contains "Signed in with Fjordvik ID", *Sign out*, and
  the note "Your sessions keep running."
- **Administration** has a tab row: *Sessions · Images · Profiles & access*.
- Components to define once and reuse: status badge (icon + word), session row, IDE
  monogram tile, primary / secondary / quiet / danger buttons with a busy state ("Suspending…"),
  "⋯" more-actions menu, modal dialog (full-screen sheet on narrow screens), confirmation
  dialog (question as title, consequence list, a safe button and a button that names the
  action), inline notice (info / success / warning / problem, optional action and "Show
  technical details" disclosure), toast, empty state, Config badge, config-source line,
  data table with sortable headers, filter bar with chips, resource text ("9.8 of 16 GB").

## 6. Sample data (use consistently across all screens)

**Images** (configured in `atelier.yaml`):

| Display name | Description | Reference | IDEs | State | In use |
|---|---|---|---|---|---|
| R 4.5 + Python 3.12 | Recommended for most work | `registry.fjordvik.example/atelier/r-py:2026.11` | RStudio, VS Code, JupyterLab | Ready (digest `sha256:7c1e…`) | 21 running · 9 suspended |
| R 4.5 geospatial | GDAL, PROJ, sf, terra | `registry.fjordvik.example/atelier/r-geo:2026.11` | RStudio, VS Code | Ready | 5 running · 3 suspended |
| Python 3.13 data science | pandas, polars, scikit-learn | `registry.fjordvik.example/atelier/py-ds:2026.11` | VS Code, JupyterLab | Ready | 9 running · 6 suspended |
| Bioconductor 3.22 | R 4.5 with Bioconductor | `registry.fjordvik.example/atelier/bioc:3.22` | RStudio | Pulling, started 3 min ago | — |
| R 4.6 preview | For testing only | `registry.fjordvik.example/atelier/r-py:2026.12-rc1` | RStudio, VS Code | Pull failed: `manifest unknown` (the registry answered 404) | — |
| R 4.4 (legacy) | For projects pinned to R 4.4 | `registry.fjordvik.example/atelier/r-py:2025.10` | RStudio | Retired (removed from config, still used) | 0 running · 2 suspended |

**Resource profiles:** Small 2 CPUs · 8 GB; Medium 4 CPUs · 16 GB; Large 8 CPUs · 64 GB;
X-Large 16 CPUs · 128 GB.

**Group grants:** `fjordvik-research` → Small, Medium (cap 3 running sessions);
`biostatistics` → Small, Medium, Large (cap 4); `genomics` → Large, X-Large (cap 6).
Default cap 3; a person in several groups gets the highest cap. Administrators group:
`atelier-admins`. Idle timeout: suspend after 4 hours idle. History kept 400 days.
Configuration loaded from `/etc/atelier/atelier.yaml` on 28 Nov 2026 at 09:12, revision
`3f9a1c2`.

**Ingrid's sessions** (she is in `fjordvik-research` and `biostatistics`: Small, Medium,
Large; cap 4):

| Name | IDE | Image | Profile | Folder | State |
|---|---|---|---|---|---|
| Cohort survival models | RStudio | R 4.5 + Python 3.12 | Medium | `~/projects/cohort-2026` | Running, started 09:14, last used 2 min ago |
| Registry linkage QA | VS Code | R 4.5 + Python 3.12 | Small | `~/projects/registry-linkage` | Running, started 10:02, last used 25 min ago |
| Spatial mortality by municipality, 2015–2025 | RStudio | R 4.5 geospatial | Large | `~/projects/spatial-mortality` | Starting… (4 s) |
| Thesis figures | RStudio | R 4.4 (legacy) — tag "Image retired" | Small | `~/thesis` | Suspended 2 days ago (idle) |
| Exploratory notebook | JupyterLab | Python 3.13 data science | Medium | `~` (home) | Suspended yesterday (by you) |
| Bayesian hierarchical fit | RStudio | R 4.5 + Python 3.12 | Large | `~/projects/cohort-2026` | Ended: didn't start — "RStudio didn't respond within 60 seconds" |

Header counter: "3 of 4 running" (starting sessions count).

**Admin overview sample** (server: 64 CPUs, 512 GB; summary "35 running · 20 suspended ·
296 of 512 GB memory reserved by running sessions"):

| Owner | Session | IDE | State | Image | Profile | CPU | Memory | Age |
|---|---|---|---|---|---|---|---|---|
| ofarah | GWAS imputation chr1–22 | RStudio | Running 6 h | R 4.5 + Python 3.12 | X-Large | 15.2 of 16 | 121 of 128 GB ⚠ near limit | 6 h |
| isolberg | Cohort survival models | RStudio | Running 2 h | R 4.5 + Python 3.12 | Medium | 1.2 of 4 | 9.8 of 16 GB | 2 h |
| tberg | Churn features | JupyterLab | Running 40 min | Python 3.13 data science | Medium | 0.3 of 4 | 6.1 of 16 GB | 40 min |
| amehta | Air quality dashboard | VS Code | Running 3 h | R 4.5 geospatial | Small | 0.1 of 2 | 2.4 of 8 GB | 3 h |
| jlarsen | Teaching: Intro to R wk 12 | RStudio | Running 15 min | R 4.5 + Python 3.12 | Small | 0.4 of 2 | 1.9 of 8 GB | 15 min |
| pwu | Single-cell QC | RStudio | Starting… | R 4.5 + Python 3.12 | Large | — | — | 5 s |
| isolberg | Registry linkage QA | VS Code | Running 1 h | R 4.5 + Python 3.12 | Small | 0.0 of 2 | 1.1 of 8 GB | 1 h |
| ehaugen | Survey weighting | RStudio | Suspended 3 days (idle) | R 4.4 (legacy) · Retired | Small | — | — | 9 days |
| mdahl | Untitled · home | JupyterLab | Suspended 41 days (idle) | Python 3.13 data science | Medium | — | — | 44 days |
| knilsen | Config review | VS Code | Running 10 min | Python 3.13 data science | Small | 0.1 of 2 | 0.8 of 8 GB | 10 min |

## 7. What survives each action (use this in confirmations)

- **Closing the tab or signing out:** the session keeps running. Nothing is lost.
- **Suspend:** files saved in the home folder are kept; **running code stops** and
  anything still computing is lost. For VS Code and JupyterLab, variables in memory and
  running kernels are lost. For RStudio, Atelier *intends* to save and restore the R
  environment and open files on suspend, but this is **not yet verified**: design the
  confirmation with the safe wording "Save your work first", and in a note show where the
  stronger RStudio line would go once verified.
- **Quit / terminate:** the session ends and can't be resumed. Files saved in the home
  folder are kept, including installed R and Python packages. **Not kept:** unsaved
  editor changes, variables in memory, running code, the session's open tabs and history.
  Atelier cannot tell whether anything is unsaved, so the dialog asks the user to save
  first.

## 8. Screens to design

For every screen show realistic content from section 6. Desktop at 1440 px wide unless
stated.

### User side

1. **Sign-in, three variants** (one artboard each, or one with variants):
   (a) password only: user name, password, *Sign in*;
   (b) single sign-on only: one button *Sign in with Fjordvik ID*;
   (c) both: the Fjordvik ID button as primary, a divider "or use your user name and
   password", then the form with a secondary *Sign in* button.
   Also show the error "Wrong user name or password." on (a), and the notice "Your
   sign-in expired. Sign in again to return to your session." on (c).

2. **Session dashboard with several sessions** (Ingrid, the central screen). Title "Your
   sessions", counter "3 of 4 running", primary *New session*. Sections *Running · 3*,
   *Suspended · 2*, and a collapsed *Recently ended · 1*. Each row: IDE tile, name (one
   line, ellipsis for long names; the "Spatial mortality…" name tests this), state badge
   with duration and reason, metadata line (IDE · image · profile with limits · folder),
   started and last used, a primary button (*Open* for running, *Resume* for suspended,
   disabled *Starting…* for starting), and a "⋯" menu (Suspend, Rename, Quit, Details for
   running; Rename, Quit, Details for suspended). Show the "Image retired" tag on Thesis
   figures with its tooltip "You can keep using this session. New sessions can't use
   this image." Expand *Recently ended* to show the failed start with *Start again*.

3. **New Session dialog** (over a dimmed dashboard). IDE as three radio cards; Image as a
   radio list showing only ready images for the chosen IDE (for RStudio: R 4.5 + Python
   3.12, R 4.5 geospatial — not Bioconductor (still pulling), not R 4.6 preview (failed),
   not R 4.4 (retired)); Resources as a radio list of granted profiles with CPUs and
   memory, plus the line "Need more? Ask Research IT about access to larger profiles.";
   optional Name (placeholder shows the default "RStudio · cohort-2026"); optional Folder
   with a fixed `~/` prefix and helper "Opens here. Must be a folder in your home
   folder."; footer with "3 of 4 running", *Cancel* and *Start session*. Show a second
   state: the folder error "There's no folder ~/projects/cohort-206 in your home folder."
   Show a third state at the cap: notice "You're using 4 of 4 running sessions. Suspend or
   quit one to start another." with *Start session* disabled.

4. **Start progress in the session's own tab** (the page a new tab shows before the IDE
   is ready): session name and IDE, three steps (✓ Setting up your session, ◐ Starting
   RStudio… 3 s, ○ Opening), *Back to your sessions*. Variant at 20 s: "Taking longer
   than usual. This can happen when the server is busy."

5. **Failed start** (same tab): heading "RStudio didn't start in time.", text "The
   session was stopped and nothing was changed in your home folder. Trying again usually
   works; if it doesn't, the image may have a problem.", *Try again* (starts a new
   session with the same choices), *Back to your sessions*, and a "Show technical
   details" disclosure open with a few plausible log lines in monospace. Also show how
   the same failure appears on the dashboard (in *Recently ended*).

6. **Empty dashboard** (Tomas's first visit): "No sessions yet", "Start RStudio, VS Code or
   JupyterLab. Your files in your home folder are available in every session.", *New
   session*.

7. **Suspend confirmation and feedback**: the confirmation for "Cohort survival models"
   using the wording in section 7; then the row in its *Suspending…* busy state; then the
   row in the *Suspended* section with toast "Suspended Cohort survival models."

8. **Quit confirmation and feedback**: danger-styled confirmation for "Registry linkage
   QA" using section 7 (VS Code wording), with *Cancel* focused and *Quit session*; then
   the row *Quitting…*; then the toast "Quit Registry linkage QA. Your files are
   unchanged."

9. **Session ended by an administrator, as the owner sees it**: a notice at the top of
   Ingrid's dashboard: "An administrator ended Thesis figures at 14:02: 'Host maintenance
   tonight, please save your work.' Files in your home folder are unchanged."

10. **Suspended session gateway**: what a bookmarked link to a suspended session shows:
    "Thesis figures is suspended." with *Resume* and a one-line reminder of what was kept.

### Administrator side (Kari)

11. **Session overview across users**: title "Sessions", the summary line, a filter bar
    (search by owner or session; chips for State, IDE, Image, Profile; toggle "Include
    ended (last 7 days)"), and a sortable table with the columns in section 6, sorted by
    memory descending. Mark ofarah's memory as near its limit with an icon and the words
    "near limit". Row "⋯" menu: Suspend, Terminate. Pagination below.

12. **Session details and actions** (Ingrid's "Cohort survival models"): header with
    name, status, owner (`isolberg`, account ID 1873400215), *Suspend* and *Terminate*.
    Overview: IDE; image name, reference and digest (copyable, monospace); profile Medium
    with the limits applied at start, and the flag "Profile has changed since this
    session started (now 4 CPUs · 32 GB)"; folder; created; last active; "Suspends after
    idle at 18:14"; short session ID. Resources: CPU and memory as text with thin bars,
    no history chart. Timeline: "09:14 Started by isolberg", "13:20 Suspended after 4 h
    idle", "13:41 Resumed by isolberg". Also show the **Terminate** confirmation with an
    optional "Message to isolberg" field filled with "Host maintenance tonight, please
    save your work."

13. **Image catalogue**: title "Images" with Config badge, the config-source line, the
    notice "Images are managed in atelier.yaml. To add, change or retire one, edit the
    file, check it with `atelier -config-check`, and restart Atelier. New images are
    pulled automatically." Table with the six images in section 6, each with exactly one
    readiness state; *Retry pull* only on R 4.6 preview; R 4.4 (legacy) under a "Retired,
    still in use" subheading; "In use" counts link to the session overview.

14. **Image details, failed pull** (R 4.6 preview): full error in monospace, the
    configuration excerpt for this entry shown read-only, pull attempts timeline, and
    *Retry pull*. Note on the screen that changing the reference means editing
    `atelier.yaml`.

15. **Profiles & access (read-only)**: Config badge and notice "These settings are managed
    in atelier.yaml. To change a profile, grant or limit, edit the file, check it, and
    restart Atelier. Running sessions keep the limits they started with." Sections:
    *Check a user* (show a result for `tberg`: groups `fjordvik-research`, `analytics`;
    profiles Small, Medium; cap 3 from the default; 1 running · 0 suspended), *Profiles*
    table (with "Granted to" and "Running now"), *Group grants* table (group, profiles,
    cap), *Session limits* (default cap, highest applies, idle timeout, history retention),
    *Administrators* (`atelier-admins`).

16. **Permission denied**: what a non-administrator sees at an admin address:
    "Administration is for Atelier administrators. If you need access, ask Research IT."

### Narrow screen (390 px wide)

17. **Dashboard** for Ingrid: rows stacked (name and status, then one metadata line, then
    a full-width primary button; other actions in "⋯"), top bar collapsed to a menu.
18. **New Session** as a full-screen sheet.
19. **Admin session overview** as a list of cards (owner + session, status, memory, age).

## 9. Interaction and behaviour notes

- **Open** opens the session in a new browser tab named after the session; clicking it
  again returns to that tab. *Start session* opens the progress tab automatically.
- States update live (within about 5 seconds) without reloading; rows change in place and
  never jump under the pointer.
- Busy actions show a verb with a spinner on that row only; the rest of the page stays
  usable. After 10 s, "Still working…" appears under the row.
- Keyboard: everything reachable with Tab; dialogs trap focus and return it to the
  control that opened them; the "⋯" menus follow the standard menu-button pattern; radio
  cards move with arrow keys. Show focus rings in at least one mockup.
- Many sessions: with more than 8 live sessions a search box appears; the Suspended
  section shows 5 and "Show all 14". Names up to 80 characters are truncated with an
  ellipsis and shown in full on hover/focus and in details.
- If you make a clickable prototype, connect at least: sign-in → dashboard → New session
  → progress → (back to) dashboard with the new row running; dashboard → Suspend →
  confirmation → suspended row → Resume; dashboard → Quit → confirmation → toast;
  Administration → Sessions → session details → Terminate → confirmation; Administration
  → Images → failed image details.

## 10. What to deliver with the mockups

1. The screens above, as one consistent system (the admin side must clearly be the same
   product as the user side: same top bar, type, colours, components).
2. A one-page component sheet: status badges in every state, buttons including busy and
   danger, session row variants, notices, Config badge, dialog anatomy.
3. Short notes explaining your **consequential design choices** (for example: list rows
   versus cards for sessions, where the cap counter sits, how retired images are shown,
   how the Config badge reads to administrators).
4. A list of **uncertainties or questions** you ran into, including anywhere the wording
   about what is kept felt unclear, and anything that seemed to imply a feature not
   described here.

---
